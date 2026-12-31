#!/usr/bin/env bash
#
# Tests for scripts/deploy/{deploy_lib.sh,deploy.sh,compose_sync.sh}.
#
# Runs the real scripts against a fake `docker` (containers, schema versions,
# probes and failures are files under $FAKE) and the real util-linux `flock`,
# in a throwaway DEPLOY_ROOT. No network, no real Docker, no VM. Crashes are
# simulated with SIGKILL at named points (DEPLOY_TEST_HOOKS=1), so no trap or
# cleanup runs, exactly as when an ssh session dies.
#
# Usage: bash scripts/ci/test-deploy-lib.sh [name-filter]
# Needs: bash 4+, GNU coreutils, util-linux flock, tar, awk. Linux only.
set -uo pipefail

REPO="$(cd "$(dirname "$0")/../.." && pwd -P)"
FILTER="${1:-}"
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT

PREV=1111111111111111111111111111111111111111
TARGET=2222222222222222222222222222222222222222
NEXT=3333333333333333333333333333333333333333
OTHER=4444444444444444444444444444444444444444
REG=registry.example.test/proj/images
CANARY_PW=S3CRETPW-canary
CANARY_CLIENT=CLIENTID-canary

PASS=0; FAIL=0; FAILED_NAMES=""
ALL_LOGS="$WORK/all.log"; : > "$ALL_LOGS"

# ── Fake docker ───────────────────────────────────────────────────────────────
mkdir -p "$WORK/bin"
cat > "$WORK/bin/docker" <<'FAKE'
#!/usr/bin/env bash
# Fake docker for deploy tests. State and knobs live under $FAKE.
F="$FAKE"; K="$F/k"
echo "docker $*" >> "$F/calls"
knob() { [ -f "$K/$1" ]; }
kval() { cat "$K/$1" 2>/dev/null; }
cfile() { echo "$F/containers/$1"; }
cget() { grep -E "^$2=" "$(cfile "$1")" 2>/dev/null | head -1 | cut -d= -f2-; }
unhealthy_for() { grep -qxE "$1:($2|\*)" "$K/unhealthy" 2>/dev/null; }

if [ "$1" = compose ]; then
  shift
  files=(); profile=""
  while [ $# -gt 0 ]; do
    case "$1" in
      -f) files+=("$2"); shift 2 ;;
      --env-file) shift 2 ;;
      --profile) profile="$2"; shift 2 ;;
      *) break ;;
    esac
  done
  sub="$1"; shift
  case "$sub" in
    version) echo "2.29.7"; exit 0 ;;
    config)
      if [ "$1" = --quiet ]; then knob config_fail && exit 1; exit 0; fi
      [ -f "${files[0]}" ] || exit 1
      knob render_fail && exit 1
      grep -v '^[[:space:]]*#' "${files[0]}"; exit 0 ;;
    up)
      svcs=()
      for a in "$@"; do case "$a" in -*) ;; *) svcs+=("$a") ;; esac; done
      knob up_fail && exit 1
      for s in "${svcs[@]}"; do
        h=healthy; unhealthy_for "$s" "$IMAGE_TAG" && h=unhealthy
        c="zoikonex-prod-$s"
        printf 'image=%s/%s:%s\nhealth=%s\nrestarts=%s\nrw=%s\n' "$IMAGE_REGISTRY" "$s" "$IMAGE_TAG" "$h" \
          "$(kval restarts || echo 0)" "$(kval omp_rw || echo false)" > "$(cfile "$c")"
        echo "up $s $IMAGE_TAG" >> "$F/events"
      done
      exit 0 ;;
    stop) for s in "$@"; do [ -f "$(cfile "zoikonex-prod-$s")" ] && sed -i 's/^health=.*/health=exited/' "$(cfile "zoikonex-prod-$s")"; done; exit 0 ;;
    rm) for s in "$@"; do case "$s" in -*) ;; *) rm -f "$(cfile "zoikonex-prod-$s")"; echo "rm $s" >> "$F/events" ;; esac; done; exit 0 ;;
    pull) exit 0 ;;
    run)
      svc=""; rest=()
      while [ $# -gt 0 ]; do
        case "$1" in
          --rm|--no-deps|-T) shift ;;
          --entrypoint) shift 2 ;;
          *) if [ -z "$svc" ]; then svc="$1"; else rest+=("$1"); fi; shift ;;
        esac
      done
      case "$svc" in
        *-migrate)
          n="${svc%-migrate}"
          echo "migrate $n" >> "$F/events"
          knob "migrate_fail_$n" && { echo "error: postgres://u:${CANARY_PW}@postgres/x failed"; exit 1; }
          if [ "$n" = ordering ]; then
            [ -f "$K/ordering_migrate_result" ] && cp "$K/ordering_migrate_result" "$F/schema/ordering_schema_migrations" ||
              kval ordering_ships > "$F/schema/ordering_schema_migrations"
            knob ordering_migrate_exit_fail && exit 1
          fi
          exit 0 ;;
        order-management-provisioning)
          echo "g1 $IMAGE_TAG" >> "$F/events"
          [ -f "$K/g1_sleep" ] && sleep "$(kval g1_sleep)"
          if knob g1_fail; then echo "FAIL brand x"; echo "PREFLIGHT FAILED"; exit 1; fi
          echo "PREFLIGHT PASSED"; exit 0 ;;
      esac
      exit 1 ;;
  esac
  exit 1
fi

