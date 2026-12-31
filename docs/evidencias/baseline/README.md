# Baseline evidence: the "before" (stage 1, plan #6)

This folder holds the "before" measurement of the quotation platform, taken on the student's own Mac
on 2026-12-31 before any code change. It is **stage 1** of the three measurement stages: the base
commit, with the standard load and the default partner profiles.

- Commit measured: `cbc3c1ee7f595d066d44fa2825c019c74da8bc6d` (base commit), working tree clean before the run ([pre-measurement-state.txt](pre-measurement-state.txt)).
- Command: `make down && make reproduce` with the default load (10 baseline requests, 1 in flight; then 200 requests, 50 in flight; 5 distinct quotes). No partner profile, `cmd/partner-mock`, `cmd/loadgen` or other code was changed.
- Run: started 2026-12-31 12:15:15 and finished 12:17:10 America/Sao_Paulo (UTC-3), exit code 0 ([run-times.txt](run-times.txt)).
- Environment: see [environment.md](environment.md).

## Measurement command

This is the measurement part of the command that was actually run, split into lines. It ran in the repository after loading the shell profile and recording the Git state. The complete original command line is in [run-times.txt](run-times.txt).

```sh
START=$(date '+%Y-%m-%d %H:%M:%S %Z')
echo "START $START"
( make down && make reproduce ) > /tmp/baseline-plan6/reproduce.txt 2>&1
RC=$?
END=$(date '+%Y-%m-%d %H:%M:%S %Z')
echo "END $END exit=$RC"
printf 'start: %s\nend: %s\nexit: %s\n' "$START" "$END" "$RC" > /tmp/baseline-plan6/run-times.txt
cat /tmp/baseline-plan6/reproduce.txt
```

The subshell redirected both standard output and standard error of `make down` and `make reproduce` to the same file, and `RC` captured the exit code. This baseline did not use `tee`.

From the "after" measurement onward, the command will be:

```sh
bash -c 'set -o pipefail; { make down && make reproduce; } 2>&1 | tee /tmp/after-reproduce.txt'
```

The braces capture both steps, and `pipefail` preserves a failure of either step. For later runs, wait at least 20-30 seconds after the load ends so that the last metrics are exported, end the Prometheus query range at the current time, and export everything before `make down`.

## Results from the loadgen (client-side)

