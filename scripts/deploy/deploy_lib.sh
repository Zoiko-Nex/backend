#!/usr/bin/env bash
# shellcheck shell=bash
#
# Shared functions for the production deploy (deploy.sh) and the Compose
# synchronisation workflow (compose_sync.sh). Sourced, never executed.
#
# Runs on the VM inside ONE ssh session that holds an exclusive flock for its
# whole life, so every server-side mutation (migration files, migrations,
# Compose file, containers, deployment state) happens under the lock.
#
# Deployment state lives in $DEPLOY_ROOT/.deploy_state (mode 700):
#
#   approved            commit= and compose_hash= of the last completed release
#   pending             the in-flight deployment (absent when none)
#   history/<run>-<n>   finished, rolled-back, recovered or superseded records
#   backups/            Compose files saved before a switch (mode 600 each)
#   releases/           Compose files staged by the Compose sync workflow
#   lock, lock.owner    the flock target and who holds it
#
# Every state file is KEY=VALUE lines with allowlisted keys and values made of
# [A-Za-z0-9._:-] only, written to a temp file in the same directory, flushed,
# renamed, the directory flushed, then read back. Nothing here ever prints the
# env file, a DSN, a token or a credential.
#
# Requires bash 4+, GNU coreutils, util-linux flock and docker compose v2.

# ── Configuration (overridable by the caller and by tests) ────────────────────
# Several names below are used only by the scripts that source this file.
# shellcheck disable=SC2034
DEPLOY_ROOT="${DEPLOY_ROOT:-$HOME/backend}"
STATE_DIR="$DEPLOY_ROOT/.deploy_state"
HISTORY_DIR="$STATE_DIR/history"
BACKUP_DIR="$STATE_DIR/backups"
RELEASES_DIR="$STATE_DIR/releases"
LOCK_FILE="$STATE_DIR/lock"
LIVE_COMPOSE="$DEPLOY_ROOT/deployments/docker-compose.production.yml"
ENV_FILE="$DEPLOY_ROOT/deployments/.env.production"
DOCKER="${DOCKER:-docker}"
LOCK_WAIT="${LOCK_WAIT:-900}"
HEALTH_TIMEOUT="${HEALTH_TIMEOUT:-180}"
DRAIN_TIMEOUT="${DRAIN_TIMEOUT:-120}"
POLL_INTERVAL="${POLL_INTERVAL:-5}"
MIGRATE_IMAGE="migrate/migrate:v4.18.1"
POSTGRES_CONTAINER="zoikonex-prod-postgres"
OMP_SERVICE="order-management-provisioning"
OMP_CONTAINER="zoikonex-prod-order-management-provisioning"
OMP_SECRETS_MOUNT="/run/secrets/ordering"

STATE_KEYS=" commit compose_hash run_id attempt target_sha prev_sha phase compose_from_hash compose_to_hash backup_name backup_file_sha256 backup_state migration_attempted schema_before target_ships prev_requires prev_ships outcome kind started_at finished_at "
BACKUP_NAME_RE='^compose-[0-9]{1,20}-[0-9]{1,4}-[a-f0-9]{64}\.yml$'
SHA_RE='^[0-9a-f]{40}$'
HASH_RE='^[0-9a-f]{64}$'

# ── Logging ───────────────────────────────────────────────────────────────────
log()  { printf '%s\n' "$*"; }
warn() { printf '::warning::%s\n' "$*"; }
# Errors go to stderr so they stay visible from inside command substitutions.
err()  { printf '::error::%s\n' "$*" >&2; }

# ── Test hook ─────────────────────────────────────────────────────────────────
# Simulates the ssh session dying at a named point: SIGKILL skips every trap,
# exactly as a dropped connection or a VM reboot would. Inert unless the test
# harness sets DEPLOY_TEST_HOOKS=1; the workflows never set it.
crash_point() {
  if [ "${DEPLOY_TEST_HOOKS:-}" = "1" ] && [ "${DEPLOY_TEST_CRASH_AT:-}" = "$1" ]; then
    printf 'TEST: simulated crash at %s\n' "$1"
    kill -KILL $$
  fi
}

