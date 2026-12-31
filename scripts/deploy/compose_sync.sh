#!/usr/bin/env bash
#
# Compose synchronisation, run on the VM by .github/workflows/compose-sync.yml.
# It is the only route, other than a deployment, that changes the live
# docker-compose.production.yml, and it takes the same exclusive lock.
#
#   SYNC_MODE=inspect            read-only report: live hash, the deployed
#                                commit's committed file and its hash, the
#                                approved record. Stages the committed file in
#                                .deploy_state/releases/ (no live change).
#   SYNC_MODE=apply              replaces the live file with the deployed
#                                commit's committed file and records it as
#                                approved. Requires EXPECTED_ORIGINAL_HASH, the
#                                live hash a DevOps reviewer saw in inspect.
#   SYNC_MODE=restore-approved   puts back the file the approved record names
#                                (after a hand edit or an interrupted sync).
#
# Refuses while a deployment is pending. Inputs: SYNC_MODE, RUN_ID,
# RUN_ATTEMPT, DEPLOYED_SHA_SEEN, EXPECTED_ORIGINAL_HASH (apply).
set -Eeuo pipefail
umask 077

SELF_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)"
STAGING="$(cd "$SELF_DIR/../.." && pwd -P)"
# shellcheck source=deploy_lib.sh
. "$SELF_DIR/deploy_lib.sh"

SYNC_MODE="${SYNC_MODE:-}"
RUN_ID="${RUN_ID:-}"
RUN_ATTEMPT="${RUN_ATTEMPT:-}"
DEPLOYED_SHA_SEEN="${DEPLOYED_SHA_SEEN:-}"
EXPECTED_ORIGINAL_HASH="${EXPECTED_ORIGINAL_HASH:-}"
STAGED_COMPOSE="$STAGING/compose/deployed.yml"

die() { err "$*"; exit 1; }
trap 'err "unexpected failure (line $LINENO); the live file is either unchanged or fully replaced (atomic rename). Run inspect."; exit 1' ERR

declare -A APPROVED=()

common_checks() {
  case "$SYNC_MODE" in inspect|apply|restore-approved) ;; *) die "SYNC_MODE must be inspect, apply or restore-approved." ;; esac
  [[ "$RUN_ID" =~ ^[0-9]{1,20}$ && "$RUN_ATTEMPT" =~ ^[0-9]{1,4}$ ]] || die "RUN_ID/RUN_ATTEMPT invalid."
  require_utilities || exit 1
  ensure_state_dirs || exit 1
  acquire_lock "compose-sync-$SYNC_MODE-$RUN_ID-$RUN_ATTEMPT" || exit 1
  ensure_state_dirs || exit 1
  if [ -e "$STATE_DIR/pending" ] || [ -L "$STATE_DIR/pending" ]; then
    die "a deployment is pending; finish or recover it with the deploy workflow first. Nothing was changed."
  fi
  if [ -f "$STATE_DIR/approved" ]; then read_state "$STATE_DIR/approved" APPROVED || die "approved record is invalid."; fi
}

deployed_sha() { tr -cd '0-9a-f' 2>/dev/null < "$DEPLOY_ROOT/.deployed_sha" || true; }

live_hash() {
  if [ -e "$LIVE_COMPOSE" ] || [ -L "$LIVE_COMPOSE" ]; then
    render_hash "$LIVE_COMPOSE" || printf unrenderable
  else
    printf absent
  fi
}

# Verifies the staged committed file and copies it into releases/; sets STAGED.
STAGED=""
stage_release() {
  local sha="$1" h dest
  [[ "$DEPLOYED_SHA_SEEN" =~ $SHA_RE ]] || die "DEPLOYED_SHA_SEEN is not a commit SHA."
  [ "$sha" = "$DEPLOYED_SHA_SEEN" ] || die "the deployed release changed (now ${sha:-none}) since the workflow read it; re-run."
  [ -f "$STAGED_COMPOSE" ] && [ ! -L "$STAGED_COMPOSE" ] || die "staged Compose file missing."
  h=$(render_hash "$STAGED_COMPOSE") || die "the committed Compose file does not render."
  dest="$RELEASES_DIR/compose-$sha.yml"
  if [ ! -f "$dest" ] || [ "$(render_hash "$dest")" != "$h" ]; then
    local tmp
    tmp=$(mktemp "$RELEASES_DIR/.tmp-$RUN_ID-$RUN_ATTEMPT-XXXXXX")
    cp "$STAGED_COMPOSE" "$tmp" && chmod 600 "$tmp" && sync "$tmp" && mv -f "$tmp" "$dest" && sync "$RELEASES_DIR"
  fi
  STAGED="$h"
}