Source: [make-down-and-reproduce-before.txt](make-down-and-reproduce-before.txt), the complete output saved by shell redirection (see [Measurement command](#measurement-command)).

| Phase | Requests | In flight | Window (UTC) | Success | p50 | p95 | p99 | max | Throughput | Failures |
|---|---|---|---|---|---|---|---|---|---|---|
| baseline | 10 | 1 | 15:16:26 to 15:16:45 | 5 of 10 (50%) | 1.90s | 2.04s | 2.04s | 2.04s | 0.5 req/s in 18.84s | HTTP 502 from partner-flaky: 5 |
| load | 200 | 50 | 15:16:45 to 15:17:10 | 120 of 200 (60%) | 6.11s | 8.01s | 8.03s | 8.06s | 8.0 req/s in 24.90s | HTTP 502 from partner-flaky: 80 |

Comparison printed by the loadgen: p95 2.04s -> 8.01s (3.9x), max 2.04s -> 8.06s (3.9x), success 50% -> 60%, throughput 0.5 -> 8.0 req/s.

How to read it:

- The baseline is already slow with one request at a time (p50 1.90s): it is the sum of the three partners called in series.
- Under load the p95 goes from 2.04s to 8.01s. The failure rate comes from partner-flaky, which fails the same way with or without load; the difference between 50% and 60% comes from the small baseline sample (10 requests).
- All failures are `HTTP 502 from partner-flaky`: one failing partner fails the whole quote, because there is no fallback.

### Official "today" values for the non-functional requirements

- The official "today" values for latency and success come from the **load phase** (200 requests, 50 in flight) of the loadgen output: **p95 8.01s, p99 8.03s, success 120 of 200 (60%)**, throughput 8.0 req/s.
- The "today" value for the requirement about calls avoided by an open circuit breaker **does not exist in the baseline**: the base code has no circuit breaker, so no call is short-circuited. It is declared as not existing here.

### Control comparison (server-side check of the official numbers)

The project's measurement method takes the official latency values from the loadgen load phase and cross-checks them against the server-side root spans exported from Jaeger.

The load-phase p95 and p99 were recomputed from the Jaeger export (`jaeger-traces-post-quotes.json`), using the duration of the root `POST /quotes` span of the last 200 traces and the same nearest-rank percentile as the loadgen (`cmd/loadgen/report.go:86-95`):

| Source | p95 | p99 |
|---|---|---|
| loadgen, client-side (official) | 8.01s | 8.03s |
| Jaeger root span, server-side | 8009.149 ms | 8031.675 ms |

The difference is about 1 ms, within the expected client/server overhead, so the official values are consistent with the traces.

## Prometheus: p95 of POST /quotes (server-side)

Captured through the Prometheus HTTP API at 2026-12-31 12:17, with the stack still up and before any `make down`.

![p95 of POST /quotes, baseline](prometheus-p95-post-quotes.png)

- PromQL: `histogram_quantile(0.95, sum by (le) (rate(http_server_request_duration_seconds_bucket{http_route="/quotes",http_request_method="POST"}[5m])))`
- Window: 2026-12-31 12:15:30 to 12:19:00 America/Sao_Paulo (15:15:30 to 15:19:00 UTC), step 5s, range `[5m]`.
- Data: [prometheus-p95-post-quotes.json](prometheus-p95-post-quotes.json). After the run the series settles at about 9.70s (last point 9.7026s).
- p50 and p99, same window: [prometheus-p50-p95-p99-post-quotes.png](prometheus-p50-p95-p99-post-quotes.png), data in [prometheus-p50-post-quotes.json](prometheus-p50-post-quotes.json) (settles at about 5.28s) and [prometheus-p99-post-quotes.json](prometheus-p99-post-quotes.json) (settles at about 9.94s).
- All queries, including the complementary runbook queries per partner, are listed in [prometheus-queries.txt](prometheus-queries.txt).

Declarations:

- The Prometheus chart with `[5m]` **includes the 10 baseline requests** together with the 200 load requests.
- Prometheus measures **server-side**; the loadgen measures **client-side**. The Prometheus values are histogram interpolations over the `[5m]` range, so they differ from the loadgen percentiles. The official values are the loadgen ones above.
- Why the Prometheus p95 (about 9.70s) is higher than the loadgen p95 (8.01s): the server histogram `http_server_request_duration_seconds` has buckets at 5, 7.5 and 10 seconds. Most load-phase requests took between 6 and 8.1 seconds, so they fall in the 5-7.5 and 7.5-10 buckets, and `histogram_quantile` interpolates linearly inside the 7.5-10 bucket, placing the 95th percentile near its upper edge. The loadgen computes an exact nearest-rank percentile over the raw durations. The `[5m]` range also mixes in the 10 baseline requests. The Jaeger root spans (control comparison above) confirm the exact server-side p95 is 8009 ms.
- Metric export: the API exports metrics every 10 seconds, and Prometheus scrapes every 5 seconds.
- Both charts use a fixed y-axis from 0 to 12 seconds, which later measurement stages reuse so that the "before" and "after" charts share the same scale. They are rendered with Matplotlib by [../scripts/plot_prometheus.py](../scripts/plot_prometheus.py); the command is in [prometheus-queries.txt](prometheus-queries.txt).
- Export time: the Prometheus queries ran at about 12:17:21 -03, after the run ended; the points after that time hold no new data: the `[5m]` series roughly repeat the last value, while the `[1m]` series drift and then become NaN as the 1-minute window empties (see `prometheus-queries.txt`).
- No Prometheus UI screenshot was taken: the evidence is the API export plus the chart rendered from it, with the query and the window in the chart itself. A UI screenshot can be added later if wanted.

### Request counts recorded by Prometheus

The API exports metrics every **10 seconds** (`metricInterval` in `internal/platform/telemetry.go`), and Prometheus scrapes every **5 seconds** (`deploy/prometheus/prometheus.yml`). This delay explains why the first Prometheus point appears after the first requests and why the values keep changing shortly after the load ends.

The following instant queries were evaluated at `time=1798730250` (2026-12-31 12:17:30 America/Sao_Paulo, 15:17:30 UTC). That is 20 seconds after the run ended (12:17:10) and before the separate `POST /quotes` check (12:19:03). They were exported at 12:27:58 from the same stack, which had not been taken down. The exact commands and queries are in [prometheus-queries.txt](prometheus-queries.txt).

POST /quotes responses by HTTP status ([prometheus-server-counts.json](prometheus-server-counts.json)):

| HTTP status | Responses |
|---|---|
| 200 | 125 |
| 502 | 85 |
| Total | 210 |

These counts match the loadgen output: 5 + 120 = 125 successes and 5 + 80 = 85 failures.

Calls to the partners, grouped by `server_address` and `server_port` ([prometheus-partner-counts.json](prometheus-partner-counts.json)):

| Partner | Calls |
|---|---|
| partner-slow:8080 | 210 |
| partner-flaky:8080 | 210 |
| partner-degrading:8080 | 125 |

partner-degrading received only the 125 requests that did not fail at partner-flaky. Grouping by address and port also separates the partners when the API runs on the host, where they are `localhost:9001` to `localhost:9003`. The corresponding p95 per partner is in [prometheus-p95-per-partner-server-port.json](prometheus-p95-per-partner-server-port.json).

## Jaeger: traces of POST /quotes

Exported through the Jaeger HTTP API (service `quotation-api`, operation `POST /quotes`, lookback 1h, limit 1000) while the stack was up: [jaeger-traces-post-quotes.json](jaeger-traces-post-quotes.json), 210 traces (10 baseline + 200 load). Full analysis: [jaeger-traces-summary.txt](jaeger-traces-summary.txt).

- **Longest trace** `9387c1c9fb83dcea0743dfc2265aa95c` ([jaeger-trace-longest.json](jaeger-trace-longest.json)), load phase, server span 8055.100 ms, status 200:
  - `POST /quotes` (server): 0.000 to 8055.100 ms
  - `HTTP POST` -> partner-slow: 0.112 to 1703.073 ms
  - `HTTP POST` -> partner-flaky: 1703.217 to 1905.268 ms
  - `HTTP POST` -> partner-degrading: 1905.390 to 8054.986 ms
  - Each partner call starts after the previous one ends (gaps of 0.144 ms and 0.122 ms), with no overlap: the calls are sequential and the quote latency is their sum. The same holds for all 125 four-span traces.
- **Trace with error=true** `61f95136f7e355fa37e627fb47e34e87` ([jaeger-trace-error-partner-flaky.json](jaeger-trace-error-partner-flaky.json)), baseline phase, 3 spans:
  - `POST /quotes` (server): 0.000 to 1693.526 ms, status 502, error=true
  - `HTTP POST` -> partner-slow: 0.087 to 1531.203 ms, status 200
  - `HTTP POST` -> partner-flaky: 1531.247 to 1693.466 ms, status 503, error=true
  - There is no partner-degrading span: the request was aborted at partner-flaky. All 85 three-span traces have this shape.
- No Jaeger UI screenshot was taken; the JSON exports are the source. UI screenshots can be added later if wanted.

## Checks of the base commit

| Check | Result | File |
|---|---|---|
| `make smoke` | PASS (exit 0) | [make-smoke.txt](make-smoke.txt) |
| `make test` | all packages ok (exit 0) | [make-test.txt](make-test.txt) |
| `make ps` after the run | eight services up; quotation-api, the three partners and redis healthy | [make-ps.txt](make-ps.txt) |
| `POST /quotes` (after the measurement and the exports) | HTTP 200 in 1.961301s | [post-quotes-check.txt](post-quotes-check.txt) |

Smoke numbers at the base commit: 3 consecutive failures opens on request 9; 5 consecutive failures on request 42; 50% failures over a window of 10 on request 10; 60% failures over a window of 20 on request 55; burst of 9 consecutive failures at sequences 49-57.

## Files

| File | Content |
|---|---|
| make-down-and-reproduce-before.txt | Complete raw output of `make down && make reproduce` |
| run-times.txt | Start and end time of the run, exit code, exact command run and command for later runs |
| pre-measurement-state.txt | Commit and clean working tree before the measurement |
| environment.md, environment-raw.txt, environment-supplement.txt | Machine, tool versions, builder, Redis version, images, image IDs and digests, commit and times |
| make-smoke.txt, make-test.txt | Smoke and test output at the base commit |
| make-ps.txt, post-quotes-check.txt | Services after the run and a `POST /quotes` call |
| docker-compose-images.txt | `docker compose images` |
| prometheus-*.json, prometheus-*.png, prometheus-queries.txt | Prometheus exports, charts, queries and window |
| jaeger-traces-post-quotes.json, jaeger-trace-longest.json, jaeger-trace-error-partner-flaky.json, jaeger-traces-summary.txt | Jaeger exports and analysis |
