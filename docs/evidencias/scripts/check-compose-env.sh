#!/usr/bin/env bash
# Check quotation-api environment before an official evidence run.
# Official evidence requires defaults (desafio.txt:181).
# Frozen values: docs/sad.md:239,249-261 at commit f2c5bb43235c3e43186dd4d1d1403eadf5f58368.
# Usage:
#   bash scripts/check-compose-env.sh config  [after|before]
#   bash scripts/check-compose-env.sh running [after|before]
# "before" is only for the unchanged baseline, which has no cache (design decision).
set -euo pipefail

MODE="${1:-config}"
PHASE="${2:-after}"
read -r -a COMPOSE_CMD <<< "${COMPOSE:-docker compose}"

case "$MODE" in config|running) ;; *) echo "mode must be config or running" >&2; exit 2 ;; esac
case "$PHASE" in after|before) ;; *) echo "phase must be after or before" >&2; exit 2 ;; esac

if [ "$MODE" = "config" ]; then
  DATA="$("${COMPOSE_CMD[@]}" config --format json)"
else
  DATA="$("${COMPOSE_CMD[@]}" exec -T quotation-api env)"
fi

printf '%s\n' "$DATA" | python3 -c '
import json, re, sys

mode, phase = sys.argv[1], sys.argv[2]
raw = sys.stdin.read()
defaults = {
    "PARTNER_TIMEOUT": "2.5s",
    "BREAKER_FAILURE_THRESHOLD": "3",
    "BREAKER_OPEN_DURATION": "10s",
    "BREAKER_HALF_OPEN_PROBES": "3",
    "CACHE_TTL_CEILING": "300s",
    "REDIS_TIMEOUT": "50ms",
}
if mode == "config":
    cfg = json.loads(raw)
    service = cfg.get("services", {}).get("quotation-api")
    if service is None:
        sys.exit("FAIL: quotation-api service not found")
    env = service.get("environment") or {}
    if isinstance(env, list):
        parsed = {}
        for item in env:
            k, _, v = item.partition("=")
            parsed[k] = v
        env = parsed
    if service.get("env_file"):
        sys.exit("FAIL: quotation-api uses env_file; check the running container with: bash scripts/check-compose-env.sh running")
else:
    env = {}
    for line in raw.splitlines():
        if "=" in line:
            k, _, v = line.partition("=")
            env[k] = v

def norm(v):
    return "" if v is None else str(v)

errors = []
print("quotation-api environment (" + mode + ", " + phase + ")")
addr = norm(env.get("REDIS_ADDR"))
print("REDIS_ADDR=" + (addr if "REDIS_ADDR" in env else "<absent>"))
if addr != "redis:6379":
    if phase == "before" and addr == "":
        print("NOTE: unchanged baseline has no cache; REDIS_ADDR may be absent")
    else:
        errors.append("REDIS_ADDR must be redis:6379")

for key, expected in defaults.items():
    present = key in env and env[key] is not None
    value = norm(env.get(key))
    print(key + "=" + (value if present else "<absent>"))
    if value not in ("", expected):
        errors.append(key + " must be absent, empty, or " + expected)

for key in sorted(env):
    if key.startswith("BREAKER_") and key not in defaults:
        print(key + "=" + norm(env[key]))
        if norm(env[key]) != "":
            errors.append(key + " is not a frozen SAD parameter and must be absent")

if errors:
    for e in errors:
        print("FAIL: " + e, file=sys.stderr)
    sys.exit(1)
print("PASS: quotation-api uses the expected default configuration")
' "$MODE" "$PHASE"
