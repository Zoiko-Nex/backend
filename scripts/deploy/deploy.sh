#!/usr/bin/env bash
#
# Production deploy, run on the VM by .github/workflows/deploy.yml as ONE ssh
# session:  bash ~/backend/.deploy-incoming/<run>-<attempt>/scripts/deploy/deploy.sh
#
# Everything that changes the server happens below, after the exclusive lock:
# migration files, migrations, the Compose file, containers and deployment
# state. The migration gate job before this one only reads.
#
# Phases (services/order-management-provisioning/API.INTEGRATION.md §6.5.1):
#   L   lock                      V   validate state directories
#   P0  recover a pending deployment left by an earlier session
#   P1  Compose version           P2  Compose drift against the approved record
#   P3  Compose switch (pending record, backup, atomic replace, re-hash)
#   P4  Compose config + secret directory
#   M   migrations for rolling services + schema gate (break-glass only here)
#   D0  pull images               D1  Catalogue + IE, probes
#   D2  other services            G1  OMP preflight from the new image
#   D3  stop + remove OMP         D4  OMP gone, no sessions on its database
#   D5a record migration_attempted    D5b ordering migrations
#   D6  schema = ships, clean     D7  start new OMP, health, mounts
#   G2  preflight inside the running OMP
#   D8  completion: approved record, .deployed_sha, env file, history
#
# Inputs (environment): TARGET_SHA, IMAGE_REGISTRY, RUN_ID, RUN_ATTEMPT,
# EXPECTED_PREV_SHA, PREV_REQUIRES, PREV_SHIPS, BREAK_GLASS,
# PENDING_TARGET_SEEN, RESUME_ANCESTRY_OK.
set -Eeuo pipefail
umask 077

SELF_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)"
STAGING="$(cd "$SELF_DIR/../.." && pwd -P)"
# shellcheck source=deploy_lib.sh
. "$SELF_DIR/deploy_lib.sh"

# ── Inputs ────────────────────────────────────────────────────────────────────
TARGET_SHA="${TARGET_SHA:-}"
REGISTRY="${IMAGE_REGISTRY:-}"
RUN_ID="${RUN_ID:-}"
RUN_ATTEMPT="${RUN_ATTEMPT:-}"
EXPECTED_PREV_SHA="${EXPECTED_PREV_SHA:-}"
PREV_REQUIRES="${PREV_REQUIRES:-}"
PREV_SHIPS="${PREV_SHIPS:-}"
BREAK_GLASS="${BREAK_GLASS:-false}"
PENDING_TARGET_SEEN="${PENDING_TARGET_SEEN:-none}"
RESUME_ANCESTRY_OK="${RESUME_ANCESTRY_OK:-false}"

TARGET_COMPOSE="$STAGING/compose/target.yml"
PREV_COMPOSE="$STAGING/compose/prev.yml"
TARGET_MANIFEST="$STAGING/release-compatibility.yaml"
MIGRATIONS_TGZ="$STAGING/migrations.tgz"

# ── Failure handling state ────────────────────────────────────────────────────
declare -A PENDING=()
declare -A APPROVED=()
MODE=preflight        # preflight | normal | resume
PENDING_WRITTEN=0     # this run wrote the pending record
SERVICES_TOUCHED=""   # services this run moved to the target image
OMP_STOPPED=0         # D3 ran in this run
ENTERED_D5A=0
D7_STARTED=0
IN_FAILURE=0

fail() { err "$*"; handle_failure; exit 1; }
on_signal() { err "deploy session interrupted"; handle_failure; exit 1; }
on_unexpected() { err "unexpected failure (line $1)"; handle_failure; exit 1; }
trap on_signal HUP INT TERM
trap 'on_unexpected $LINENO' ERR

# Before D5a: put back what this run changed when it is provably safe.
# After D5a, or while resuming: never restore the previous OMP; only stop and
# remove a new OMP this run started, and leave the pending record for resume.
handle_failure() {
  [ "$IN_FAILURE" = 1 ] && return 0
  IN_FAILURE=1
  # Best effort from here: one failing step must not abandon the rest.
  trap - ERR
  set +e
  if [ "$MODE" = resume ] || [ "$ENTERED_D5A" = 1 ]; then
    if [ "$D7_STARTED" = 1 ]; then
      log "Stopping and removing the new OMP container."
      compose_at "$TARGET_SHA" stop "$OMP_SERVICE" >/dev/null 2>&1
      compose_at "$TARGET_SHA" rm -f "$OMP_SERVICE" >/dev/null 2>&1
    fi
    err "Deployment ${PENDING[run_id]-}-${PENDING[attempt]-} stopped after ordering migrations were attempted. Nothing is rolled back: the previous OMP is not compatible with the migrated schema. Catalogue and IE stay on ${TARGET_SHA:0:12}. Re-run the deploy to resume once the cause is fixed (API.INTEGRATION.md §6.5.1)."
    return 0
  fi
  [ "$MODE" = normal ] && [ "$PENDING_WRITTEN" = 1 ] || return 0
  rollback_pre_migration
}