# ── Required utilities ────────────────────────────────────────────────────────
require_utilities() {
  local missing="" u
  for u in flock sha256sum stat realpath mktemp sync mv cp tar awk grep sed id date "$DOCKER"; do
    command -v "$u" >/dev/null 2>&1 || missing="$missing $u"
  done
  if [ -n "$missing" ]; then
    err "required server utilities are unavailable:$missing. Nothing was changed."
    return 1
  fi
  if ! flock --version >/dev/null 2>&1; then
    err "flock is present but did not run; refusing to deploy without a working lock. Nothing was changed."
    return 1
  fi
  if [ "${BASH_VERSINFO[0]}" -lt 4 ]; then
    err "bash 4 or later is required. Nothing was changed."
    return 1
  fi
}

# ── Directory validation ──────────────────────────────────────────────────────
# A state directory must be a real directory (not a symlink), owned by the
# deploy user, mode 700, and resolve inside DEPLOY_ROOT.
_validate_private_dir() {
  local d="$1" root owner mode real
  if [ -L "$d" ]; then err "$d is a symbolic link; refusing."; return 1; fi
  if [ ! -d "$d" ]; then err "$d is not a directory; refusing."; return 1; fi
  owner=$(stat -c %u "$d") || return 1
  if [ "$owner" != "$(id -u)" ]; then err "$d is not owned by the deploy user; refusing."; return 1; fi
  mode=$(stat -c %a "$d") || return 1
  if [ "$mode" != "700" ]; then err "$d has mode $mode, want 700; refusing."; return 1; fi
  root=$(realpath -e "$DEPLOY_ROOT") || return 1
  real=$(realpath -e "$d") || return 1
  case "$real/" in
    "$root"/*) ;;
    *) err "$d resolves outside $DEPLOY_ROOT; refusing."; return 1 ;;
  esac
}

# Creates the state directories on first use, then validates all of them.
ensure_state_dirs() {
  local d
  if [ -L "$DEPLOY_ROOT" ] || [ ! -d "$DEPLOY_ROOT" ]; then
    err "$DEPLOY_ROOT is missing or a symbolic link; refusing."
    return 1
  fi
  for d in "$STATE_DIR" "$HISTORY_DIR" "$BACKUP_DIR" "$RELEASES_DIR"; do
    if [ ! -e "$d" ] && [ ! -L "$d" ]; then
      (umask 077 && mkdir "$d") || { err "cannot create $d"; return 1; }
    fi
    _validate_private_dir "$d" || return 1
  done
  if [ -L "$LOCK_FILE" ]; then err "$LOCK_FILE is a symbolic link; refusing."; return 1; fi
}

# ── Lock ──────────────────────────────────────────────────────────────────────
# One exclusive lock for the whole session. The descriptor stays open until the
# process exits, so the kernel releases the lock on every exit path, including
# a crash. Manual operations on the VM take the same lock:
#   flock -w 60 ~/backend/.deploy_state/lock <command>
acquire_lock() {
  local who="$1"
  exec 9>>"$LOCK_FILE" || { err "cannot open $LOCK_FILE"; return 1; }
  if ! flock -w "$LOCK_WAIT" 9; then
    local holder=""
    [ -f "$LOCK_FILE.owner" ] && holder=$(tr -cd 'A-Za-z0-9._:= -' < "$LOCK_FILE.owner" | head -c 200)
    err "deployment lock held by another session (${holder:-unknown}); waited ${LOCK_WAIT}s. Nothing was changed."
    return 1
  fi
  printf 'holder=%s pid=%s since=%s\n' "$who" "$$" "$(date -u +%Y-%m-%dT%H:%M:%SZ)" > "$LOCK_FILE.owner.tmp" &&
    mv -f "$LOCK_FILE.owner.tmp" "$LOCK_FILE.owner"
  log "Deployment lock acquired ($who)."
}

# ── State files ───────────────────────────────────────────────────────────────
_valid_line() {
  local line="$1" key val
  [[ "$line" =~ ^([a-z][a-z0-9_]*)=([A-Za-z0-9._:-]*)$ ]] || return 1
  key="${BASH_REMATCH[1]}"
  val="${BASH_REMATCH[2]}"
  [[ "$STATE_KEYS" == *" $key "* ]] || return 1
  [ "${#val}" -le 128 ] || return 1
}

# read_state FILE ARRAY_NAME: loads FILE into the associative array, refusing
# anything malformed, unknown, oversized or duplicated.
read_state() {
  local file="$1" line n=0
  local -n _out="$2"
  _out=()
  if [ -L "$file" ] || [ ! -f "$file" ]; then err "state file $(basename "$file") is missing or not a regular file"; return 1; fi
  if [ "$(stat -c %s "$file")" -gt 4096 ]; then err "state file $(basename "$file") is oversized"; return 1; fi
  while IFS= read -r line || [ -n "$line" ]; do
    n=$((n + 1))
    [ -z "$line" ] && continue
    if ! _valid_line "$line"; then err "state file $(basename "$file") line $n is invalid"; return 1; fi
    local k="${line%%=*}"
    if [ -n "${_out[$k]+x}" ]; then err "state file $(basename "$file") repeats key $k"; return 1; fi
    _out[$k]="${line#*=}"
  done < "$file"
}

# write_state FILE KEY=VALUE...: atomic replace, then read back.
write_state() {
  local file="$1"; shift
  local dir tmp kv
  dir=$(dirname "$file")
  for kv in "$@"; do
    _valid_line "$kv" || { err "refusing to write an invalid state line for key ${kv%%=*}"; return 1; }
  done
  tmp=$(mktemp "$dir/.tmp-state.XXXXXX") || return 1
  chmod 600 "$tmp" || { rm -f "$tmp"; return 1; }
  printf '%s\n' "$@" > "$tmp" || { rm -f "$tmp"; return 1; }
  sync "$tmp" || { rm -f "$tmp"; return 1; }
  mv -f "$tmp" "$file" || { rm -f "$tmp"; return 1; }
  sync "$dir" || return 1
  local -A _check=()
  read_state "$file" _check || return 1
  for kv in "$@"; do
    [ "${_check[${kv%%=*}]-}" = "${kv#*=}" ] || { err "state file $(basename "$file") did not read back as written"; return 1; }
  done
}

# Serialises the global PENDING array back to the pending file.
save_pending() {
  local k lines=()
  for k in run_id attempt kind target_sha prev_sha phase compose_from_hash compose_to_hash backup_name backup_file_sha256 backup_state migration_attempted schema_before target_ships prev_requires prev_ships started_at outcome finished_at; do
    [ -n "${PENDING[$k]+x}" ] && lines+=("$k=${PENDING[$k]}")
  done
  write_state "$STATE_DIR/pending" "${lines[@]}"
}

set_pending() { # set_pending key value [key value ...]
  while [ "$#" -ge 2 ]; do PENDING[$1]="$2"; shift 2; done
  save_pending
}

# Moves the pending record into history with an outcome, never overwriting.
archive_pending() {
  local outcome="$1" name dest n=0
  PENDING[outcome]="$outcome"
  # shellcheck disable=SC2154  # associative-array key, not a variable
  PENDING[finished_at]="$(date -u +%Y%m%dT%H%M%SZ)"
  save_pending || return 1
  name="${PENDING[run_id]:-unknown}-${PENDING[attempt]:-0}"
  dest="$HISTORY_DIR/$name"
  while [ -e "$dest" ] || [ -L "$dest" ]; do n=$((n + 1)); dest="$HISTORY_DIR/$name.$n"; done
  mv "$STATE_DIR/pending" "$dest" || return 1
  sync "$STATE_DIR" "$HISTORY_DIR" || return 1
  log "Deployment record ${PENDING[run_id]}-${PENDING[attempt]} archived as $outcome."
}

# ── Hashes ────────────────────────────────────────────────────────────────────
# The Compose render hash: the parsed model, without interpolation, path or env
# resolution, so it is independent of where the file sits and of the env file,
# and ignores comments and formatting. Docker may warn that service filtering
# is ignored; that is expected.
render_hash() {
  local f="$1" out
  [ -f "$f" ] && [ ! -L "$f" ] || return 1
  out=$("$DOCKER" compose -f "$f" config --no-interpolate --no-path-resolution --no-env-resolution --format json 2>/dev/null | sha256sum) || return 1
  out="${out%% *}"
  [[ "$out" =~ $HASH_RE ]] || return 1
  printf '%s' "$out"
}

raw_hash() {
  local out
  out=$(sha256sum < "$1") || return 1
  printf '%s' "${out%% *}"
}

# ── Atomic file replacement ───────────────────────────────────────────────────
# Copies SRC over DEST via a temp file in DEST's directory, keeping DEST's mode.
atomic_replace() {
  local src="$1" dest="$2" dir tmp mode
  dir=$(dirname "$dest")
  mode=644
  [ -f "$dest" ] && mode=$(stat -c %a "$dest")
  tmp=$(mktemp "$dir/.tmp-compose.XXXXXX") || return 1
  if ! cp "$src" "$tmp" || ! chmod "$mode" "$tmp" || ! sync "$tmp" || ! mv -f "$tmp" "$dest"; then
    rm -f "$tmp"
    return 1
  fi
  sync "$dir"
}

# ── Backups ───────────────────────────────────────────────────────────────────
# make_backup RUN ATTEMPT EXPECTED_RENDER_HASH: copies the live Compose file into
# backups/ and prints "name sha256". The copy is checked against the expected
# render hash before it is given its final name.
make_backup() {
  local run="$1" attempt="$2" expect="$3" tmp sha name h
  tmp=$(mktemp "$BACKUP_DIR/.tmp-$run-$attempt-XXXXXX") || return 1
  if ! cp "$LIVE_COMPOSE" "$tmp" || ! chmod 600 "$tmp" || ! sync "$tmp"; then rm -f "$tmp"; return 1; fi
  h=$(render_hash "$tmp") || { rm -f "$tmp"; return 1; }
  if [ "$h" != "$expect" ]; then rm -f "$tmp"; err "backup copy does not match the live Compose file"; return 1; fi
  sha=$(raw_hash "$tmp") || { rm -f "$tmp"; return 1; }
  name="compose-$run-$attempt-$sha.yml"
  mv -f "$tmp" "$BACKUP_DIR/$name" || { rm -f "$tmp"; return 1; }
  sync "$BACKUP_DIR" || return 1
  printf '%s %s' "$name" "$sha"
}

# validate_backup NAME RAW_SHA RENDER_HASH: the path is rebuilt under the
# backups directory from a name that must match the fixed pattern, so a
# tampered state file cannot point anywhere else.
validate_backup() {
  local name="$1" sha="$2" render="$3" p
  [[ "$name" =~ $BACKUP_NAME_RE ]] || { err "backup name is not valid"; return 1; }
  [[ "$sha" =~ $HASH_RE ]] || { err "backup hash is not valid"; return 1; }
  p="$BACKUP_DIR/$name"
  if [ -L "$p" ] || [ ! -f "$p" ]; then err "backup $name is missing or not a regular file"; return 1; fi
  if [ "$(stat -c %u "$p")" != "$(id -u)" ]; then err "backup $name is not owned by the deploy user"; return 1; fi
  if [ "$(stat -c %a "$p")" != "600" ]; then err "backup $name does not have mode 600"; return 1; fi
  if [ "$(raw_hash "$p")" != "$sha" ]; then err "backup $name is corrupted (content hash differs)"; return 1; fi
  if [ "$(render_hash "$p")" != "$render" ]; then err "backup $name does not render to the recorded Compose hash"; return 1; fi
}

# Restores the pending record's backup over the live file and verifies it.
restore_backup() {
  validate_backup "${PENDING[backup_name]-}" "${PENDING[backup_file_sha256]-}" "${PENDING[compose_from_hash]-}" || return 1
  atomic_replace "$BACKUP_DIR/${PENDING[backup_name]}" "$LIVE_COMPOSE" || { err "could not restore the Compose file"; return 1; }
  if [ "$(render_hash "$LIVE_COMPOSE")" != "${PENDING[compose_from_hash]}" ]; then
    err "restored Compose file does not render to the approved hash"
    return 1
  fi
  set_pending backup_state RESTORED
  log "Compose file restored to the approved version."
}

# Removes temp files and the backup of an abandoned switch. Only names derived
# from the validated run/attempt are touched.
cleanup_run_files() {
  local run="$1" attempt="$2" f
  [[ "$run" =~ ^[0-9]{1,20}$ && "$attempt" =~ ^[0-9]{1,4}$ ]] || return 0
  for f in "$BACKUP_DIR"/.tmp-"$run"-"$attempt"-* "$BACKUP_DIR"/compose-"$run"-"$attempt"-*.yml; do
    [ -f "$f" ] && [ ! -L "$f" ] && rm -f "$f"
  done
  return 0
}

# ── Compose ───────────────────────────────────────────────────────────────────
# Image coordinates come from the shell environment of each call, which
# overrides the env file, so no file is edited until the release completes.
compose_at() { # compose_at TAG args...
  local tag="$1"; shift
  IMAGE_REGISTRY="$REGISTRY" IMAGE_TAG="$tag" "$DOCKER" compose -f "$LIVE_COMPOSE" --env-file "$ENV_FILE" "$@"
}

# ── Release compatibility manifest ────────────────────────────────────────────
# Prints one line per service: name|dir|table|dsn_var|requires|ships|strategy|depends
parse_manifest() {
  awk '
    function flush() { if (name != "") print name "|" f["dir"] "|" f["table"] "|" f["dsn_var"] "|" f["requires_schema"] "|" f["ships_schema"] "|" (f["deploy_strategy"] == "" ? "rolling" : f["deploy_strategy"]) "|" f["deploy_depends_on"] }
    /^[[:space:]]*#/ || /^[[:space:]]*$/ { next }
    /^services:[[:space:]]*$/ { in_s = 1; next }
    !in_s { next }
    /^  [a-z0-9-]+:[[:space:]]*$/ { flush(); name = $1; sub(":", "", name); delete f; next }
    /^    [a-z_]+:[[:space:]]*[^[:space:]]+[[:space:]]*$/ { k = $1; sub(":", "", k); f[k] = $2; next }
    END { flush() }
  ' "$1"
}

# ── Schema version ────────────────────────────────────────────────────────────
# schema_version DIR TABLE DSN_VAR: prints "<n>", "<n> dirty" or "unknown".
# The DSN is read from the env file and never printed; migrate output is not
# echoed (it can quote the DSN).
schema_version() {
  local dir="$1" table="$2" dsn_var="$3" dsn net out vline
  [[ "$dsn_var" =~ ^[A-Z_]+$ && "$table" =~ ^[a-z_]+$ && "$dir" =~ ^[a-z0-9-]+$ ]] || { printf unknown; return 0; }
  dsn=$(grep -E "^${dsn_var}=" "$ENV_FILE" 2>/dev/null | head -1 | cut -d= -f2- | tr -d "\"'")
  [ -z "$dsn" ] && { printf unknown; return 0; }
  net=$("$DOCKER" inspect -f '{{range $k, $v := .NetworkSettings.Networks}}{{println $k}}{{end}}' "$POSTGRES_CONTAINER" 2>/dev/null | head -1)
  net=${net:-zoikonex-prod-net}
  out=$("$DOCKER" run --rm --network "$net" -v "$DEPLOY_ROOT/services/$dir/migrations:/migrations:ro" \
        "$MIGRATE_IMAGE" -path=/migrations -database="${dsn}&x-migrations-table=${table}" version 2>&1) || true
  vline=$(printf '%s\n' "$out" | grep -E '^[0-9]+( \(dirty\))?$' | tail -1)
  if [ -z "$vline" ]; then printf unknown
  elif [[ "$vline" == *dirty* ]]; then printf '%s dirty' "${vline%% *}"
  else printf '%s' "$vline"
  fi
}

# Database name of a DSN variable (path component), restricted to safe names.
dsn_database() {
  local dsn db
  dsn=$(grep -E "^$1=" "$ENV_FILE" 2>/dev/null | head -1 | cut -d= -f2- | tr -d "\"'")
  db="${dsn#*://}"; db="${db#*/}"; db="${db%%\?*}"
  [[ "$db" =~ ^[a-z0-9_]{1,63}$ ]] && printf '%s' "$db"
}

