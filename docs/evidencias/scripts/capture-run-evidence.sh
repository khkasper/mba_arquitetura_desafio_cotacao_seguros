#!/usr/bin/env bash
# Capture effective configuration and measure circuit-breaker durations from logs.
# Usage:
#   bash scripts/capture-run-evidence.sh config RUN README [after|before]
#   bash scripts/capture-run-evidence.sh durations API_LOG OUTPUT_JSON
set -euo pipefail

MODE="${1:?enter config or durations}"
read -r -a COMPOSE_CMD <<< "${COMPOSE:-docker compose}"

case "$MODE" in
  config)
    RUN="${2:?enter the run name}"
    README="${3:?enter the evidence README path}"
    PHASE="${4:-after}"
    case "$PHASE" in after|before) ;; *) echo "phase must be after or before" >&2; exit 2 ;; esac
    # Capture logs while the stack is still running, before make down.
    LOGS="$("${COMPOSE_CMD[@]}" logs --no-color --no-log-prefix quotation-api 2>&1)" || {
      printf '%s\n' "$LOGS" >&2
      echo "FAIL: could not read quotation-api logs for $RUN" >&2
      exit 1
    }
    printf '%s\n' "$LOGS" | python3 -c '
import os, re, sys
from pathlib import Path

run, readme, phase = sys.argv[1:]
lines = []
for raw in sys.stdin.read().splitlines():
    raw = re.sub(r"\x1b\[[0-9;]*[A-Za-z]", "", raw)
    pos = raw.find("quotation-api: partner_timeout=")
    if pos >= 0:
        lines.append(raw[pos:].strip())

fields = ["partner_timeout", "breaker_failure_threshold", "breaker_open_duration",
          "breaker_half_open_probes", "cache_ttl_ceiling", "redis_timeout", "redis_addr"]
expected = {
    "partner_timeout": "2.5s",
    "breaker_failure_threshold": "3",
    "breaker_open_duration": "10s",
    "breaker_half_open_probes": "3",
    "cache_ttl_ceiling": "300s",
    "redis_timeout": "50ms",
    "redis_addr": "redis:6379",
}
errors = []
for line in lines:
    values = dict(token.split("=", 1) for token in line.split() if "=" in token)
    for field in fields:
        if not values.get(field):
            errors.append(f"incomplete startup log: missing {field}")
        elif phase == "after" and values[field] != expected[field]:
            errors.append(f"{field}={values[field]}; expected {expected[field]}")

if not lines and phase == "after":
    errors.append("startup log line quotation-api: partner_timeout=... redis_addr=... not found")

start = f"<!-- effective-config:{run}:start -->"
end = f"<!-- effective-config:{run}:end -->"
block = [start, "", f"### Effective configuration — {run}", "",
         "Source: docker compose logs --no-color --no-log-prefix quotation-api.", ""]
if lines:
    block += ["~~~text", *lines, "~~~", ""]
else:
    if phase == "before":
        block += ["The unchanged baseline does not print the effective-configuration startup log line.", ""]
    else:
        block += ["Effective configuration was not captured: startup log line not found.", ""]
if errors:
    block += ["Verification: FAIL — " + "; ".join(errors) + ".", ""]
block += [end, ""]

path = Path(readme)
path.parent.mkdir(parents=True, exist_ok=True)
existing = path.read_text() if path.exists() else "# Evidence\n"
text = "\n".join(block)
pattern = re.compile(re.escape(start) + r".*?" + re.escape(end) + r"\n?", re.S)
if pattern.search(existing):
    existing = pattern.sub(lambda _: text, existing, count=1)
else:
    if existing and not existing.endswith("\n"):
        existing += "\n"
    existing += "\n" + text
tmp = path.with_name(path.name + ".tmp")
tmp.write_text(existing)
os.replace(tmp, path)

print(f"Effective configuration ({run}):")
if lines:
    print("\n".join(lines))
elif phase == "before":
    print("The unchanged baseline does not print the effective-configuration startup log line.")
if errors:
    for error in errors:
        print("FAIL: " + error, file=sys.stderr)
    sys.exit(1)
' "$RUN" "$README" "$PHASE"
    ;;
  durations)
    API_LOG="${2:?enter the quotation-api log path}"
    OUTPUT="${3:?enter the output JSON path}"
    python3 - "$API_LOG" "$OUTPUT" <<'PY'
