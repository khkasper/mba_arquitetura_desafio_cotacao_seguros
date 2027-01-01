# Evidence (docs/evidencias)

All evidence is in English and uses only the synthetic loadgen data. Each piece
of evidence has three parts: the command or query that generated it, the
artifact, and a one-line caption (assignment, "The evidence"). Load evidence
states its round of origin: **before** (stage 1, baseline #6), **R1**
(`make down && make reproduce`, stage 2) or **R2** (declared second round:
`FLUSHDB` on Redis only, then `make load`, without `make down`).

- Before (stage 1): [baseline/](baseline/README.md), commit `cbc3c1ee7f595d066d44fa2825c019c74da8bc6d`.
- After (stage 2): R1 in [after-r1/](after-r1/), declared R2 in [after-r2/](after-r2/), commit `c881f644ba41c355e03bbba52bb174464896ebef` ([after-commit.txt](after-commit.txt)).
- Environment of the after: [environment-after.md](environment-after.md).
- Before/after report: [before-after-report.md](before-after-report.md).
- Breaker of partner-flaky: [breaker-partner-flaky.md](breaker-partner-flaky.md).
- Procedure: [runbook-mac-evidence.md](runbook-mac-evidence.md); box rehearsal (not official): [box-rehearsal-39.md](box-rehearsal-39.md).
- Scripts: [scripts/](scripts/).

## The 7 rows of the evidence table

Assignment lines 190-197; acceptance line 237.

| # | Evidence | Command or query | Artifact | Caption | Round of origin |
|---|---|---|---|---|---|
| 1 | Before/after report | `make down && make reproduce` in both runs, same standard load (10 baseline requests, then 200 requests with 50 in flight) | [before-after-report.md](before-after-report.md), full outputs [baseline/make-down-and-reproduce-before.txt](baseline/make-down-and-reproduce-before.txt) and [after-r1/make-down-and-reproduce-after.txt](after-r1/make-down-and-reproduce-after.txt) | In the load phase, p95 falls from 8.01s to 198ms, the loadgen success rate rises from 120 of 200 (60%) to 200 of 200 (100%), of which 185 complete and 15 partial, and throughput rises from 8.0 to 799.3 req/s. | before and R1 |
| 2 | `make test` output | `go test -count=1 ./...` (the `make test` suite with `-count=1`) | [make-test.txt](make-test.txt); also [go-test-race.txt](go-test-race.txt), [make-smoke.txt](make-smoke.txt), [existing-tests-diff.txt](existing-tests-diff.txt); at `0c0fd7c`, with the optional parallel aggregation: [make-test-parallel.txt](make-test-parallel.txt) and [make-smoke-parallel.txt](make-smoke-parallel.txt); stage 3 report: [stage3-parallel-report.md](stage3-parallel-report.md); workstation confirmation: [workstation-confirmation/](workstation-confirmation/) | All 8 packages pass, with no failure and no skipped test; `-race` finds no race, `make smoke` passes, and the 26 test files changed since the base commit are all additions. | command itself, at c881f64 |
| 3 | Trace with the breaker open | `curl -sf 'http://localhost:16686/api/traces?service=quotation-api&start=1798804586000000&end=1798804745000000&limit=1000'` ([after-r2/jaeger-command.txt](after-r2/jaeger-command.txt)), then the selection query in [runbook-mac-evidence.md](runbook-mac-evidence.md) section 7; Jaeger window Last Hour | [after-r2/jaeger-trace-breaker-open.json](after-r2/jaeger-trace-breaker-open.json) (trace `1fe254295f4ea7134c9b00ba477e8224`) | The request is answered HTTP 200 in 8.084 ms without calling partner-flaky: its `resilience.quote` span has `circuit_breaker.short_circuited=true`, `circuit_breaker.state=open` and `partner.outcome=rejected`, and there is no outgoing `HTTP POST` span to it. | declared R2 |
| 4 | Trace served from the cache | `curl -sf 'http://localhost:16686/api/traces?service=quotation-api&start=1798804586000000&end=1798804682000000&limit=1000'` ([after-r1/jaeger-command.txt](after-r1/jaeger-command.txt)), then the selection query in [runbook-mac-evidence.md](runbook-mac-evidence.md) section 7; Jaeger window Last Hour | [after-r1/jaeger-trace-cache-hit.json](after-r1/jaeger-trace-cache-hit.json) (trace `024da20444eb483eb1f8ec8027147a05`) | The quote is answered HTTP 200 in 2.213 ms from the cache: the root span has `cache.result=all_hit` and `cache.hits=3`, the three `resilience.quote` spans have `cache.result=hit`, and there is no outgoing `HTTP POST` span to any partner. | R1 |
| 5 | Breaker state over time | `circuit_breaker_state{partner="partner-flaky"}` and `sum by (partner, from, to) (circuit_breaker_transitions_total{partner="partner-flaky"})`; window 2027-01-01 08:57:26 to 08:59:01 America/Sao_Paulo, step 5 s | [breaker-partner-flaky.md](breaker-partner-flaky.md), [after-r2/breaker-state.png](after-r2/breaker-state.png), [after-r2/charts.txt](after-r2/charts.txt) | The partner-flaky breaker goes closed → open in R1, back to closed in R2 and open again; half-open (0.162 s) is shorter than the 10 s export interval and appears through the transition counters. | R1 + declared R2 |
| 6 | Cache hit rate | `sum by (partner) (rate(cache_requests_total{result="hit"}[5m])) / sum by (partner) (rate(cache_requests_total[5m]))`; window 2027-01-01 08:57:46 to 08:58:01 America/Sao_Paulo, step 5 s | [after-r1/cache-hit-rate.png](after-r1/cache-hit-rate.png), [after-r1/charts.txt](after-r1/charts.txt) | The hit rate rises from 0 to about 0.98 for partner-slow and partner-degrading and about 0.78 for partner-flaky as the cache warms up; the value is a property of the standard load, not of production. | R1 |
| 7 | p95 of `POST /quotes`, before and after | `histogram_quantile(0.95, sum by (le) (rate(http_server_request_duration_seconds_bucket{http_route="/quotes",http_request_method="POST"}[5m])))`; before window 2026-12-31 12:15:30 to 12:19:00, after window 2027-01-01 08:56:41 to 08:59:51 America/Sao_Paulo, step 5 s | [baseline/prometheus-p95-post-quotes.png](baseline/prometheus-p95-post-quotes.png) and [after-r1/p95-latency-after.png](after-r1/p95-latency-after.png), both on the 0-12 s scale | The server-side p95 settles at about 9.70s before and about 0.23s after; the after series has only two points because the R1 load phase lasted 250 ms and Prometheus exports every 10 s. | before and R1 |

## Declared second round (R2)

R1 was checked first, as the recorded decision on the breaker evidence order
requires. R1 opened the partner-flaky breaker once (closed→open,
calls_sent=47) but had 0 short-circuited traces and no half-open or closed
transition ([after-r1/breaker-transitions.txt](after-r1/breaker-transitions.txt),
[after-r1/collect-console.txt](after-r1/collect-console.txt):629). The declared
R2 was therefore run:

| Item | Value | Source |
|---|---|---|
| Commands | `docker compose exec -T redis redis-cli FLUSHDB` (output `OK`), then `make load`; no `make down` between R1 and R2, so the partner mocks kept their sequence counters | [after-r2/redis-flushdb.txt](after-r2/redis-flushdb.txt), [after-r2/make-load-after-r2.txt](after-r2/make-load-after-r2.txt) |
| Number of rounds | 2: R1 and R2 | — |
| Interval | R1 ended 08:58:01; R2 started 08:58:37; 36 s later | [after-r1/run-times.txt](after-r1/run-times.txt), [after-r2/run-times.txt](after-r2/run-times.txt) |
| Redis cleanup | `FLUSHDB` on Redis only; nothing else was restarted or changed | [after-r2/redis-flushdb.txt](after-r2/redis-flushdb.txt) |
| Reason | the warm cache kept requests away from partner-flaky, so R1 could not show the short circuit or the full step | R1 result above |
| Configuration | same defaults as R1 ([after-r2/effective-config.txt](after-r2/effective-config.txt):2); `make smoke` PASS before R2 ([after-r2/make-smoke.txt](after-r2/make-smoke.txt)) | |
| Result | open→half_open, half_open→closed, closed→open; 165 short-circuited traces; load phase 200 of 200, p95 12ms | [after-r2/breaker-transitions.txt](after-r2/breaker-transitions.txt):2-4, [after-r2/collect-console.txt](after-r2/collect-console.txt):338, [after-r2/make-load-after-r2.txt](after-r2/make-load-after-r2.txt):241-243 |

R2 never replaces R1 in the before/after report, which compares the before with
R1 only. R2 is the source of the open-breaker trace and of the breaker chart
with the full step.

## RNF-04

p95 of the R1 load-phase responses served entirely from the cache: 18.967 ms
over n = 160 requests, within the target of 100 ms. Details in
[before-after-report.md](before-after-report.md#rnf-04-p95-of-responses-served-entirely-from-the-cache)
and [after-r1/rnf04-jaeger.json](after-r1/rnf04-jaeger.json).

## Personal data check

`bash docs/evidencias/scripts/check-pii.sh $(find docs/evidencias -type f ! -name '*.png')`
returns OK. `check-pii.sh` skips the files in `scripts/`, which contain the
search patterns themselves, and ignores the 16 GiB memory size in bytes
(`hw.memsize=17179869184`).

> Note on file names: `collect-round.sh` writes the quotation-api log and the breaker transition lines as `quotation-api.log` and `breaker-transitions.log`. The repository `.gitignore` excludes `*.log`, so these four files are committed unchanged as `after-r1/` and `after-r2/` `quotation-api.txt` and `breaker-transitions.txt`. The console records (`collect-console.txt`) keep the original names.
