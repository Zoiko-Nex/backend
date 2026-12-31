#!/usr/bin/env bash
#
# ED-2026-08 §12.3 — validate the release schema-compatibility declaration.
#
# Runs in Architecture Enforcement (no VM or database access needed). It checks
# that deployments/release-compatibility.yaml still describes reality, so the
# deploy-time gate is comparing against a manifest that has not gone stale:
#
#   1. Every service with a migrate service in the production compose file has a
#      manifest entry, and vice versa.
#   2. `ships_schema` equals the highest migration file in the repo. This is what
#      fails the build when someone adds a migration without declaring it.
#   3. `requires_schema` <= `ships_schema`. Requiring a version the release does
#      not ship would block every deploy.
#   4. `table` and `dsn_var` match the compose file, so the deploy-time lookup
#      queries the right place.
#   5. Every .up.sql has a matching .down.sql, and numbering has no gaps or
#      duplicates — a gap means a migration was deleted after being applied
#      somewhere, which makes the version number meaningless.
#   6. deploy_strategy is rolling (default) or recreate; recreate is only
#      implemented for ordering and needs deploy_depends_on naming existing
#      rolling services.
#
set -euo pipefail

cd "$(dirname "$0")/../.."

MANIFEST="deployments/release-compatibility.yaml"
COMPOSE="deployments/docker-compose.production.yml"

if [ ! -f "$MANIFEST" ]; then
  echo "FAIL: $MANIFEST is missing. ED-2026-08 §12.3 requires a machine-readable"
  echo "      compatibility declaration for every release with schema dependencies."
  exit 1
fi

# CI images ship python3; Windows developer machines often expose a `python3`
# App Execution Alias that is on PATH but only prints a Store advert when run.
# So each candidate is probed by actually executing it, not merely located —
# `command -v` finds the stub and would pick a interpreter that cannot run.
PY_BIN=""
for candidate in python3 python py; do
  if "$candidate" -c "import sys; sys.exit(0)" >/dev/null 2>&1; then
    PY_BIN="$candidate"
    break
  fi
done
if [ -z "$PY_BIN" ]; then
  echo "FAIL: no working Python interpreter found (tried python3, python, py)."
  echo "      Needed to validate $MANIFEST."
  exit 1
fi

"$PY_BIN" - "$MANIFEST" "$COMPOSE" <<'PY'
import os, re, sys, glob

manifest_path, compose_path = sys.argv[1], sys.argv[2]
errors, warnings = [], []

# ── Minimal YAML reader ─────────────────────────────────────────────────────
# The manifest is a fixed two-level shape, so a tiny parser avoids adding a
# PyYAML dependency to the CI image for one file. Anything unexpected is an
# error rather than being silently skipped.
def parse_manifest(path):
    services, current = {}, None
    with open(path, encoding="utf-8") as fh:
        in_services = False
        for lineno, raw in enumerate(fh, 1):
            line = raw.rstrip("\n")
            if not line.strip() or line.lstrip().startswith("#"):
                continue
            if re.match(r"^services:\s*$", line):
                in_services = True
                continue
            if not in_services:
                continue
            m = re.match(r"^  ([a-z0-9-]+):\s*$", line)
            if m:
                current = m.group(1)
                services[current] = {}
                continue
            m = re.match(r"^    ([a-z_]+):\s*(\S+)\s*$", line)
            if m and current:
                key, val = m.group(1), m.group(2)
                services[current][key] = int(val) if val.isdigit() else val
                continue
            if line.startswith("    ") and current:
                errors.append(f"{path}:{lineno}: unparsable line under '{current}': {line.strip()}")
    return services

services = parse_manifest(manifest_path)
if not services:
    errors.append(f"{manifest_path}: no services parsed — the manifest is empty or malformed")

# ── Compose file: which services have a migrate job, and how ────────────────
compose = open(compose_path, encoding="utf-8").read()
compose_migrate = {}
for block in re.finditer(
    r"^  ([a-z0-9-]+)-migrate:\s*$(.*?)(?=^  [a-z0-9-]+:|\Z)",
    compose, re.MULTILINE | re.DOTALL,
):
    name, body = block.group(1), block.group(2)
    d = re.search(r"\.\./services/([a-z-]+)/migrations", body)
    t = re.search(r"x-migrations-table=([a-z_]+)", body)
    v = re.search(r"([A-Z_]+_MIGRATE_DSN)", body)
    compose_migrate[name] = {
        "dir": d.group(1) if d else None,
        "table": t.group(1) if t else None,
        "dsn_var": v.group(1) if v else None,
    }

# ── 1. Coverage in both directions ─────────────────────────────────────────
for name in sorted(set(compose_migrate) - set(services)):
    errors.append(
        f"service '{name}' has a migrate job in the compose file but no manifest entry — "
        f"its schema state would never be verified before activation"
    )