case "$1" in
  ps)
    name=$(printf '%s\n' "$@" | grep -oE '\^/[a-z0-9-]+' | sed 's#^\^/##')
    [ -f "$(cfile "$name")" ] && echo "cid-$name"
    exit 0 ;;
  inspect)
    fmt="$3"; name="$4"
    if [ "$name" = zoikonex-prod-postgres ]; then echo zoikonex-prod-net; exit 0; fi
    [ -f "$(cfile "$name")" ] || exit 1
    case "$fmt" in
      *Config.Image*) cget "$name" image ;;
      *Health*) cget "$name" health ;;
      *RestartCount*) cget "$name" restarts ;;
      *Mounts*) cget "$name" rw ;;
    esac
    exit 0 ;;
  run)
    dsn=$(printf '%s\n' "$@" | grep -- '-database=' | head -1)
    table=$(printf '%s' "$dsn" | grep -oE 'x-migrations-table=[a-z_]+' | cut -d= -f2)
    v=$(cat "$F/schema/$table" 2>/dev/null || echo ERR)
    echo "connecting with ${dsn#-database=}"
    if [ "$v" = ERR ]; then echo "error: dial tcp: ${dsn#-database=}"; exit 1; fi
    echo "$v"; exit 0 ;;
  exec)
    c="$2"; shift 2
    [ "$c" = zoikonex-prod-postgres ] && { kval sessions || echo 0; exit 0; }
    [ -f "$(cfile "$c")" ] || exit 1
    case "$c" in
      zoikonex-prod-order-management-provisioning)
        echo "g2 $(cget "$c" image)" >> "$F/events"
        if knob g2_fail; then echo "PREFLIGHT FAILED"; exit 1; fi
        echo "PREFLIGHT PASSED"; exit 0 ;;
      zoikonex-prod-product-catalogue-commercial)
        url="${*: -1}"; post=0; case "$*" in *--post-data*) post=1 ;; esac
        case "$url" in
          *zn-deploy-no-such-route) printf '  HTTP/1.1 404 Not Found\n  Content-Type: text/plain; charset=utf-8\n' ;;
          *verified-carrier-codes)
            if [ "$post" = 1 ]; then printf '  HTTP/1.1 405 Method Not Allowed\n  Content-Type: text/plain; charset=utf-8\n'
            elif knob cat_route_missing; then printf '  HTTP/1.1 404 Not Found\n  Content-Type: text/plain; charset=utf-8\n'
            else printf '  HTTP/1.1 401 Unauthorized\n  Content-Type: application/json\n'; fi ;;
        esac
        exit 1 ;;
      zoikonex-prod-integration-ecosystem)
        printf '{"status":"healthy","checks":{"postgres":{"status":"up"},"credential_store":{"status":"%s"}}}' "$(kval ie_store || echo up)"
        exit 0 ;;
    esac
    exit 1 ;;
  pull|images|rmi|image) exit 0 ;;
esac
exit 1
FAKE
chmod +x "$WORK/bin/docker"

# ── Fixture ───────────────────────────────────────────────────────────────────
MANIFEST='version: 1
services:
  identity:
    dir: identity-tenancy
    table: identity_schema_migrations
    dsn_var: IDENTITY_MIGRATE_DSN
    requires_schema: 3
    ships_schema: 3
  catalogue:
    dir: product-catalogue-commercial
    table: catalogue_schema_migrations
    dsn_var: CATALOGUE_MIGRATE_DSN
    requires_schema: 2
    ships_schema: 2
  integration:
    dir: integration-ecosystem
    table: integration_schema_migrations
    dsn_var: INTEGRATION_MIGRATE_DSN
    requires_schema: 4
    ships_schema: 4
  ordering:
    dir: order-management-provisioning
    table: ordering_schema_migrations
    dsn_var: ORDERING_MIGRATE_DSN
    # 7 is the recreate release under test
    requires_schema: 7
    ships_schema: 7
    deploy_strategy: recreate
    deploy_depends_on: catalogue,integration'

compose_v() { # compose_v LABEL: a distinct, valid fake Compose file
  printf '# %s\nname: zoikonex-prod\nservices:\n  order-management-provisioning:\n    image: x\n    environment:\n      MARKER: %s\n' "$1" "$1"
}

hash_of() { FAKE="$FAKE" "$WORK/bin/docker" compose -f "$1" config --no-interpolate --no-path-resolution --no-env-resolution --format json | sha256sum | cut -c1-64; }

