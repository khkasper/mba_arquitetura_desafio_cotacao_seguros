# Mac runbook: official evidence run (plan #39, #26, #27, #28)

This runbook collects the official evidence on the student's own Mac, the same
machine that measured the "before" (docs/evidencias/baseline/). Runs on the
team's Linux box are rehearsals only and are not delivery evidence.

All evidence is written in English under docs/evidencias/. Use only the
synthetic loadgen data. Every evidence item has three parts: the command or
query, the artifact, and a one-line caption (assignment, "The evidence").

## 1. Run definition (plan #39)

| Choice | Value | Source |
|---|---|---|
| First official attempt, R1 | `make down && make reproduce` | assignment line 189; base README lines 143-148; recorded decision on the order of the breaker evidence |
| Standard load | 10 sequential baseline requests, then 200 requests with 50 in flight, 5 distinct quotes, tenant corretora-a | assignment line 189; base README lines 147-148 and 422-423; cmd/loadgen/config.go:29-34; docker-compose.yml:85 |
| Compose profile | the loadgen service is in the Compose profile `load`; `make load` runs `docker compose run --rm --build loadgen` | docker-compose.yml:71-80; Makefile:35-37 |
| Partner profiles | defaults, unchanged (PARTNER_SEED 20260729, partner-flaky failure rate 0.4) | assignment lines 54-55; base README lines 76-79; docker-compose.yml:148-191 |
| Delivery configuration | cache and fallback enabled at boot, as in the delivery | cmd/quotation-api/main.go (WithCache and WithFallback) |
| Defaults check | `make smoke` green before every run | assignment line 181; base README line 400; Makefile:41-43 |
| Declared second round, R2 | only if R1 shows neither the short-circuited trace nor the full step: `FLUSHDB` on Redis only, then `make load`, without `make down` in between | recorded decision on the order of the breaker evidence; Makefile:30-37 (`make reproduce` may recreate the mock) |
| Before/after report | one standard-load run per stage: the baseline (#6) and R1. R2 never replaces R1 in the report | assignment lines 189 and 238; base README lines 422-423 |
| Stage | stage 2: resilience on, parallelization off, collected before the bonus (plan #25) | assignment line 184 |

Frozen parameters, checked in the boot line
`quotation-api: partner_timeout=... redis_addr=...`:

| Parameter | Value |
|---|---|
| PARTNER_TIMEOUT | 2.5s |
| BREAKER_FAILURE_THRESHOLD | 3 |
| BREAKER_OPEN_DURATION | 10s |
| BREAKER_HALF_OPEN_PROBES | 3 |
| CACHE_TTL_CEILING | 300s |
| REDIS_TIMEOUT | 50ms |
| REDIS_ADDR | redis:6379 |

Do not change these parameters to make the evidence appear.

## 2. What the box rehearsal showed

See docs/evidencias/box-rehearsal-39.md. Summary: with the cache on, R1
(`make down && make reproduce`) opens the partner-flaky breaker once
(closed→open) but shows no short circuit and no half-open or closed transition.
The declared R2 shows closed→open→half_open→closed→open and 165 short circuits.
The official result must be confirmed on the Mac.

## 3. Preparation

1. Open a terminal with the shell profile loaded. After a restart, run `colima start` and check `docker version`.
2. Check out the delivery commit on `main` after PR #20 (plan #24, telemetry) is merged. Record `git rev-parse HEAD` and `git status --porcelain`.
3. Confirm that `WithCache` and `WithFallback` are wired in `cmd/quotation-api/main.go`.
4. Copy the scripts in docs/evidencias/scripts/ if they are not yet in the repository.
5. Record the environment: machine, macOS, Go, Docker CLI, Compose, Colima, make, git, image versions.

```sh
set -o pipefail
git rev-parse HEAD | tee docs/evidencias/after-commit.txt
git status --porcelain | tee -a docs/evidencias/after-commit.txt
```

## 4. R1: after measurement (plan #26) and breaker check (plan #39)

```sh
set -o pipefail
mkdir -p docs/evidencias/after-r1
make smoke 2>&1 | tee docs/evidencias/after-r1/make-smoke.txt
bash docs/evidencias/scripts/check-compose-env.sh config after | tee docs/evidencias/after-r1/env-check.txt
START=$(date +%s); echo "START $(date '+%Y-%m-%d %H:%M:%S %Z')" | tee docs/evidencias/after-r1/run-times.txt
bash -c 'set -o pipefail; { make down && make reproduce; } 2>&1 | tee docs/evidencias/after-r1/make-down-and-reproduce-after.txt'
sleep 16
END=$(date +%s); echo "END $(date '+%Y-%m-%d %H:%M:%S %Z')" | tee -a docs/evidencias/after-r1/run-times.txt
bash docs/evidencias/scripts/check-compose-env.sh running after | tee docs/evidencias/after-r1/env-running.txt
bash docs/evidencias/scripts/collect-round.sh after-r1 "$START" "$END" after
```

Stop if `make smoke` or the environment check fails.

Then decide, from docs/evidencias/after-r1/:

- short-circuited trace: `traces with a short-circuited resilience.quote span` printed by collect-round.sh, and `partner_requests_total{partner="partner-flaky",outcome="rejected"}` in prom-instant-partner_requests_total.json;
- full step: breaker-transitions.txt and prom-instant-circuit_breaker_transitions_total.json show closed→open, open→half_open and half_open→closed (or half_open→open) for partner-flaky.

If both are present, R1 is the official breaker evidence. Otherwise continue with R2.

The before/after report (plan #26) always uses R1, whatever the breaker result.

## 5. R2: declared second round, only if R1 did not show the short circuit and the step

Keep the stack from R1 running. Do not run `make down`.

```sh
set -o pipefail
mkdir -p docs/evidencias/after-r2
make smoke 2>&1 | tee docs/evidencias/after-r2/make-smoke.txt
bash docs/evidencias/scripts/check-compose-env.sh running after | tee docs/evidencias/after-r2/env-running.txt
docker compose exec -T redis redis-cli FLUSHDB | tee docs/evidencias/after-r2/redis-flushdb.txt
R2_START=$(date +%s)
bash -c 'set -o pipefail; make load 2>&1 | tee docs/evidencias/after-r2/make-load-after-r2.txt'
sleep 16
END=$(date +%s)
bash docs/evidencias/scripts/collect-round.sh after-r2 "$START" "$END" after
```

The Prometheus window starts at the R1 start (`$START`), so the charts cover R1 and R2.
Counters collected after R2 are cumulative; subtract the R1 values to get R2 alone.
Declare in the caption and in the SAD (section 6) and README: the command, the
`FLUSHDB` on Redis only, no `make down`, the interval between R1 and R2, and the
reason (the warm cache hides partner-flaky).

## 6. Charts (plan #27)

Render while the stack is still up, from the round chosen as breaker evidence
(`after-r1` or `after-r2`):

```sh
python3 docs/evidencias/scripts/plot-evidence-charts.py docs/evidencias/after-r2
```

- Breaker state over time: `circuit_breaker_state{partner="partner-flaky"}` together with the raw counter `sum by (partner, from, to) (circuit_breaker_transitions_total{partner="partner-flaky"})`. `increase(...[5m])` and `changes(...[5m])` are support only. Step 5 s, window up to 5 minutes. The caption says that half-open lasts less than the 10 s export interval and appears through the transitions, and that the order comes from the `from` and `to` labels.
- Cache hit rate: `sum by (partner) (rate(cache_requests_total{result="hit"}[5m])) / sum by (partner) (rate(cache_requests_total[5m]))`. The cumulative ratio is a supporting view. The caption says the value is a property of the standard load.
- p95 of POST /quotes for the "after": `histogram_quantile(0.95, sum by (le) (rate(http_server_request_duration_seconds_bucket{http_route="/quotes",http_request_method="POST"}[5m])))`, rendered with docs/evidencias/scripts/plot_prometheus.py on the same 0-12 s scale as the baseline chart.

Each chart keeps its PromQL and window as text (charts.txt). PNG or JPG, under 5 MB.

Open duration comes from the breaker_transition log timestamps
(open-durations.json), not from the gauge. Capture logs with `--timestamps`,
because the slog text line has no time field and the plain log prefix has
1 s resolution.

## 7. Traces (plan #27)

From the scrubbed `jaeger-traces.json` of the chosen round:

```sh
# Trace with the breaker open: a resilience.quote span with circuit_breaker.short_circuited=true.
jq '[.data[] | select(any(.spans[]?; .operationName == "resilience.quote" and any(.tags[]?; .key == "circuit_breaker.short_circuited" and .value == true)))] | .[0] | {data: [.]}' \
  docs/evidencias/after-r2/jaeger-traces.json > docs/evidencias/after-r2/jaeger-trace-breaker-open.json
# Trace served from the cache: root POST /quotes with cache.result=all_hit and no outgoing HTTP POST span.
jq '[.data[] | select(any(.spans[]?; .operationName == "POST /quotes" and any(.tags[]?; .key == "cache.result" and .value == "all_hit"))) | select(all(.spans[]?; .operationName != "HTTP POST"))] | .[0] | {data: [.]}' \
  docs/evidencias/after-r2/jaeger-traces.json > docs/evidencias/after-r2/jaeger-trace-cache-hit.json
bash docs/evidencias/scripts/check-pii.sh docs/evidencias/after-r2/jaeger-trace-breaker-open.json docs/evidencias/after-r2/jaeger-trace-cache-hit.json
```

Check in the open-breaker trace: the short-circuited partner has no outgoing
`HTTP POST` span, `partner.outcome=rejected`, and the root duration is shorter
than the 2.5 s timeout. Check in the cache trace: no outgoing spans to the
partners served from the cache, with the cache marking. Jaeger window: Last Hour.

## 8. Tests (plan #28)

```sh
set -o pipefail
go test -count=1 ./... 2>&1 | tee docs/evidencias/make-test.txt
go test -race -count=1 ./... 2>&1 | tee docs/evidencias/go-test-race.txt
make smoke 2>&1 | tee docs/evidencias/make-smoke.txt
grep -c -- '--- SKIP' docs/evidencias/make-test.txt || true
git diff --stat cbc3c1ee7f595d066d44fa2825c019c74da8bc6d HEAD -- '*_test.go' | tee docs/evidencias/existing-tests-diff.txt
```

`make test` runs `go test ./...`; the saved output uses `-count=1`. Expect no
SKIP, no failure and no race. Existing test files must be unchanged, or the
change must be explained.

## 9. The 7 rows of the evidence table (plan #28)

Assignment lines 190-197; acceptance line 237.

| # | Evidence | Artifact | Round of origin |
|---|---|---|---|
| 1 | Before/after report, full `make reproduce` output, same load | docs/evidencias/before-after-report.md | before (#6) and R1 |
| 2 | `make test` output | docs/evidencias/make-test.txt | command itself |
| 3 | Trace with the breaker open | jaeger-trace-breaker-open.json | R1 or declared R2 |
| 4 | Trace served from the cache | jaeger-trace-cache-hit.json | R1 |
| 5 | Breaker state over time, with PromQL | breaker-state.png and charts.txt | R1 or declared R2 |
| 6 | Cache hit rate, with PromQL | cache-hit-rate.png and charts.txt | R1 |
| 7 | p95 of POST /quotes, before and after, same scale | prometheus-p95-post-quotes.png of each stage | before (#6) and R1 |

## 10. Before tearing down

Export everything before `make down`: Prometheus has no volume and keeps one
hour, and `make down` clears Jaeger and Prometheus. Then:

```sh
make down
bash docs/evidencias/scripts/check-pii.sh $(find docs/evidencias -type f \( -name '*.json' -o -name '*.txt' -o -name '*.log' -o -name '*.md' \))
```