for name in sorted(set(services) - set(compose_migrate)):
    errors.append(f"manifest declares '{name}' but the compose file has no {name}-migrate job")

# ── 2-5. Per-service checks ────────────────────────────────────────────────
for name, decl in sorted(services.items()):
    for field in ("dir", "table", "dsn_var", "requires_schema", "ships_schema"):
        if field not in decl:
            errors.append(f"{name}: missing required field '{field}'")
    if any(f not in decl for f in ("dir", "requires_schema", "ships_schema")):
        continue

    mig_dir = os.path.join("services", decl["dir"], "migrations")
    if not os.path.isdir(mig_dir):
        errors.append(f"{name}: migrations directory {mig_dir} does not exist")
        continue

    ups = sorted(glob.glob(os.path.join(mig_dir, "*.up.sql")))
    if not ups:
        errors.append(f"{name}: no .up.sql files in {mig_dir}")
        continue

    versions = []
    for path in ups:
        base = os.path.basename(path)
        m = re.match(r"^(\d+)_", base)
        if not m:
            errors.append(f"{name}: migration {base} is not prefixed with a number (CLAUDE.md §14)")
            continue
        versions.append(int(m.group(1)))
        down = path.replace(".up.sql", ".down.sql")
        if not os.path.exists(down):
            errors.append(f"{name}: {base} has no matching .down.sql (CLAUDE.md §14)")

    if not versions:
        continue

    # 5. Contiguous, unique numbering. A gap means a migration was removed after
    # being applied somewhere, which makes a version number ambiguous.
    dupes = {v for v in versions if versions.count(v) > 1}
    if dupes:
        errors.append(f"{name}: duplicate migration numbers {sorted(dupes)}")
    expected = list(range(1, max(versions) + 1))
    missing = sorted(set(expected) - set(versions))
    if missing:
        errors.append(f"{name}: gaps in migration numbering — {missing} absent")

    # 2. ships_schema must equal the highest migration present.
    highest = max(versions)
    if decl["ships_schema"] != highest:
        errors.append(
            f"{name}: ships_schema is {decl['ships_schema']} but the highest migration "
            f"in the repo is {highest}. Update {manifest_path} in the same commit as the migration."
        )

    # 3. Requiring more than the release ships would block every deploy.
    if decl["requires_schema"] > decl["ships_schema"]:
        errors.append(
            f"{name}: requires_schema ({decl['requires_schema']}) exceeds ships_schema "
            f"({decl['ships_schema']}) — the gate could never pass"
        )
    if decl["requires_schema"] < decl["ships_schema"]:
        # Legitimate under expand-migrate-contract, but worth surfacing so it is a
        # decision rather than an oversight.
        warnings.append(
            f"{name}: requires_schema ({decl['requires_schema']}) is below ships_schema "
            f"({decl['ships_schema']}). Correct for an EXPAND release whose code still runs "
            f"on the older schema; raise it when the code starts depending on the new shape."
        )

    # 6. Rollout strategy (scripts/deploy/deploy.sh). recreate is implemented
    # only for ordering, and must name the services it depends on.
    strategy = decl.get("deploy_strategy", "rolling")
    if strategy not in ("rolling", "recreate"):
        errors.append(f"{name}: deploy_strategy '{strategy}' is not rolling or recreate")
    deps = decl.get("deploy_depends_on")
    if strategy == "recreate":
        if name != "ordering":
            errors.append(f"{name}: deploy_strategy recreate is only implemented for ordering")
        if not deps:
            errors.append(f"{name}: deploy_strategy recreate requires deploy_depends_on")
    elif deps:
        errors.append(f"{name}: deploy_depends_on is only meaningful with deploy_strategy recreate")
    for dep in (str(deps).split(",") if deps else []):
        if dep not in services:
            errors.append(f"{name}: deploy_depends_on names unknown service '{dep}'")
        elif dep == name:
            errors.append(f"{name}: deploy_depends_on names itself")
        elif services[dep].get("deploy_strategy", "rolling") != "rolling":
            errors.append(f"{name}: deploy_depends_on '{dep}' must be a rolling service")

    # 4. The deploy-time lookup must target the same table and DSN.
    actual = compose_migrate.get(name, {})
    for field in ("dir", "table", "dsn_var"):
        if actual.get(field) and decl.get(field) != actual[field]:
            errors.append(
                f"{name}: manifest {field}='{decl.get(field)}' but the compose file uses "
                f"'{actual[field]}' — the deploy gate would query the wrong place"
            )

for w in warnings:
    print(f"note: {w}")

if errors:
    print()
    print("Release compatibility declaration is invalid (ED-2026-08 §12.3):")
    for e in errors:
        print(f"  - {e}")
    sys.exit(1)

print(f"OK: {len(services)} services declared, all consistent with the repo and compose file.")
PY