# Other sessions connected to DB (excluding this query). Prints a count or "".
db_sessions() {
  local db="$1" n
  n=$("$DOCKER" exec "$POSTGRES_CONTAINER" sh -c \
        "psql -U \"\$POSTGRES_USER\" -d postgres -tAc \"SELECT count(*) FROM pg_stat_activity WHERE datname = '$db' AND pid <> pg_backend_pid()\"" 2>/dev/null) || return 1
  n=$(printf '%s' "$n" | tr -d '[:space:]')
  [[ "$n" =~ ^[0-9]+$ ]] || return 1
  printf '%s' "$n"
}

# ── Containers ────────────────────────────────────────────────────────────────
container_exists() { [ -n "$("$DOCKER" ps -a -q --filter "name=^/$1\$" 2>/dev/null)" ]; }
container_image()  { "$DOCKER" inspect -f '{{.Config.Image}}' "$1" 2>/dev/null; }
container_health() { "$DOCKER" inspect -f '{{if .State.Health}}{{.State.Health.Status}}{{else}}{{.State.Status}}{{end}}' "$1" 2>/dev/null || echo missing; }
container_restarts() { "$DOCKER" inspect -f '{{.RestartCount}}' "$1" 2>/dev/null; }
container_mount_rw() { "$DOCKER" inspect -f "{{range .Mounts}}{{if eq .Destination \"$2\"}}{{.RW}}{{end}}{{end}}" "$1" 2>/dev/null; }