rollback_pre_migration() {
  local live ok=1 s svc
  log "Rolling back (ordering migrations were not attempted)."
  live=$(render_hash "$LIVE_COMPOSE")
  if [ "$live" = "${PENDING[compose_from_hash]}" ]; then
    : # never switched, or switched back already
  elif [ "$live" = "${PENDING[compose_to_hash]}" ] && [ "${PENDING[backup_state]}" = COMPLETE ]; then
    restore_backup || ok=0
  else
    err "live Compose file matches neither the approved nor the target version; not touching it."
    ok=0
  fi
  if [ -n "$SERVICES_TOUCHED" ]; then
    if [[ "${PENDING[prev_sha]}" =~ $SHA_RE ]]; then
      log "Returning$SERVICES_TOUCHED to ${PENDING[prev_sha]:0:12}."
      for svc in $SERVICES_TOUCHED; do "$DOCKER" pull "$REGISTRY/$svc:${PENDING[prev_sha]}" >/dev/null 2>&1; done
      # shellcheck disable=SC2086
      compose_at "${PENDING[prev_sha]}" up -d --no-deps --no-build $SERVICES_TOUCHED >/dev/null 2>&1 || { err "could not restart the previous services"; ok=0; }
    else
      err "no previous release recorded; services cannot be returned."
      ok=0
    fi
  fi
  if [ "$OMP_STOPPED" = 1 ]; then
    s=$(ordering_version)
    if [[ "$s" =~ ^[0-9]+$ ]] && [ "$s" -ge "${PENDING[prev_requires]}" ] && [ "$s" -le "${PENDING[prev_ships]}" ]; then
      log "Restarting the previous OMP (ordering schema $s is within ${PENDING[prev_requires]}..${PENDING[prev_ships]})."
      compose_at "${PENDING[prev_sha]}" up -d --no-deps --no-build "$OMP_SERVICE" >/dev/null 2>&1 || { err "could not restart the previous OMP"; ok=0; }
    else
      err "NOT restarting the previous OMP: ordering schema '$s' is outside its range ${PENDING[prev_requires]}..${PENDING[prev_ships]}. OMP is stopped; manual intervention required."
      ok=0
    fi
  fi
  if [ "$ok" = 1 ] && archive_pending rolled_back; then
    log "Rolled back to ${PENDING[prev_sha]:0:12}."
  else
    err "Rollback incomplete; the pending record is kept so the next deploy refuses until an operator resolves it."
  fi
}

# ── Helpers bound to the target manifest ──────────────────────────────────────
declare -A M_DIR=() M_TABLE=() M_DSN=() M_REQ=() M_SHIPS=() M_STRAT=() M_DEPS=()
MANIFEST_NAMES=""
load_manifest() {
  local name dir table dsn req ships strat deps
  while IFS='|' read -r name dir table dsn req ships strat deps; do
    [ -z "$name" ] && continue
    [[ "$name" =~ ^[a-z0-9-]+$ && "$dir" =~ ^[a-z0-9-]+$ && "$req" =~ ^[0-9]+$ && "$ships" =~ ^[0-9]+$ ]] ||
      { err "release-compatibility.yaml entry '$name' is malformed"; return 1; }
    M_DIR[$name]=$dir; M_TABLE[$name]=$table; M_DSN[$name]=$dsn
    M_REQ[$name]=$req; M_SHIPS[$name]=$ships; M_STRAT[$name]=$strat; M_DEPS[$name]=$deps
    MANIFEST_NAMES="$MANIFEST_NAMES $name"
  done < <(parse_manifest "$TARGET_MANIFEST")
  [ -n "$MANIFEST_NAMES" ] || { err "release-compatibility.yaml parsed to nothing"; return 1; }
  [ "${M_DIR[ordering]-}" = "$OMP_SERVICE" ] || { err "manifest has no ordering entry for $OMP_SERVICE"; return 1; }
  [ "${M_STRAT[ordering]}" = recreate ] || { err "ordering must declare deploy_strategy: recreate"; return 1; }
  for name in $MANIFEST_NAMES; do
    if [ "${M_STRAT[$name]}" = recreate ] && [ "$name" != ordering ]; then
      err "deploy_strategy recreate is only implemented for ordering, not $name"; return 1
    fi
  done
}
ordering_version() { schema_version "${M_DIR[ordering]}" "${M_TABLE[ordering]}" "${M_DSN[ordering]}"; }