import json, re, sys
from datetime import datetime

source, output = sys.argv[1:]
pending = {}
completed = []
legacy = re.compile(r'(\w+)=("(?:[^"\\]|\\.)*"|\S+)')
docker_ts = re.compile(r"^(\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?Z)\s")
plain_ts = re.compile(r"^(\d{4}/\d{2}/\d{2} \d{2}:\d{2}:\d{2})\s")
resolutions = set()

def parse_time(value):
    value = value.replace("Z", "+00:00")
    value = re.sub(r"\.(\d+)", lambda m: "." + (m.group(1) + "000000")[:6], value, count=1)
    return datetime.fromisoformat(value)

with open(source, encoding="utf-8", errors="replace") as f:
    for raw in f:
        line = re.sub(r"\x1b\[[0-9;]*[A-Za-z]", "", raw).strip()
        if "quotation-api: partner_timeout=" in line:
            for partner, opened in pending.items():
                completed.append({"partner": partner, "from": opened["from"],
                                  "opened_at": opened["raw"], "half_open_at": None,
                                  "open_duration_seconds": None,
                                  "status": "no following open-to-half-open transition before restart"})
            pending = {}
            continue
        if "breaker_transition" not in line:
            continue
        record = None
        if "{" in line:
            try:
                obj = json.loads(line[line.index("{"):])
                if isinstance(obj, dict):
                    record = obj
            except ValueError:
                pass
        if record is None:
            record = {k: v.strip('"') for k, v in legacy.findall(line)}
        if "msg" in record and record["msg"] != "breaker_transition":
            continue
        partner = record.get("partner")
        before = record.get("from")
        after = record.get("to")
        stamp = record.get("time") or record.get("at")
        if not partner or not before or not after:
            continue
        resolution = "record"
        if stamp:
            moment = parse_time(str(stamp))
        else:
            # slog text output carries no time= or at= field. Use the
            # "docker compose logs --timestamps" prefix (nanoseconds) when present,
            # otherwise the leading log prefix "YYYY/MM/DD HH:MM:SS" (1 s resolution).
            m = docker_ts.match(line)
            if m:
                stamp = m.group(1)
                moment = parse_time(stamp)
                resolution = "docker compose --timestamps prefix"
            else:
                m = plain_ts.match(line)
                if not m:
                    raise SystemExit(f"FAIL: breaker_transition record has no timestamp: {line}")
                stamp = m.group(1).replace("/", "-").replace(" ", "T") + "Z"
                moment = parse_time(stamp)
                resolution = "log prefix, 1 s resolution"
        resolutions.add(resolution)
        if after == "open" and before in ("closed", "half_open"):
            pending[partner] = {"from": before, "raw": str(stamp), "time": moment}
        elif before == "open" and after == "half_open" and partner in pending:
            opened = pending.pop(partner)
            completed.append({
                "partner": partner,
                "from": opened["from"],
                "opened_at": opened["raw"],
                "half_open_at": str(stamp),
                "open_duration_seconds": round((moment - opened["time"]).total_seconds(), 6),
                "status": "complete",
            })

for partner, opened in pending.items():
    completed.append({"partner": partner, "from": opened["from"],
                      "opened_at": opened["raw"], "half_open_at": None,
                      "open_duration_seconds": None,
                      "status": "still recorded as open at the end of the log"})

result = {
    "source": "breaker_transition log timestamps",
    "definition": "open duration = timestamp of open->half_open minus timestamp of the preceding closed->open or half_open->open transition",
    "note": "circuit_breaker_transitions_total proves each transition at the 10 s export resolution; the gauge is not the duration source.",
    "timestamp_sources": sorted(resolutions),
    "intervals": completed,
}
with open(output, "w") as f:
    json.dump(result, f, indent=2)
    f.write("\n")

print("Open durations from breaker_transition logs:")
if not completed:
    print("No transition into open recorded.")
for item in completed:
    if item["status"] == "complete":
        print(f'{item["partner"]}: {item["from"]}->open at {item["opened_at"]}; open->half_open at {item["half_open_at"]}; open duration = {item["open_duration_seconds"]:.3f} s')
    else:
        print(f'{item["partner"]}: {item["from"]}->open at {item["opened_at"]}; {item["status"]}')
PY
    ;;
  *)
    echo "mode must be config or durations" >&2
    exit 2
    ;;
esac
