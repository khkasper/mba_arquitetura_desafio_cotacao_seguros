#!/usr/bin/env bash
# Collect one evidence round while the stack is still up (before any make down).
# Captures the boot line, quotation-api logs (with --timestamps), Prometheus
# instant and range queries, Jaeger traces, and runs the PII scrub.
#
# Usage (from the repository root):
#   bash docs/evidencias/scripts/collect-round.sh ROUND START_UNIX END_UNIX [after|before]
# ROUND: folder name under docs/evidencias/, for example after-r1 or after-r2.
# START_UNIX / END_UNIX: date +%s recorded just before the run and after the 16 s wait.
# The fourth argument is "before" only for the unchanged baseline.
#
# Environment:
#   COMPOSE     compose command (default: docker compose)
#   PROM_URL    default http://localhost:9090
#   JAEGER_URL  default http://localhost:16686
#   RAW_DIR     where raw exports are kept until scrubbed (default: a mktemp dir, removed on exit)
set -euo pipefail

ROUND="${1:?enter the round name}"
START="${2:?enter the start unix time}"
END="${3:?enter the end unix time}"
PHASE="${4:-after}"
PROM_URL="${PROM_URL:-http://localhost:9090}"
JAEGER_URL="${JAEGER_URL:-http://localhost:16686}"
read -r -a COMPOSE_CMD <<< "${COMPOSE:-docker compose}"

HERE="$(cd "$(dirname "$0")" && pwd)"
OUT="docs/evidencias/$ROUND"
mkdir -p "$OUT"
if [ -n "${RAW_DIR:-}" ]; then
  RAW="$RAW_DIR"
  mkdir -p "$RAW"
else
  RAW="$(mktemp -d)"
  trap 'rm -rf "$RAW"' EXIT
fi

echo "== $ROUND: boot line and effective configuration"
COMPOSE="${COMPOSE:-docker compose}" bash "$HERE/capture-run-evidence.sh" config "$ROUND" "$OUT/README.md" "$PHASE" \
  | tee "$OUT/effective-config.txt"

echo "== $ROUND: quotation-api logs"
"${COMPOSE_CMD[@]}" logs --no-color --no-log-prefix --timestamps quotation-api > "$RAW/quotation-api.log" 2>&1
bash "$HERE/scrub-evidence.sh" "$OUT" "$RAW/quotation-api.log"
# grep exits 1 when there is no breaker_transition record, which is a valid
# round; any other non-zero status is an error and stops the script.
transition_status=0
grep 'breaker_transition' "$OUT/quotation-api.log" > "$RAW/breaker-transitions.raw" || transition_status=$?
if [ "$transition_status" -gt 1 ]; then
  echo "grep failed on $OUT/quotation-api.log (exit $transition_status)" >&2
  exit "$transition_status"
fi
sed -E 's/ trace_id=[0-9a-f]+ span_id=[0-9a-f]+//' "$RAW/breaker-transitions.raw" > "$OUT/breaker-transitions.log"
echo "breaker_transition records: $(wc -l < "$OUT/breaker-transitions.log" | tr -d ' ')"
if [ "$PHASE" = "after" ]; then
  bash "$HERE/capture-run-evidence.sh" durations "$OUT/quotation-api.log" "$OUT/open-durations.json" \
    | tee "$OUT/open-durations.txt"
fi

prom_range() {
  local name="$1" query="$2"
  curl -sfG "$PROM_URL/api/v1/query_range" \
    --data-urlencode "query=$query" \
    --data-urlencode "start=$START" \
    --data-urlencode "end=$END" \
    --data-urlencode "step=5" -o "$RAW/prom-$name.json"
  printf '%s\n' "$query" > "$OUT/prom-$name.promql"
}