# ── Phase: recovery of a pending deployment (P0) ──────────────────────────────
recover_pending() {
  read_state "$STATE_DIR/pending" PENDING || fail "pending record is unreadable; refusing. Inspect $STATE_DIR/pending."
  local p
  for p in run_id attempt target_sha prev_sha phase compose_from_hash compose_to_hash backup_state migration_attempted; do
    [ -n "${PENDING[$p]-}" ] || fail "pending record lacks $p; refusing."
  done
  [ "${PENDING[kind]-deploy}" = deploy ] || fail "pending record is not a deployment; refusing."
  log "Found pending deployment ${PENDING[run_id]}-${PENDING[attempt]} (target ${PENDING[target_sha]:0:12}, phase ${PENDING[phase]}, migration_attempted=${PENDING[migration_attempted]})."
  if [ "${PENDING[phase]}" = COMPLETING ]; then
    local finished="${PENDING[target_sha]}"
    recover_completion
    PENDING=()
    # The gate computed this run's inputs against the release it saw. If that
    # was not the release just completed, they are stale.
    [ "$finished" = "$EXPECTED_PREV_SHA" ] ||
      fail "Recovered the completion of ${finished:0:12}. The deployed release changed after the gate read it; re-run this workflow."
    read_state "$STATE_DIR/approved" APPROVED || fail "approved record unreadable after recovery."
  elif [ "${PENDING[migration_attempted]}" = false ]; then
    recover_pre_migration
  elif [ "${PENDING[migration_attempted]}" = true ]; then
    MODE=resume
  else
    fail "pending record has an invalid migration_attempted value; refusing."
  fi
}

recover_pre_migration() {
  local live from="${PENDING[compose_from_hash]}" to="${PENDING[compose_to_hash]}"
  [ "$from" = "${APPROVED[compose_hash]-}" ] || fail "pending record's original Compose hash differs from the approved one; inconsistent state, refusing."
  live=$(render_hash "$LIVE_COMPOSE") || fail "cannot hash the live Compose file; refusing."
  if [ "$live" = "$from" ]; then
    log "Live Compose file is the approved version; nothing to restore."
    cleanup_run_files "${PENDING[run_id]}" "${PENDING[attempt]}"
  elif [ "$live" = "$to" ]; then
    restore_backup || fail "the Compose file was switched but its backup is missing or invalid; refusing. Restore the approved file with the Compose sync workflow."
  else
    fail "live Compose file matches neither the approved nor the pending target version; refusing."
  fi
  # The interrupted run may have moved services to its target. Put every
  # service back on the approved release (compose leaves unchanged containers
  # alone); the previous OMP is restarted only when the schema allows it.
  [[ "${PENDING[prev_sha]}" =~ $SHA_RE ]] || fail "pending record's previous release is invalid; refusing."
  log "Returning services to ${PENDING[prev_sha]:0:12}."
  # shellcheck disable=SC2086
  compose_at "${PENDING[prev_sha]}" up -d --no-deps --no-build $D1_SERVICES $D2_SERVICES >/dev/null ||
    fail "could not return services to the previous release."
  # shellcheck disable=SC2086
  wait_healthy "${PENDING[prev_sha]}" $D1_SERVICES $D2_SERVICES || fail "services did not become healthy on the previous release."
  local s; s=$(ordering_version)
  if ! container_exists "$OMP_CONTAINER"; then
    if [[ "$s" =~ ^[0-9]+$ ]] && [ "$s" -ge "${PENDING[prev_requires]:-999999}" ] && [ "$s" -le "${PENDING[prev_ships]:--1}" ]; then
      compose_at "${PENDING[prev_sha]}" up -d --no-deps --no-build "$OMP_SERVICE" >/dev/null || fail "could not restart the previous OMP."
      log "Previous OMP restarted."
    else
      fail "OMP is stopped and ordering schema '$s' is outside the previous release's range; refusing."
    fi
  fi
  archive_pending recovered
}

recover_completion() {
  local live s img
  live=$(render_hash "$LIVE_COMPOSE") || fail "cannot hash the live Compose file; refusing."
  [ "$live" = "${PENDING[compose_to_hash]}" ] || fail "completion recovery: live Compose file is not the pending target; refusing."
  s=$(ordering_version)
  [ "$s" = "${PENDING[target_ships]-}" ] || fail "completion recovery: ordering schema is '$s', want ${PENDING[target_ships]-?}; refusing."
  img=$(container_image "$OMP_CONTAINER")
  [ "$img" = "$REGISTRY/$OMP_SERVICE:${PENDING[target_sha]}" ] || fail "completion recovery: OMP is not running the pending target; refusing."
  [ "$(container_health "$OMP_CONTAINER")" = healthy ] || fail "completion recovery: OMP is not healthy; refusing."
  "$DOCKER" exec "$OMP_CONTAINER" ./server preflight || fail "completion recovery: preflight inside OMP failed; refusing."
  complete_release "${PENDING[target_sha]}" "${PENDING[compose_to_hash]}"
}