record_history() {
  local outcome="$1" from="$2" to="$3" n=0 dest="$HISTORY_DIR/$RUN_ID-$RUN_ATTEMPT-sync"
  while [ -e "$dest" ]; do n=$((n + 1)); dest="$HISTORY_DIR/$RUN_ID-$RUN_ATTEMPT-sync.$n"; done
  write_state "$dest" "kind=compose_sync" "run_id=$RUN_ID" "attempt=$RUN_ATTEMPT" "outcome=$outcome" \
    "compose_from_hash=$from" "compose_to_hash=$to" "commit=${APPROVED[commit]:-none}" \
    "finished_at=$(date -u +%Y%m%dT%H%M%SZ)"
}

# Backs up the live file (if any), swaps in SRC, verifies, records approval.
switch_to() {
  local src="$1" want="$2" commit="$3" live="$4" b=""
  if [ "$live" != absent ]; then
    local tmp sha
    tmp=$(mktemp "$BACKUP_DIR/.tmp-$RUN_ID-$RUN_ATTEMPT-XXXXXX")
    cp "$LIVE_COMPOSE" "$tmp" && chmod 600 "$tmp" && sync "$tmp"
    sha=$(raw_hash "$tmp")
    b="compose-$RUN_ID-$RUN_ATTEMPT-$sha.yml"
    mv -f "$tmp" "$BACKUP_DIR/$b" && sync "$BACKUP_DIR"
    log "Live file backed up as $b."
  fi
  crash_point SYNC_BACKED_UP
  atomic_replace "$src" "$LIVE_COMPOSE" || die "could not replace the live Compose file."
  crash_point SYNC_REPLACED
  [ "$(render_hash "$LIVE_COMPOSE")" = "$want" ] || die "live file does not render to the expected hash after replacement."
  write_state "$STATE_DIR/approved" "commit=$commit" "compose_hash=$want" || die "could not record the approved Compose file."
  APPROVED[commit]="$commit"
  APPROVED[compose_hash]="$want"
  record_history "$SYNC_MODE" "$live" "$want"
  log "Live Compose file is now ${want:0:12}, approved for ${commit:0:12}."
}

main() {
  common_checks
  local sha live staged
  sha=$(deployed_sha)
  live=$(live_hash)
  case "$SYNC_MODE" in
    inspect)
      stage_release "$sha"
      staged="$STAGED"
      log "deployed_commit=$sha"
      log "live_compose_hash=$live"
      log "committed_compose_hash=$staged"
      log "approved_commit=${APPROVED[commit]:-none}"
      log "approved_compose_hash=${APPROVED[compose_hash]:-none}"
      if [ "$live" = "$staged" ]; then log "result=IN_SYNC"; else log "result=DRIFTED"; fi
      ;;
    apply)
      [[ "$EXPECTED_ORIGINAL_HASH" =~ $HASH_RE || "$EXPECTED_ORIGINAL_HASH" = absent ]] ||
        die "expected_original_hash must be the 64-hex live hash reported by inspect (or 'absent')."
      [ "$live" = "$EXPECTED_ORIGINAL_HASH" ] ||
        die "live Compose file is ${live:0:12}, not the ${EXPECTED_ORIGINAL_HASH:0:12} the reviewer approved; it changed since inspect. Nothing was changed."
      stage_release "$sha"
      staged="$STAGED"
      switch_to "$RELEASES_DIR/compose-$sha.yml" "$staged" "$sha" "$live"
      ;;
    restore-approved)
      [[ "${APPROVED[compose_hash]:-}" =~ $HASH_RE && "${APPROVED[commit]:-}" =~ $SHA_RE ]] || die "no approved record to restore."
      if [ "$live" = "${APPROVED[compose_hash]}" ]; then log "Live file already matches the approved hash; nothing to do."; return 0; fi
      local src="" f
      f="$RELEASES_DIR/compose-${APPROVED[commit]}.yml"
      if [ -f "$f" ] && [ ! -L "$f" ] && [ "$(render_hash "$f")" = "${APPROVED[compose_hash]}" ]; then
        src="$f"
      else
        for f in "$BACKUP_DIR"/compose-*.yml; do
          f=$(basename "$f")
          [[ "$f" =~ $BACKUP_NAME_RE ]] || continue
          [ -f "$BACKUP_DIR/$f" ] && [ ! -L "$BACKUP_DIR/$f" ] || continue
          [ "$(raw_hash "$BACKUP_DIR/$f")" = "$(sed -E 's/^compose-[0-9]+-[0-9]+-([a-f0-9]{64})\.yml$/\1/' <<< "$f")" ] || continue
          if [ "$(render_hash "$BACKUP_DIR/$f")" = "${APPROVED[compose_hash]}" ]; then src="$BACKUP_DIR/$f"; break; fi
        done
      fi
      [ -n "$src" ] || die "no intact copy of the approved Compose file was found; run inspect and apply instead."
      switch_to "$src" "${APPROVED[compose_hash]}" "${APPROVED[commit]}" "$live"
      ;;
  esac
}

main "$@"