echo "== $ROUND: Prometheus"
if [ "$PHASE" = "after" ]; then
  prom_range breaker-state 'circuit_breaker_state{partner="partner-flaky"}'
  prom_range breaker-transitions 'sum by (partner, from, to) (circuit_breaker_transitions_total{partner="partner-flaky"})'
  prom_range breaker-transitions-increase 'sum by (partner, from, to) (increase(circuit_breaker_transitions_total{partner="partner-flaky"}[5m]))'
  prom_range breaker-state-changes 'changes(circuit_breaker_state{partner="partner-flaky"}[5m])'
  prom_range cache-hit-rate 'sum by (partner) (rate(cache_requests_total{result="hit"}[5m])) / sum by (partner) (rate(cache_requests_total[5m]))'
  prom_range cache-hit-ratio-cumulative 'sum by (partner) (cache_requests_total{result="hit"}) / sum by (partner) (cache_requests_total)'
  prom_range cache-requests 'sum by (partner, result) (cache_requests_total)'
  prom_range partner-requests 'sum by (partner, outcome) (partner_requests_total)'
  prom_range responses 'sum by (outcome) (quotation_responses_total)'
  for m in circuit_breaker_state circuit_breaker_transitions_total partner_requests_total cache_requests_total quotation_responses_total cache_errors_total; do
    curl -sfG "$PROM_URL/api/v1/query" --data-urlencode "query=$m" --data-urlencode "time=$END" -o "$RAW/prom-instant-$m.json"
  done
fi
prom_range p95-post-quotes 'histogram_quantile(0.95, sum by (le) (rate(http_server_request_duration_seconds_bucket{http_route="/quotes",http_request_method="POST"}[5m])))'
prom_range p50-post-quotes 'histogram_quantile(0.50, sum by (le) (rate(http_server_request_duration_seconds_bucket{http_route="/quotes",http_request_method="POST"}[5m])))'
prom_range p99-post-quotes 'histogram_quantile(0.99, sum by (le) (rate(http_server_request_duration_seconds_bucket{http_route="/quotes",http_request_method="POST"}[5m])))'

echo "== $ROUND: Jaeger"
JAEGER_QUERY="$JAEGER_URL/api/traces?service=quotation-api&start=${START}000000&end=$(( (END + 1) * 1000000 ))&limit=1000"
printf 'curl -sf %q -o jaeger-traces.json\n' "$JAEGER_QUERY" > "$OUT/jaeger-command.txt"
n=0
for attempt in 1 2 3 4 5 6; do
  curl -sf "$JAEGER_QUERY" -o "$RAW/jaeger-traces.json"
  n="$(jq '[.data[]?.spans[]? | select(.operationName == "POST /quotes")] | length' "$RAW/jaeger-traces.json")"
  echo "Jaeger root spans POST /quotes: $n (attempt $attempt)"
  [ "$n" -ge 210 ] && break
  sleep 3
done
if [ "$n" -ge 1000 ]; then
  echo "WARNING: Jaeger returned 1000 traces; the export may be truncated. Narrow the window." >&2
fi

echo "== $ROUND: PII scrub of Prometheus and Jaeger exports"
bash "$HERE/scrub-evidence.sh" "$OUT" "$RAW"/prom-*.json "$RAW/jaeger-traces.json"

if [ "$PHASE" = "after" ]; then
  echo "== $ROUND: trace candidates"
  jq '[.data[] | select(any(.spans[]?; .operationName == "resilience.quote" and any(.tags[]?; .key == "circuit_breaker.short_circuited" and .value == true)))] | length' \
    "$OUT/jaeger-traces.json" | sed 's/^/traces with a short-circuited resilience.quote span: /'
  jq '[.data[] | select(any(.spans[]?; .operationName == "POST /quotes" and any(.tags[]?; .key == "cache.result" and .value == "all_hit")))] | length' \
    "$OUT/jaeger-traces.json" | sed 's/^/traces with root cache.result=all_hit: /'
fi

echo "== $ROUND: final PII check"
bash "$HERE/check-pii.sh" "$OUT"/*.json "$OUT"/*.log "$OUT"/*.txt
echo "== $ROUND: done. Files in $OUT"