# C2-C4, idempotent: safe to repeat after a crash at any point.
complete_release() {
  local sha="$1" hash="$2"
  write_state "$STATE_DIR/approved" "commit=$sha" "compose_hash=$hash" || return 1
  crash_point C2
  printf '%s\n' "$sha" > "$DEPLOY_ROOT/.deployed_sha.tmp" && sync "$DEPLOY_ROOT/.deployed_sha.tmp" &&
    mv -f "$DEPLOY_ROOT/.deployed_sha.tmp" "$DEPLOY_ROOT/.deployed_sha" && sync "$DEPLOY_ROOT" || return 1
  crash_point C3
  update_env_file "$sha" || return 1
  archive_pending completed || return 1
}

# Pins IMAGE_REGISTRY/IMAGE_TAG in the env file for later manual compose use.
# Atomic: temp file in the same directory with the same mode, then rename.
update_env_file() {
  local sha="$1" dir tmp mode
  dir=$(dirname "$ENV_FILE")
  mode=$(stat -c %a "$ENV_FILE") || return 1
  tmp=$(mktemp "$dir/.tmp-env.XXXXXX") || return 1
  awk -v reg="$REGISTRY" -v tag="$sha" '
    /^IMAGE_REGISTRY=/ { print "IMAGE_REGISTRY=" reg; r = 1; next }
    /^IMAGE_TAG=/      { print "IMAGE_TAG=" tag; t = 1; next }
    { print }
    END { if (!r) print "IMAGE_REGISTRY=" reg; if (!t) print "IMAGE_TAG=" tag }
  ' "$ENV_FILE" > "$tmp" && chmod "$mode" "$tmp" && sync "$tmp" && mv -f "$tmp" "$ENV_FILE" && sync "$dir" || { rm -f "$tmp"; return 1; }
}

# ── Phases ────────────────────────────────────────────────────────────────────
validate_inputs() {
  [[ "$TARGET_SHA" =~ $SHA_RE ]] || fail "TARGET_SHA is not a commit SHA."
  [[ "$EXPECTED_PREV_SHA" =~ $SHA_RE ]] || fail "no previous release recorded; the first deployment needs the Compose sync workflow first."
  [[ "$RUN_ID" =~ ^[0-9]{1,20}$ && "$RUN_ATTEMPT" =~ ^[0-9]{1,4}$ ]] || fail "RUN_ID/RUN_ATTEMPT invalid."
  [[ "$PREV_REQUIRES" =~ ^[0-9]+$ && "$PREV_SHIPS" =~ ^[0-9]+$ ]] || fail "previous release's ordering schema range is missing."
  [[ "$REGISTRY" =~ ^[a-z0-9.-]+(/[A-Za-z0-9._-]+)+$ ]] || fail "IMAGE_REGISTRY is invalid."
  case "$BREAK_GLASS" in true|false|"") ;; *) fail "BREAK_GLASS must be true or false." ;; esac
  local real_staging
  real_staging=$(realpath -e "$STAGING")
  [ "$real_staging" = "$(realpath -e "$DEPLOY_ROOT")/.deploy-incoming/$RUN_ID-$RUN_ATTEMPT" ] || fail "staging directory is not this run's."
  local f
  for f in "$TARGET_COMPOSE" "$PREV_COMPOSE" "$TARGET_MANIFEST" "$MIGRATIONS_TGZ"; do
    [ -f "$f" ] && [ ! -L "$f" ] || fail "staged file $(basename "$f") missing."
  done
}

phase_p1() {
  local v
  v=$("$DOCKER" compose version --short 2>/dev/null) || fail "docker compose v2 is not available."
  log "docker compose $v"
  TO_HASH=$(render_hash "$TARGET_COMPOSE") || fail "docker compose cannot render the target file with --no-interpolate --no-path-resolution --no-env-resolution (needs a newer compose)."
}

phase_p2() {
  local live prev
  read_state "$STATE_DIR/approved" APPROVED || fail "no valid approved Compose record. Run the Compose sync workflow (DevOps approval) first."
  [ "${APPROVED[commit]-}" = "$EXPECTED_PREV_SHA" ] || fail "approved record is for ${APPROVED[commit]:-none}, but the deployed release is ${EXPECTED_PREV_SHA:0:12}; refusing."
  live=$(render_hash "$LIVE_COMPOSE") || fail "cannot hash the live Compose file."
  [ "$live" = "${APPROVED[compose_hash]-}" ] || fail "live Compose file has drifted from the approved version (hash ${live:0:12}). Reconcile it with the Compose sync workflow."
  prev=$(render_hash "$PREV_COMPOSE") || fail "cannot hash the previous release's Compose file."
  [ "$prev" = "$live" ] || fail "approved Compose file is not the file committed at ${EXPECTED_PREV_SHA:0:12}; refusing."
  FROM_HASH="$live"
}