# wait_healthy TAG SERVICE...: every container healthy (or running without a
# healthcheck) and running the expected image within HEALTH_TIMEOUT.
wait_healthy() {
  local tag="$1"; shift
  local deadline bad svc name st img
  deadline=$(( $(date +%s) + HEALTH_TIMEOUT ))
  while :; do
    bad=""
    for svc in "$@"; do
      name="zoikonex-prod-$svc"
      st=$(container_health "$name")
      img=$(container_image "$name")
      case "$st" in healthy|running) ;; *) bad="$bad $svc($st)"; continue ;; esac
      [ "$img" = "$REGISTRY/$svc:$tag" ] || bad="$bad $svc(image)"
    done
    [ -z "$bad" ] && return 0
    if [ "$(date +%s)" -ge "$deadline" ]; then
      err "not healthy on ${tag:0:12} after ${HEALTH_TIMEOUT}s:$bad"
      return 1
    fi
    sleep "$POLL_INTERVAL"
  done
}

# http_probe CONTAINER METHOD URL: prints the HTTP status ("000" when none)
# using the container's own busybox wget, so no host port or host tool is
# needed. Only the status: on a 4xx busybox wget prints the status line but no
# headers (verified against busybox in alpine), so a content type is not
# available here. The preflight (G1) checks bodies and content types.
http_probe() {
  local c="$1" method="$2" url="$3" out status
  if [ "$method" = POST ]; then
    out=$("$DOCKER" exec "$c" wget -S -q -O /dev/null --post-data= "$url" 2>&1) || true
  else
    out=$("$DOCKER" exec "$c" wget -S -q -O /dev/null "$url" 2>&1) || true
  fi
  status=$(printf '%s\n' "$out" | grep -Eo 'HTTP/[0-9.]+ [0-9]{3}' | head -1 | awk '{print $2}')
  printf '%s' "${status:-000}"
}