setup() {
  T="$WORK/t-$1"; mkdir -p "$T"
  ROOT="$T/root"; FAKE="$T/fake"; SECRETS="$T/secrets"
  mkdir -p "$ROOT/deployments" "$ROOT/services" "$FAKE/k" "$FAKE/containers" "$FAKE/schema" "$SECRETS"
  : > "$FAKE/calls"; : > "$FAKE/events"
  chmod 700 "$SECRETS"
  printf '[{"client_id":"%s-p"}]' "$CANARY_CLIENT" > "$SECRETS/provider-credentials.json"
  printf '[{"client_id":"%s-c"}]' "$CANARY_CLIENT" > "$SECRETS/catalogue-credentials.json"
  chmod 600 "$SECRETS"/*.json
  compose_v prev > "$ROOT/deployments/docker-compose.production.yml"
  compose_v prev > "$T/prev.yml"
  compose_v target > "$T/target.yml"
  {
    echo "IMAGE_REGISTRY=$REG"
    echo "IMAGE_TAG=$PREV"
    for v in IDENTITY CATALOGUE INTEGRATION ORDERING; do
      db=$(echo "$v" | tr 'A-Z' 'a-z')
      echo "${v}_MIGRATE_DSN=postgresql://postgres:${CANARY_PW}@postgres:5432/${db}_db?sslmode=require"
    done
    echo "ORDERING_SECRETS_DIR=$SECRETS"
    echo "KEEP_ME=1"
  } > "$ROOT/deployments/.env.production"
  chmod 640 "$ROOT/deployments/.env.production"
  echo "$PREV" > "$ROOT/.deployed_sha"
  printf '%s\n' "$MANIFEST" > "$T/manifest.yaml"
  mkdir -p "$T/mig/services/order-management-provisioning/migrations" "$T/mig/services/identity-tenancy/migrations"
  touch "$T/mig/services/order-management-provisioning/migrations/000007_x.up.sql" "$T/mig/services/identity-tenancy/migrations/000003_y.up.sql"
  tar -czf "$T/migrations.tgz" -C "$T/mig" services
  echo 3 > "$FAKE/schema/identity_schema_migrations"
  echo 2 > "$FAKE/schema/catalogue_schema_migrations"
  echo 4 > "$FAKE/schema/integration_schema_migrations"
  echo 6 > "$FAKE/schema/ordering_schema_migrations"
  echo 7 > "$FAKE/k/ordering_ships"
  # Running previous release.
  for s in identity-tenancy product-catalogue-commercial integration-ecosystem order-management-provisioning; do
    printf 'image=%s/%s:%s\nhealth=healthy\nrestarts=0\nrw=false\n' "$REG" "$s" "$PREV" > "$FAKE/containers/zoikonex-prod-$s"
  done
  mkdir -p "$ROOT/.deploy_state"; chmod 700 "$ROOT/.deploy_state"
  printf 'commit=%s\ncompose_hash=%s\n' "$PREV" "$(hash_of "$T/prev.yml")" > "$ROOT/.deploy_state/approved"
  RUN=100; OUT="$T/out"; : > "$OUT"
}

# stage RUN [TARGET_COMPOSE]: builds this run's staging directory.
stage() {
  local st="$ROOT/.deploy-incoming/$1-1"
  rm -rf "$st"; mkdir -p "$st/scripts/deploy" "$st/compose"
  cp "$REPO"/scripts/deploy/*.sh "$st/scripts/deploy/"
  cp "${2:-$T/target.yml}" "$st/compose/target.yml"
  cp "${4:-$T/prev.yml}" "$st/compose/prev.yml"
  cp "${3:-$T/prev.yml}" "$st/compose/deployed.yml"
  cp "$T/manifest.yaml" "$st/release-compatibility.yaml"
  cp "$T/migrations.tgz" "$st/migrations.tgz"
  echo "$st"
}

# deploy [VAR=VALUE...]: runs one deploy session; sets RC; output appended to $OUT.
deploy() {
  RUN=$((RUN + 1))
  # The previous release's committed Compose file follows EXPECTED_PREV_SHA.
  local prevfile="$T/prev.yml" a
  for a in "$@"; do [ "$a" = "EXPECTED_PREV_SHA=$TARGET" ] && prevfile="$T/target.yml"; done
  local st; st=$(stage "$RUN" "${TARGET_COMPOSE_FILE:-$T/target.yml}" "$T/prev.yml" "$prevfile")
  env -i PATH="$WORK/bin:$PATH" HOME="$T" FAKE="$FAKE" CANARY_PW="$CANARY_PW" DEPLOY_ROOT="$ROOT" \
    TARGET_SHA="$TARGET" IMAGE_REGISTRY="$REG" RUN_ID="$RUN" RUN_ATTEMPT=1 EXPECTED_PREV_SHA="$PREV" \
    PREV_REQUIRES=6 PREV_SHIPS=6 BREAK_GLASS=false PENDING_TARGET_SEEN=none RESUME_ANCESTRY_OK=false \
    LOCK_WAIT=1 HEALTH_TIMEOUT=1 DRAIN_TIMEOUT=1 POLL_INTERVAL=0.1 DEPLOY_TEST_HOOKS=1 \
    "$@" bash "$st/scripts/deploy/deploy.sh" >> "$OUT" 2>&1
  RC=$?
  echo "--- rc=$RC" >> "$OUT"
}

sync_run() { # sync_run MODE [VAR=VALUE...]
  RUN=$((RUN + 1))
  local mode="$1"; shift
  local st; st=$(stage "$RUN" "$T/target.yml" "${DEPLOYED_FILE:-$T/prev.yml}")
  env -i PATH="$WORK/bin:$PATH" HOME="$T" FAKE="$FAKE" CANARY_PW="$CANARY_PW" DEPLOY_ROOT="$ROOT" \
    SYNC_MODE="$mode" RUN_ID="$RUN" RUN_ATTEMPT=1 DEPLOYED_SHA_SEEN="$(cat "$ROOT/.deployed_sha")" \
    LOCK_WAIT=1 DEPLOY_TEST_HOOKS=1 "$@" bash "$st/scripts/deploy/compose_sync.sh" >> "$OUT" 2>&1
  RC=$?
  echo "--- rc=$RC" >> "$OUT"
}

# ── Assertions ────────────────────────────────────────────────────────────────
CUR=""; CUR_OK=1
fail_t() { CUR_OK=0; printf '    FAIL: %s\n' "$*"; }
expect_rc() { [ "$RC" = "$1" ] || fail_t "exit code $RC, want $1"; }
expect_out() { grep -qF -- "$1" "$OUT" || fail_t "output lacks: $1"; }
expect_no_out() { ! grep -qF -- "$1" "$OUT" || fail_t "output has: $1"; }
state() { grep -E "^$2=" "$ROOT/.deploy_state/$1" 2>/dev/null | cut -d= -f2-; }
expect_state() { [ "$(state "$1" "$2")" = "$3" ] || fail_t "$1.$2 is '$(state "$1" "$2")', want '$3'"; }
expect_no_pending() { [ ! -e "$ROOT/.deploy_state/pending" ] || fail_t "pending record exists"; }
expect_pending() { [ -f "$ROOT/.deploy_state/pending" ] || fail_t "no pending record"; }
img() { grep '^image=' "$FAKE/containers/zoikonex-prod-$1" 2>/dev/null | cut -d= -f2; }
expect_img() { [ "$(img "$1")" = "$REG/$1:$2" ] || fail_t "$1 runs '$(img "$1")', want tag ${2:0:6}"; }
expect_no_container() { [ ! -f "$FAKE/containers/zoikonex-prod-$1" ] || fail_t "$1 container exists"; }
live_hash() { hash_of "$ROOT/deployments/docker-compose.production.yml"; }
expect_live() { [ "$(live_hash)" = "$(hash_of "$1")" ] || fail_t "live Compose file is not $(basename "$1")"; }
# No pipelines into grep -q here: with pipefail, an early grep exit would
# SIGPIPE the writer and turn a match into a failure.
expect_history() { grep -qx "outcome=$1" "$ROOT"/.deploy_state/history/* 2>/dev/null || fail_t "no history record with outcome $1"; }
schema() { cat "$FAKE/schema/ordering_schema_migrations"; }
expect_completed() {
  expect_rc 0; expect_no_pending
  expect_state approved commit "$TARGET"; expect_state approved compose_hash "$(hash_of "$T/target.yml")"
  [ "$(cat "$ROOT/.deployed_sha")" = "$TARGET" ] || fail_t ".deployed_sha not updated"
  grep -qx "IMAGE_TAG=$TARGET" "$ROOT/deployments/.env.production" || fail_t "env file IMAGE_TAG not updated"
  grep -qx "KEEP_ME=1" "$ROOT/deployments/.env.production" || fail_t "env file lost other lines"
  [ "$(stat -c %a "$ROOT/deployments/.env.production")" = 640 ] || fail_t "env file mode changed"
  expect_live "$T/target.yml"; [ "$(schema)" = 7 ] || fail_t "ordering schema $(schema), want 7"
  for s in identity-tenancy product-catalogue-commercial integration-ecosystem order-management-provisioning; do expect_img "$s" "$TARGET"; done
  expect_history completed
}
expect_untouched() { # nothing changed by a refused run
  expect_state approved commit "$PREV"; expect_live "$T/prev.yml"
  [ "$(cat "$ROOT/.deployed_sha")" = "$PREV" ] || fail_t ".deployed_sha changed"
  ! grep -q '^up ' "$FAKE/events" || fail_t "containers were changed"
  ! grep -q '^migrate ' "$FAKE/events" || fail_t "migrations ran"
}
expect_rolled_back() {
  expect_rc 1; expect_no_pending; expect_history rolled_back
  expect_state approved commit "$PREV"; expect_live "$T/prev.yml"
  [ "$(cat "$ROOT/.deployed_sha")" = "$PREV" ] || fail_t ".deployed_sha changed"
  grep -qx "IMAGE_TAG=$PREV" "$ROOT/deployments/.env.production" || fail_t "env file changed on rollback"
}

t() { # t NAME: begin a test
  CUR="$1"; CUR_OK=1
  case "$1" in *"$FILTER"*) ;; *) return 1 ;; esac
  printf '%s\n' "- $1"
  setup "$(echo "$1" | tr -c 'a-z0-9' '_')"
}
done_t() {
  cat "$OUT" >> "$ALL_LOGS"
  for leak in "$CANARY_PW" "$CANARY_CLIENT" "postgresql://"; do
    grep -qF -- "$leak" "$OUT" && fail_t "output leaks '$leak'"
  done
  if [ "$CUR_OK" = 1 ]; then PASS=$((PASS + 1)); else FAIL=$((FAIL + 1)); FAILED_NAMES="$FAILED_NAMES
  $CUR"; sed 's/^/      | /' "$OUT" | tail -25; fi
}

# ══ Tests ═════════════════════════════════════════════════════════════════════

if t "happy path: full recreate deploy completes"; then
  deploy
  expect_completed
  n=0; for b in "$ROOT"/.deploy_state/backups/compose-*-1-*.yml; do [[ "$(basename "$b")" =~ ^compose-[0-9]+-1-[a-f0-9]{64}\.yml$ ]] && n=$((n + 1)); done
  [ "$n" = 1 ] || fail_t "no backup"
  [ "$(stat -c %a "$ROOT/.deploy_state/backups/"compose-*.yml)" = 600 ] || fail_t "backup mode"
  [ -f "$ROOT/services/order-management-provisioning/migrations/000007_x.up.sql" ] || fail_t "migration files not installed"
  grep -q '^g1 '"$TARGET" "$FAKE/events" || fail_t "G1 not run"
  grep -q '^g2 ' "$FAKE/events" || fail_t "G2 not run"
  # Ordering migrated only after OMP was removed.
  awk '/^rm order-management-provisioning/{r=NR} /^migrate ordering/{m=NR} END{exit !(r && m && r<m)}' "$FAKE/events" || fail_t "ordering migrated before OMP removal"
  awk '/^up product-catalogue-commercial/{c=NR} /^up order-management-provisioning/{o=NR} END{exit !(c && o && c<o)}' "$FAKE/events" || fail_t "OMP started before Catalogue"
  [ "$(stat -c %a "$ROOT/.deploy_state")" = 700 ] || fail_t "state dir mode"
  done_t
fi

if t "unchanged Compose file: no backup, completes"; then
  cp "$T/prev.yml" "$T/target.yml"
  deploy
  expect_rc 0; expect_no_pending
  [ -z "$(ls "$ROOT/.deploy_state/backups")" ] || fail_t "unexpected backup"
  expect_out "Compose file unchanged"
  done_t
fi

if t "retry of a completed deploy is a no-op success"; then
  deploy; expect_completed
  : > "$FAKE/events"
  deploy EXPECTED_PREV_SHA="$TARGET"
  expect_rc 0; expect_no_pending
  ! grep -q '^migrate ordering' "$FAKE/events" || fail_t "ordering migrated again"
  done_t
fi

if t "lock held: second session refuses and changes nothing"; then
  ( flock "$ROOT/.deploy_state/lock" sleep 4 ) & holder=$!
  sleep 0.5
  deploy
  expect_rc 1; expect_out "deployment lock held"; expect_untouched; expect_no_pending
  wait "$holder"
  done_t
fi

if t "concurrent deploys: one runs, the other waits then refuses"; then
  echo 3 > "$FAKE/k/g1_sleep"
  RUN=200; st=$(stage 201)
  env -i PATH="$WORK/bin:$PATH" HOME="$T" FAKE="$FAKE" CANARY_PW="$CANARY_PW" DEPLOY_ROOT="$ROOT" TARGET_SHA="$TARGET" IMAGE_REGISTRY="$REG" \
    RUN_ID=201 RUN_ATTEMPT=1 EXPECTED_PREV_SHA="$PREV" PREV_REQUIRES=6 PREV_SHIPS=6 LOCK_WAIT=1 HEALTH_TIMEOUT=1 DRAIN_TIMEOUT=1 POLL_INTERVAL=0.1 \
    bash "$st/scripts/deploy/deploy.sh" > "$T/a.out" 2>&1 & a=$!
  sleep 1
  RUN=201; deploy
  expect_rc 1; expect_out "deployment lock held"
  wait "$a"; arc=$?
  cat "$T/a.out" >> "$OUT"
  [ "$arc" = 0 ] || fail_t "first deploy exit $arc"
  expect_state approved commit "$TARGET"
  done_t
fi

if t "Compose sync during a deploy waits on the same lock"; then
  ( flock "$ROOT/.deploy_state/lock" sleep 3 ) & holder=$!
  sleep 0.5
  sync_run inspect
  expect_rc 1; expect_out "deployment lock held"
  wait "$holder"
  done_t
fi

if t "lock released after a failed deploy"; then
  touch "$FAKE/k/g1_fail"
  deploy; expect_rc 1
  flock -n "$ROOT/.deploy_state/lock" true || fail_t "lock still held after failure"
  done_t
fi

if t "missing flock: refuses before changing anything"; then
  mkdir -p "$T/nf"
  for u in bash sha256sum stat realpath mktemp sync mv cp tar awk grep sed id date tr head cut dirname basename rm mkdir chmod sleep cat ls printf env gzip wc sort; do
    p=$(command -v "$u") && ln -sf "$p" "$T/nf/$u"
  done
  RUN=300; st=$(stage 301)
  env -i PATH="$WORK/bin:$T/nf" HOME="$T" FAKE="$FAKE" DEPLOY_ROOT="$ROOT" TARGET_SHA="$TARGET" IMAGE_REGISTRY="$REG" RUN_ID=301 RUN_ATTEMPT=1 \
    EXPECTED_PREV_SHA="$PREV" PREV_REQUIRES=6 PREV_SHIPS=6 "$T/nf/bash" "$st/scripts/deploy/deploy.sh" >> "$OUT" 2>&1; RC=$?
  expect_rc 1; expect_out "required server utilities are unavailable: flock"; expect_untouched; expect_no_pending
  done_t
fi

if t "drifted live Compose file: refuses"; then
  printf '# hand edit\n  extra: 1\n' >> "$ROOT/deployments/docker-compose.production.yml"
  deploy
  expect_rc 1; expect_out "drifted from the approved version"; expect_no_pending
  ! grep -q '^up ' "$FAKE/events" || fail_t "containers changed"
  done_t
fi

if t "comment-only edit is not drift (render hash)"; then
  printf '# a comment\n' >> "$ROOT/deployments/docker-compose.production.yml"
  deploy
  expect_rc 0
  done_t
fi

if t "no approved record: refuses (needs Compose sync)"; then
  rm "$ROOT/.deploy_state/approved"
  deploy
  expect_rc 1; expect_out "Compose sync workflow"; expect_live "$T/prev.yml"; expect_no_pending
  ! grep -q '^up \|^migrate ' "$FAKE/events" || fail_t "something was changed"
  done_t
fi

if t "deployed release changed since the gate: refuses"; then
  echo "$OTHER" > "$ROOT/.deployed_sha"
  deploy
  expect_rc 1; expect_out "changed after the gate read it"; expect_no_pending
  done_t
fi

if t "invalid state file is refused"; then
  printf 'commit=%s\ncompose_hash=../../etc/passwd\n' "$PREV" > "$ROOT/.deploy_state/approved"
  deploy; expect_rc 1; expect_out "invalid"; expect_untouched
  printf 'commit=%s\nunknown_key=1\n' "$PREV" > "$ROOT/.deploy_state/approved"
  deploy; expect_rc 1; expect_untouched
  done_t
fi

if t "state directory as a symlink or wrong mode is refused"; then
  chmod 755 "$ROOT/.deploy_state"
  deploy; expect_rc 1; expect_out "mode 755"; expect_untouched
  chmod 700 "$ROOT/.deploy_state"
  mv "$ROOT/.deploy_state" "$T/elsewhere"; ln -s "$T/elsewhere" "$ROOT/.deploy_state"
  deploy; expect_rc 1; expect_out "symbolic link"
  done_t
fi

if t "Catalogue unhealthy: full rollback, OMP untouched"; then
  echo "product-catalogue-commercial:$TARGET" > "$FAKE/k/unhealthy"
  deploy
  expect_rolled_back
  expect_img product-catalogue-commercial "$PREV"; expect_img integration-ecosystem "$PREV"; expect_img order-management-provisioning "$PREV"
  ! grep -q '^migrate ordering' "$FAKE/events" || fail_t "ordering migrated"
  done_t
fi

if t "Catalogue route missing: rollback"; then
  touch "$FAKE/k/cat_route_missing"
  deploy; expect_rolled_back; expect_out "route not registered"
  done_t
fi

if t "IE credential store down: rollback"; then
  echo down > "$FAKE/k/ie_store"
  deploy; expect_rolled_back; expect_out "credential store is not up"
  done_t
fi

if t "G1 preflight fails: rollback, OMP never stopped"; then
  touch "$FAKE/k/g1_fail"
  deploy; expect_rolled_back
  ! grep -q '^rm order-management-provisioning' "$FAKE/events" || fail_t "OMP was removed"
  expect_img order-management-provisioning "$PREV"; expect_img identity-tenancy "$PREV"
  done_t
fi

if t "ordering sessions do not drain: rollback restarts previous OMP"; then
  echo 2 > "$FAKE/k/sessions"
  deploy; expect_rolled_back
  expect_img order-management-provisioning "$PREV"; [ "$(schema)" = 6 ] || fail_t "schema changed"
  done_t
fi

if t "rollback protection: previous OMP not restarted when schema outside its range"; then
  echo 7 > "$FAKE/schema/ordering_schema_migrations"   # already at 7, previous release serves 6..6
  echo 2 > "$FAKE/k/sessions"
  deploy
  expect_rc 1; expect_out "NOT restarting the previous OMP"; expect_no_container order-management-provisioning; expect_pending
  rm "$FAKE/k/sessions"
  deploy   # the next run refuses rather than guessing
  expect_rc 1; expect_out "outside the previous release's range"
  done_t
fi

if t "break-glass cannot bypass rollback protection"; then
  echo 7 > "$FAKE/schema/ordering_schema_migrations"
  echo 2 > "$FAKE/k/sessions"
  deploy BREAK_GLASS=true
  expect_rc 1; expect_out "NOT restarting the previous OMP"; expect_no_container order-management-provisioning
  done_t
fi

if t "break-glass cannot bypass the ordering schema gate (dirty)"; then
  echo "6 (dirty)" > "$FAKE/schema/ordering_schema_migrations"
  deploy BREAK_GLASS=true
  expect_rolled_back; expect_out "Break-glass does not apply to ordering"
  expect_img order-management-provisioning "$PREV"
  done_t
fi

if t "break-glass cannot bypass the ordering schema gate (ahead of release)"; then
  echo 8 > "$FAKE/schema/ordering_schema_migrations"
  deploy BREAK_GLASS=true
  expect_rolled_back; expect_out "Break-glass does not apply to ordering"
  done_t
fi

if t "rolling-service gate failure: refused, break-glass proceeds"; then
  echo 2 > "$FAKE/schema/identity_schema_migrations"
  deploy; expect_rolled_back; expect_out "outside deployments/release-compatibility.yaml"
  setup "rolling_bg"
  echo 2 > "$FAKE/schema/identity_schema_migrations"
  deploy BREAK_GLASS=true
  expect_rc 0; expect_out "BREAK_GLASS_SKIP_SCHEMA_GATE=true; proceeding"
  done_t
fi

if t "rolling-service migration fails: rollback"; then
  touch "$FAKE/k/migrate_fail_identity"
  deploy; expect_rolled_back; expect_out "migrations for identity failed"
  done_t
fi

if t "ordering migration fails: no rollback, then resume completes"; then
  touch "$FAKE/k/migrate_fail_ordering"
  deploy
  expect_rc 1; expect_pending; expect_state pending migration_attempted true; expect_state pending schema_before 6
  expect_no_container order-management-provisioning; expect_img product-catalogue-commercial "$TARGET"; expect_live "$T/target.yml"
  expect_out "Nothing is rolled back"
  rm "$FAKE/k/migrate_fail_ordering"
  deploy
  expect_out "Resuming deployment"; expect_completed
  done_t
fi

if t "ordering migration leaves it dirty: resume refuses"; then
  echo "7 (dirty)" > "$FAKE/k/ordering_migrate_result"
  deploy; expect_rc 1; expect_pending
  rm "$FAKE/k/ordering_migrate_result"
  deploy; expect_rc 1; expect_out "dirty or unreadable"; expect_pending
  done_t
fi

if t "new OMP unhealthy: stopped and removed, pending kept, resume completes"; then
  echo "order-management-provisioning:$TARGET" > "$FAKE/k/unhealthy"
  deploy
  expect_rc 1; expect_no_container order-management-provisioning; expect_state pending migration_attempted true
  rm "$FAKE/k/unhealthy"
  deploy; expect_completed
  done_t
fi

if t "new OMP restarted while starting: treated as failure"; then
  echo 1 > "$FAKE/k/restarts"
  deploy; expect_rc 1; expect_out "restarted while starting"; expect_no_container order-management-provisioning
  done_t
fi

if t "OMP secrets mounted read-write: failure"; then
  echo true > "$FAKE/k/omp_rw"
  deploy; expect_rc 1; expect_out "not mounted read-only"
  done_t
fi

if t "G2 fails: new OMP removed, pending kept"; then
  touch "$FAKE/k/g2_fail"
  deploy; expect_rc 1; expect_no_container order-management-provisioning; expect_pending
  rm "$FAKE/k/g2_fail"; deploy; expect_completed
  done_t
fi

if t "secret file with group/other access: rollback before migrations"; then
  chmod 644 "$SECRETS/provider-credentials.json"
  deploy; expect_rolled_back; expect_out "provider-credentials.json has mode 644"
  ! grep -q '^migrate ' "$FAKE/events" || fail_t "migrations ran"
  done_t
fi

for point in P3.1 P3.2 P3.3; do
  if t "crash at $point, next run recovers and completes"; then
    deploy DEPLOY_TEST_CRASH_AT="$point"
    expect_rc 137; expect_pending
    deploy
    expect_out "Found pending deployment"; expect_history recovered; expect_completed
    ! compgen -G "$ROOT/.deploy_state/backups/.tmp-*" >/dev/null || fail_t "temp files left"
    done_t
  fi
done

if t "crash after switch with corrupted backup: refuses"; then
  deploy DEPLOY_TEST_CRASH_AT=P3.3; expect_rc 137
  b=$(ls "$ROOT/.deploy_state/backups"/compose-*.yml); echo "tamper" >> "$b"
  deploy; expect_rc 1; expect_out "corrupted"; expect_pending; expect_live "$T/target.yml"
  done_t
fi

if t "crash after switch with missing backup: refuses"; then
  deploy DEPLOY_TEST_CRASH_AT=P3.3; expect_rc 137
  rm "$ROOT/.deploy_state/backups"/compose-*.yml
  deploy; expect_rc 1; expect_out "backup is missing or invalid"; expect_pending
  done_t
fi

if t "crash after switch with loose or symlinked backup: refuses"; then
  deploy DEPLOY_TEST_CRASH_AT=P3.3; expect_rc 137
  b=$(ls "$ROOT/.deploy_state/backups"/compose-*.yml); chmod 644 "$b"
  deploy; expect_rc 1; expect_out "does not have mode 600"
  chmod 600 "$b"; mv "$b" "$T/real.yml"; ln -s "$T/real.yml" "$b"
  deploy; expect_rc 1; expect_out "missing or not a regular file"
  done_t
fi

if t "pending record with a traversal backup name: refuses"; then
  deploy DEPLOY_TEST_CRASH_AT=P3.3; expect_rc 137
  sed -i 's#^backup_name=.*#backup_name=../../deployments/.env.production#' "$ROOT/.deploy_state/pending"
  deploy; expect_rc 1; expect_out "pending record is unreadable"
  done_t
fi

if t "live file changed by hand during a crashed switch: refuses"; then
  deploy DEPLOY_TEST_CRASH_AT=P3.3; expect_rc 137
  compose_v other > "$ROOT/deployments/docker-compose.production.yml"
  deploy; expect_rc 1; expect_out "matches neither"
  done_t
fi

if t "crash right after the migration attempt is recorded (D5a): resume completes"; then
  deploy DEPLOY_TEST_CRASH_AT=D5a
  expect_rc 137; expect_state pending migration_attempted true
  deploy; expect_out "Resuming deployment"; expect_completed
  done_t
fi

for point in D5b D7; do
  if t "crash at $point: resume completes without re-migrating needlessly"; then
    deploy DEPLOY_TEST_CRASH_AT="$point"; expect_rc 137
    : > "$FAKE/events"
    deploy
    expect_out "Resuming deployment"; expect_completed
    ! grep -q '^migrate ordering' "$FAKE/events" || fail_t "ordering migrated twice"
    done_t
  fi
done

for point in C1 C2; do
  if t "crash at $point: completion recovered idempotently"; then
    deploy DEPLOY_TEST_CRASH_AT="$point"; expect_rc 137
    deploy
    expect_rc 1; expect_out "Recovered the completion"; expect_no_pending
    expect_state approved commit "$TARGET"; [ "$(cat "$ROOT/.deployed_sha")" = "$TARGET" ] || fail_t ".deployed_sha"
    expect_history completed
    deploy EXPECTED_PREV_SHA="$TARGET"; expect_rc 0
    done_t
  fi
done

if t "crash at C3: next run (gate saw the new release) completes and continues"; then
  deploy DEPLOY_TEST_CRASH_AT=C3; expect_rc 137
  deploy EXPECTED_PREV_SHA="$TARGET"
  expect_rc 0; expect_history completed; expect_no_pending
  done_t
fi

if t "completion recovery refuses when OMP is not healthy"; then
  deploy DEPLOY_TEST_CRASH_AT=C1; expect_rc 137
  sed -i 's/^health=.*/health=unhealthy/' "$FAKE/containers/zoikonex-prod-order-management-provisioning"
  deploy; expect_rc 1; expect_out "OMP is not healthy"; expect_pending
  done_t
fi

if t "resume with an unrelated target is refused"; then
  touch "$FAKE/k/migrate_fail_ordering"; deploy; expect_rc 1
  rm "$FAKE/k/migrate_fail_ordering"
  deploy TARGET_SHA="$NEXT"
  expect_rc 1; expect_out "not a verified descendant"; expect_state pending target_sha "$TARGET"
  done_t
fi

if t "resume with a verified descendant supersedes the pending record"; then
  touch "$FAKE/k/migrate_fail_ordering"; deploy; expect_rc 1
  rm "$FAKE/k/migrate_fail_ordering"
  deploy TARGET_SHA="$NEXT" PENDING_TARGET_SEEN="$TARGET" RESUME_ANCESTRY_OK=true
  expect_rc 0; expect_history superseded; expect_state approved commit "$NEXT"
  expect_img order-management-provisioning "$NEXT"
  done_t
fi

if t "resume with a descendant that changes the Compose file is refused"; then
  touch "$FAKE/k/migrate_fail_ordering"; deploy; expect_rc 1
  rm "$FAKE/k/migrate_fail_ordering"; compose_v next > "$T/next.yml"
  TARGET_COMPOSE_FILE="$T/next.yml" deploy TARGET_SHA="$NEXT" PENDING_TARGET_SEEN="$TARGET" RESUME_ANCESTRY_OK=true
  expect_rc 1; expect_out "changes the Compose file"
  done_t
fi

if t "resume refuses a foreign OMP container"; then
  touch "$FAKE/k/migrate_fail_ordering"; deploy; expect_rc 1
  rm "$FAKE/k/migrate_fail_ordering"
  printf 'image=%s/order-management-provisioning:%s\nhealth=healthy\nrestarts=0\nrw=false\n' "$REG" "$OTHER" > "$FAKE/containers/zoikonex-prod-order-management-provisioning"
  deploy; expect_rc 1; expect_out "from another release"
  done_t
fi

if t "resume refuses a schema outside the recorded range"; then
  touch "$FAKE/k/migrate_fail_ordering"; deploy; expect_rc 1
  rm "$FAKE/k/migrate_fail_ordering"; echo 5 > "$FAKE/schema/ordering_schema_migrations"
  deploy; expect_rc 1; expect_out "outside 6..7"
  done_t
fi

if t "schema unreadable before migrating: refuses at the gate"; then
  echo ERR > "$FAKE/schema/ordering_schema_migrations"
  deploy; expect_rolled_back
  done_t
fi

if t "Compose sync: inspect is read-only and reports drift"; then
  printf '  drift: 1\n' >> "$ROOT/deployments/docker-compose.production.yml"
  before=$(live_hash)
  sync_run inspect
  expect_rc 0; expect_out "result=DRIFTED"; expect_out "live_compose_hash=$before"
  [ "$(live_hash)" = "$before" ] || fail_t "inspect changed the live file"
  expect_state approved commit "$PREV"
  done_t
fi

if t "Compose sync: apply needs the reviewed hash, then restores the committed file"; then
  printf '  drift: 1\n' >> "$ROOT/deployments/docker-compose.production.yml"
  drifted=$(live_hash)
  sync_run apply EXPECTED_ORIGINAL_HASH="$(hash_of "$T/prev.yml")"
  expect_rc 1; expect_out "changed since inspect"; [ "$(live_hash)" = "$drifted" ] || fail_t "live changed"
  sync_run apply EXPECTED_ORIGINAL_HASH="$drifted"
  expect_rc 0; expect_live "$T/prev.yml"; expect_state approved compose_hash "$(hash_of "$T/prev.yml")"
  ls "$ROOT/.deploy_state/backups"/compose-*.yml >/dev/null 2>&1 || fail_t "no backup of the drifted file"
  deploy; expect_completed
  done_t
fi

if t "Compose sync: first sync establishes the approved record"; then
  rm "$ROOT/.deploy_state/approved"
  sync_run inspect; expect_rc 0; expect_out "approved_commit=none"
  sync_run apply EXPECTED_ORIGINAL_HASH="$(live_hash)"
  expect_rc 0; expect_state approved commit "$PREV"
  deploy; expect_completed
  done_t
fi

if t "Compose sync refuses while a deployment is pending"; then
  touch "$FAKE/k/migrate_fail_ordering"; deploy; expect_rc 1
  sync_run apply EXPECTED_ORIGINAL_HASH="$(live_hash)"
  expect_rc 1; expect_out "a deployment is pending"; expect_live "$T/target.yml"
  done_t
fi

if t "Compose sync crash after replace: deploy refuses, re-apply recovers"; then
  printf '  drift: 1\n' >> "$ROOT/deployments/docker-compose.production.yml"
  # Committed file differs from what approved names, so a crash before the
  # approval write leaves the live file unapproved.
  compose_v committed > "$T/committed.yml"
  DEPLOYED_FILE="$T/committed.yml" sync_run apply EXPECTED_ORIGINAL_HASH="$(live_hash)" DEPLOY_TEST_CRASH_AT=SYNC_REPLACED
  expect_rc 137
  deploy; expect_rc 1; expect_out "drifted"
  DEPLOYED_FILE="$T/committed.yml" sync_run apply EXPECTED_ORIGINAL_HASH="$(live_hash)"
  expect_rc 0; expect_state approved compose_hash "$(hash_of "$T/committed.yml")"
  done_t
fi

if t "Compose sync restore-approved puts back the approved file"; then
  sync_run inspect; expect_rc 0
  printf '  hand: edit\n' >> "$ROOT/deployments/docker-compose.production.yml"
  sync_run restore-approved
  expect_rc 0; expect_live "$T/prev.yml"; expect_state approved commit "$PREV"
  done_t
fi

if t "no secrets or client IDs in any output"; then
  # Every test above already scanned its own output; this one checks the
  # aggregate, including the masked migrate error path.
  touch "$FAKE/k/migrate_fail_identity"; deploy
  cat "$OUT" >> "$ALL_LOGS"
  for leak in "$CANARY_PW" "$CANARY_CLIENT" "postgresql://"; do
    grep -qF -- "$leak" "$ALL_LOGS" && fail_t "aggregate output leaks '$leak'"
  done
  done_t
fi

echo
echo "deploy script tests: $PASS passed, $FAIL failed"
if [ "$FAIL" -ne 0 ]; then printf 'failed:%s\n' "$FAILED_NAMES"; exit 1; fi