install_migrations() {
  local stage dir svc_dir
  stage=$(mktemp -d "$STAGING/.migrations.XXXXXX")
  tar -xzf "$MIGRATIONS_TGZ" -C "$stage" || fail "migration bundle is unreadable."
  for dir in "$stage"/services/*/migrations; do
    svc_dir="$DEPLOY_ROOT/services/$(basename "$(dirname "$dir")")"
    mkdir -p "$svc_dir"
    rm -rf "$svc_dir/migrations.new"
    cp -R "$dir" "$svc_dir/migrations.new"
    rm -rf "$svc_dir/migrations"
    mv "$svc_dir/migrations.new" "$svc_dir/migrations"
  done
  rm -rf "$stage"
  printf '%s\n' "$TARGET_SHA" > "$DEPLOY_ROOT/.migrations_sha"
  log "Migration files installed for ${TARGET_SHA:0:12}."
}

phase_p3() {
  PENDING=(
    [run_id]="$RUN_ID" [attempt]="$RUN_ATTEMPT" [kind]=deploy
    [target_sha]="$TARGET_SHA" [prev_sha]="$EXPECTED_PREV_SHA" [phase]=COMPOSE_SWITCHING
    [compose_from_hash]="$FROM_HASH" [compose_to_hash]="$TO_HASH" [backup_state]=NONE
    [migration_attempted]=false [target_ships]="${M_SHIPS[ordering]}"
    [prev_requires]="$PREV_REQUIRES" [prev_ships]="$PREV_SHIPS"
    [started_at]="$(date -u +%Y%m%dT%H%M%SZ)"
  )
  save_pending || fail "cannot write the pending record."
  PENDING_WRITTEN=1
  crash_point P3.1
  if [ "$FROM_HASH" = "$TO_HASH" ]; then
    log "Compose file unchanged by this release."
  else
    local b
    b=$(make_backup "$RUN_ID" "$RUN_ATTEMPT" "$FROM_HASH") || fail "could not back up the live Compose file."
    set_pending backup_name "${b%% *}" backup_file_sha256 "${b##* }" backup_state COMPLETE || fail "cannot record the backup."
    crash_point P3.2
    atomic_replace "$TARGET_COMPOSE" "$LIVE_COMPOSE" || fail "could not replace the Compose file."
    crash_point P3.3
    [ "$(render_hash "$LIVE_COMPOSE")" = "$TO_HASH" ] || fail "live Compose file does not render to the target hash after the switch."
    log "Compose file switched (${FROM_HASH:0:12} -> ${TO_HASH:0:12})."
  fi
  set_pending phase ROLLING || fail "cannot update the pending record."
}

phase_p4() {
  compose_at "$TARGET_SHA" config --quiet >/dev/null 2>&1 || fail "docker compose config failed for the target release (missing env value?)."
  local dir f mode
  dir=$(grep -E '^ORDERING_SECRETS_DIR=' "$ENV_FILE" 2>/dev/null | head -1 | cut -d= -f2- | tr -d "\"'")
  dir=${dir:-/opt/zoikonex/secrets/ordering}
  [ -d "$dir" ] && [ ! -L "$dir" ] || fail "OMP secrets directory is missing."
  mode=$(stat -c %a "$dir")
  (( (8#$mode & 8#002) == 0 )) || fail "OMP secrets directory is world-writable."
  for f in provider-credentials.json catalogue-credentials.json; do
    [ -f "$dir/$f" ] && [ ! -L "$dir/$f" ] || fail "OMP secret $f is missing or not a regular file."
    mode=$(stat -c %a "$dir/$f")
    (( (8#$mode & 8#027) == 0 )) || fail "OMP secret $f has mode $mode (group write or other access)."
  done
  log "Compose configuration and OMP secret files checked."
}

phase_m() {
  local name failed=0 v
  for name in $MANIFEST_NAMES; do
    [ "${M_STRAT[$name]}" = recreate ] && continue
    log "Applying migrations for $name..."
    compose_at "$TARGET_SHA" --profile migrate run --rm "${name}-migrate" >/dev/null 2>&1 ||
      fail "migrations for $name failed; check whether its version is now dirty."
  done
  printf '%-22s %-9s %-9s %s\n' SERVICE REQUIRED ACTUAL RESULT
  for name in $MANIFEST_NAMES; do
    v=$(schema_version "${M_DIR[$name]}" "${M_TABLE[$name]}" "${M_DSN[$name]}")
    if [ "${M_STRAT[$name]}" = recreate ]; then
      # Never covered by break-glass: the ordering schema must be readable,
      # clean and not ahead of what this release ships.
      if ! [[ "$v" =~ ^[0-9]+$ ]] || [ "$v" -gt "${M_SHIPS[$name]}" ]; then
        printf '%-22s %-9s %-9s %s\n' "$name" "<=${M_SHIPS[$name]}" "$v" FAIL
        fail "ordering schema is '$v'; the release ships ${M_SHIPS[$name]}. Break-glass does not apply to ordering."
      fi
      printf '%-22s %-9s %-9s %s\n' "$name" "<=${M_SHIPS[$name]}" "$v" "ok (migrated at D5)"
      continue
    fi
    if [[ "$v" =~ ^[0-9]+$ ]] && [ "$v" -ge "${M_REQ[$name]}" ]; then
      printf '%-22s %-9s %-9s %s\n' "$name" "${M_REQ[$name]}" "$v" ok
    else
      printf '%-22s %-9s %-9s %s\n' "$name" "${M_REQ[$name]}" "$v" FAIL
      failed=1
    fi
  done
  if [ "$failed" = 1 ]; then
    if [ "$BREAK_GLASS" = true ]; then
      warn "Schema gate FAILED for rolling services but BREAK_GLASS_SKIP_SCHEMA_GATE=true; proceeding (ED-2026-08 §12.3). Break-glass never covers ordering or rollback protection."
    else
      fail "production schema is outside deployments/release-compatibility.yaml (ED-2026-08 §12.3)."
    fi
  fi
}

# D0-D2 put every non-OMP service on the target.
D1_SERVICES=""
D2_SERVICES=""
plan_services() {
  local dep name
  for dep in ${M_DEPS[ordering]//,/ }; do
    [ -n "${M_DIR[$dep]-}" ] || fail "ordering deploy_depends_on names unknown service $dep"
    D1_SERVICES="$D1_SERVICES ${M_DIR[$dep]}"
  done
  for name in $MANIFEST_NAMES; do
    case " $D1_SERVICES $OMP_SERVICE " in *" ${M_DIR[$name]} "*) continue ;; esac
    D2_SERVICES="$D2_SERVICES ${M_DIR[$name]}"
  done
}

phase_d0() {
  local svc
  for svc in $D1_SERVICES $D2_SERVICES $OMP_SERVICE; do
    "$DOCKER" pull "$REGISTRY/$svc:$TARGET_SHA" >/dev/null || fail "could not pull $svc:${TARGET_SHA:0:12}."
  done
  log "Images pulled."
}

phase_d1() {
  SERVICES_TOUCHED="$SERVICES_TOUCHED $D1_SERVICES"
  # shellcheck disable=SC2086
  compose_at "$TARGET_SHA" up -d --no-deps --no-build $D1_SERVICES >/dev/null || fail "could not start$D1_SERVICES."
  # shellcheck disable=SC2086
  wait_healthy "$TARGET_SHA" $D1_SERVICES || fail "Catalogue/IE did not become healthy."
  local c=zoikonex-prod-product-catalogue-commercial base=http://localhost:8082 r
  local probe_product="00000000-0000-4000-8000-000000000000"
  # Catalogue authenticates per route, so an unregistered path is a 404 and the
  # registered route refuses an unauthenticated GET with 401.
  r=$(http_probe "$c" GET "$base/v1/products/$probe_product/zn-deploy-no-such-route")
  [ "$r" = 404 ] || fail "Catalogue control path answered '$r', want 404."
  r=$(http_probe "$c" GET "$base/v1/products/$probe_product/verified-carrier-codes")
  [ "$r" = 401 ] || fail "Catalogue verified-carrier-codes answered '$r' unauthenticated, want 401 (route not registered?)."
  r=$(http_probe "$c" POST "$base/v1/products/$probe_product/verified-carrier-codes")
  [ "$r" = 405 ] || fail "Catalogue verified-carrier-codes answered '$r' to POST, want 405."
  local health
  health=$("$DOCKER" exec zoikonex-prod-integration-ecosystem wget -q -O - http://localhost:8097/health 2>/dev/null) || true
  grep -Eq '"credential_store"[[:space:]]*:[[:space:]]*\{[^}]*"status"[[:space:]]*:[[:space:]]*"up"' <<< "$health" ||
    fail "IE reports its credential store is not up (Vault)."
  log "Catalogue and IE are on ${TARGET_SHA:0:12}; routes and credential store verified."
}

phase_d2() {
  SERVICES_TOUCHED="$SERVICES_TOUCHED $D2_SERVICES"
  # shellcheck disable=SC2086
  compose_at "$TARGET_SHA" up -d --no-deps --no-build $D2_SERVICES >/dev/null || fail "could not start the other services."
  # shellcheck disable=SC2086
  wait_healthy "$TARGET_SHA" $D2_SERVICES || fail "services did not become healthy."
  log "Other services are on ${TARGET_SHA:0:12}."
}

phase_g1() {
  log "Preflight from the new OMP image:"
  compose_at "$TARGET_SHA" run --rm --no-deps -T --entrypoint ./server "$OMP_SERVICE" preflight ||
    fail "OMP preflight failed; the release is not activated."
}

phase_d3_d4() {
  local db n deadline
  OMP_STOPPED=1
  compose_at "$TARGET_SHA" stop "$OMP_SERVICE" >/dev/null 2>&1 || fail "could not stop OMP."
  compose_at "$TARGET_SHA" rm -f "$OMP_SERVICE" >/dev/null 2>&1 || fail "could not remove the OMP container."
  container_exists "$OMP_CONTAINER" && fail "an OMP container still exists after removal."
  db=$(dsn_database "${M_DSN[ordering]}") || true
  [ -n "$db" ] || fail "cannot determine the ordering database name."
  deadline=$(( $(date +%s) + DRAIN_TIMEOUT ))
  while :; do
    n=$(db_sessions "$db") || fail "cannot count sessions on the ordering database."
    [ "$n" = 0 ] && break
    [ "$(date +%s)" -ge "$deadline" ] && fail "$n session(s) still connected to the ordering database after ${DRAIN_TIMEOUT}s."
    sleep "$POLL_INTERVAL"
  done
  log "OMP stopped; no sessions on the ordering database."
}

phase_d5_d6() {
  local s
  s=$(ordering_version)
  [[ "$s" =~ ^[0-9]+$ ]] || fail "ordering schema is '$s' before migrating; refusing."
  if [ "${PENDING[migration_attempted]}" != true ]; then
    ENTERED_D5A=1
    set_pending migration_attempted true schema_before "$s" || fail "cannot record the migration attempt."
    crash_point D5a
  fi
  if [ "$s" -lt "${PENDING[target_ships]}" ]; then
    log "Migrating ordering from $s to ${PENDING[target_ships]}..."
    compose_at "$TARGET_SHA" --profile migrate run --rm ordering-migrate >/dev/null 2>&1 || fail "ordering migrations failed."
    crash_point D5b
  fi
  s=$(ordering_version)
  [ "$s" = "${PENDING[target_ships]}" ] || fail "ordering schema is '$s' after migrating, want ${PENDING[target_ships]}."
  log "Ordering schema at $s."
}

phase_d7_g2() {
  D7_STARTED=1
  compose_at "$TARGET_SHA" up -d --no-deps --no-build "$OMP_SERVICE" >/dev/null || fail "could not start the new OMP."
  crash_point D7
  wait_healthy "$TARGET_SHA" "$OMP_SERVICE" || fail "new OMP did not become healthy."
  [ "$(container_restarts "$OMP_CONTAINER")" = 0 ] || fail "new OMP restarted while starting."
  [ "$(container_mount_rw "$OMP_CONTAINER" "$OMP_SECRETS_MOUNT")" = false ] || fail "OMP secrets are not mounted read-only."
  log "Preflight inside the running OMP:"
  "$DOCKER" exec "$OMP_CONTAINER" ./server preflight || fail "OMP preflight failed in the running container."
}

phase_d8() {
  set_pending phase COMPLETING || fail "cannot record completion."
  crash_point C1
  complete_release "$TARGET_SHA" "${PENDING[compose_to_hash]}" || fail "completion failed; re-run the deploy to finish it."
  log "Deploy of ${TARGET_SHA:0:12} complete."
  cleanup_images
}

# Keeps this release and the previous one, and every OMP image (a stopped
# previous OMP may be needed to investigate). Never fails the deploy.
cleanup_images() {
  set +e
  local keep=" $TARGET_SHA $EXPECTED_PREV_SHA " ref tag
  "$DOCKER" images --filter "reference=$REGISTRY/*" --format '{{.Repository}}:{{.Tag}}' 2>/dev/null |
    while read -r ref; do
      tag="${ref##*:}"
      case "$ref" in "$REGISTRY/$OMP_SERVICE:"*) continue ;; esac
      case "$keep" in *" $tag "*) ;; *) "$DOCKER" rmi "$ref" >/dev/null 2>&1 ;; esac
    done
  "$DOCKER" image prune -f >/dev/null 2>&1
  set -e
}

# ── Resume ────────────────────────────────────────────────────────────────────
resume_checks() {
  local s live img
  if [ "$TARGET_SHA" != "${PENDING[target_sha]}" ]; then
    [ "$PENDING_TARGET_SEEN" = "${PENDING[target_sha]}" ] && [ "$RESUME_ANCESTRY_OK" = true ] ||
      fail "a deployment of ${PENDING[target_sha]:0:12} attempted ordering migrations and did not finish; ${TARGET_SHA:0:12} is not a verified descendant of it. Deploy ${PENDING[target_sha]:0:12} or a descendant."
    [ "$TO_HASH" = "${PENDING[compose_to_hash]}" ] ||
      fail "${TARGET_SHA:0:12} changes the Compose file relative to the unfinished deployment; finish ${PENDING[target_sha]:0:12} first."
  fi
  [ "${PENDING[prev_sha]}" = "$EXPECTED_PREV_SHA" ] || fail "pending record's previous release differs from the deployed one; refusing."
  live=$(render_hash "$LIVE_COMPOSE") || fail "cannot hash the live Compose file."
  [ "$live" = "${PENDING[compose_to_hash]}" ] || fail "live Compose file is not the pending deployment's; refusing to resume."
  s=$(ordering_version)
  [[ "$s" =~ ^[0-9]+$ ]] || fail "ordering schema is '$s' (dirty or unreadable); refusing to resume. Repair the ordering database first."
  [ -n "${PENDING[schema_before]-}" ] || fail "pending record lacks schema_before; refusing."
  if [ "$s" -lt "${PENDING[schema_before]}" ] || [ "$s" -gt "${PENDING[target_ships]}" ]; then
    fail "ordering schema $s is outside ${PENDING[schema_before]}..${PENDING[target_ships]}; refusing to resume."
  fi
  if [ "$TARGET_SHA" != "${PENDING[target_sha]}" ]; then
    # The new target must be able to finish the migration from here.
    [ "${M_SHIPS[ordering]}" -ge "$s" ] || fail "${TARGET_SHA:0:12} ships ordering ${M_SHIPS[ordering]}, below the database's $s; refusing."
  fi
  if container_exists "$OMP_CONTAINER"; then
    img=$(container_image "$OMP_CONTAINER")
    case "$img" in
      "$REGISTRY/$OMP_SERVICE:${PENDING[target_sha]}"|"$REGISTRY/$OMP_SERVICE:$TARGET_SHA") ;;
      *) fail "an OMP container from another release is present; refusing to resume." ;;
    esac
  fi
  if [ "$TARGET_SHA" != "${PENDING[target_sha]}" ]; then
    local old_run="${PENDING[run_id]}" old_attempt="${PENDING[attempt]}"
    archive_pending superseded || fail "cannot archive the superseded record."
    PENDING[run_id]="$RUN_ID"; PENDING[attempt]="$RUN_ATTEMPT"
    PENDING[target_sha]="$TARGET_SHA"; PENDING[target_ships]="${M_SHIPS[ordering]}"
    unset 'PENDING[outcome]' 'PENDING[finished_at]'
    save_pending || fail "cannot write the pending record."
    log "Superseded unfinished deployment $old_run-$old_attempt with ${TARGET_SHA:0:12}."
  fi
  log "Resuming deployment of ${TARGET_SHA:0:12} (ordering schema $s). No automatic rollback while resuming."
}

# ── Main ──────────────────────────────────────────────────────────────────────
main() {
  require_utilities || exit 1
  validate_inputs
  ensure_state_dirs || exit 1
  acquire_lock "deploy-$RUN_ID-$RUN_ATTEMPT" || exit 1
  ensure_state_dirs || exit 1
  load_manifest || exit 1
  plan_services

  local deployed
  deployed=$(tr -cd '0-9a-f' 2>/dev/null < "$DEPLOY_ROOT/.deployed_sha" || true)
  [ "$deployed" = "$EXPECTED_PREV_SHA" ] || fail "the deployed release changed after the gate read it (now ${deployed:0:12}); re-run this workflow."

  phase_p1
  if [ -f "$STATE_DIR/approved" ]; then read_state "$STATE_DIR/approved" APPROVED || fail "approved record is invalid; refusing."; fi
  if [ -e "$STATE_DIR/pending" ] || [ -L "$STATE_DIR/pending" ]; then
    recover_pending
  fi

  if [ "$MODE" = resume ]; then
    resume_checks
    install_migrations
    phase_p4
    phase_d0
    phase_d1
    phase_d2
    phase_g1
    if container_exists "$OMP_CONTAINER"; then phase_d3_d4; fi
    phase_d5_d6
    phase_d7_g2
    phase_d8
    return 0
  fi

  phase_p2
  install_migrations
  MODE=normal
  phase_p3
  phase_p4
  phase_m
  phase_d0
  phase_d1
  phase_d2
  phase_g1
  phase_d3_d4
  phase_d5_d6
  phase_d7_g2
  phase_d8
}

main "$@"
