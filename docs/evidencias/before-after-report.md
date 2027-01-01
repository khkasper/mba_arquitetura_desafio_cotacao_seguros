# Before/after report (plan #26)

Text report. Same standard load in both runs: 10 sequential baseline requests,
then 200 requests with 50 in flight, 5 distinct quotes, tenant corretora-a
(assignment line 189; base README lines 422-423). Both runs were measured on the
student's own Mac.

Stage 1 is the base commit. Stage 2 is the delivery with resilience on
(cache, circuit breaker and fallback) and parallelization off. The bonus stage
(plan #25), if measured, goes in a separate file.

The "after" column is **R1** (`make down && make reproduce`). The declared
second round, R2, is not part of this report; it is declared in
[README.md](README.md#declared-second-round-r2).

## Runs

| Item | Before (stage 1, baseline #6) | After (stage 2, R1) |
|---|---|---|
| Command | `make down && make reproduce` | `make down && make reproduce` |
| Commit | `cbc3c1ee7f595d066d44fa2825c019c74da8bc6d` | `c881f644ba41c355e03bbba52bb174464896ebef` ([after-commit.txt](after-commit.txt):1) |
| Start / end (America/Sao_Paulo) | 2026-12-31 12:15:15 / 12:17:10, exit 0 | 2027-01-01 08:56:26 / 08:58:01 ([after-r1/run-times.txt](after-r1/run-times.txt):1-2) |
| Machine | Mac, Apple M1, arm64, macOS 27.3.1; Go 1.25.14; Docker CLI 29.10.2; Compose v5.8.1; Colima | Same Mac and same versions: Apple M1, arm64, macOS 27.3.1; Go 1.25.14; Docker CLI 29.10.2; Compose v5.8.1; Colima v0.10.3 ([environment-after.md](environment-after.md)) |
| Effective configuration (boot line) | not printed by the unchanged baseline | `partner_timeout=2.5s breaker_failure_threshold=3 breaker_open_duration=10s breaker_half_open_probes=3 cache_ttl_ceiling=300s redis_timeout=50ms redis_addr=redis:6379` ([after-r1/effective-config.txt](after-r1/effective-config.txt):2) |
| Defaults check | `make smoke` PASS | `make smoke` PASS; no resilience variable set in the container ([after-r1/make-smoke.txt](after-r1/make-smoke.txt), [after-r1/env-running.txt](after-r1/env-running.txt):9) |
| Full output | [baseline/make-down-and-reproduce-before.txt](baseline/make-down-and-reproduce-before.txt) | [after-r1/make-down-and-reproduce-after.txt](after-r1/make-down-and-reproduce-after.txt) |

Source of the "before" column: [baseline/README.md](baseline/README.md), sections
"Results from the loadgen" and "Official today values", and
[baseline/environment.md](baseline/environment.md).

## Load phase (200 requests, 50 in flight): official values

| Metric | Before | After (R1) | Difference |
|---|---|---|---|
| p95 | 8.01s | 198ms | -7.81s (-97.5%) |
| p99 | 8.03s | 212ms | -7.82s (-97.4%) |
| Success rate (loadgen: every HTTP 200) | 120 of 200 (60%) | 200 of 200 (100%) | +80 requests (+40 p.p.) |
| Throughput | 8.0 req/s in 24.90s | 799.3 req/s in 250ms | x99.9 |
| Failures | HTTP 502 from partner-flaky: 80 | none | -80 |

Sources: before, [baseline/make-down-and-reproduce-before.txt](baseline/make-down-and-reproduce-before.txt):478-482;
after, [after-r1/make-down-and-reproduce-after.txt](after-r1/make-down-and-reproduce-after.txt):512-515.

The loadgen counts every HTTP 200 as a success, including degraded responses.
The split by outcome is in the next sections.

## Baseline phase (10 requests, 1 in flight)

| Metric | Before | After (R1) | Difference |
|---|---|---|---|
| p95 | 2.04s | 2.05s | +0.01s |
| Success rate | 5 of 10 (50%) | 10 of 10 (100%) | +5 requests (+50 p.p.) |
| Throughput | 0.5 req/s in 18.84s | 1.0 req/s in 10.06s | x2.0 |

Sources: before, [baseline/make-down-and-reproduce-before.txt](baseline/make-down-and-reproduce-before.txt):473-476;
after, [after-r1/make-down-and-reproduce-after.txt](after-r1/make-down-and-reproduce-after.txt):507-510.

## Degraded responses (after only)

The baseline does not emit `quotation_responses_total`. In R1 the counter, read
after the run, covers the 210 requests of both phases
([after-r1/prom-instant-quotation_responses_total.json](after-r1/prom-instant-quotation_responses_total.json)).
The split per phase comes from the `quotation.outcome` attribute of the root
span `POST /quotes` of each request in the Jaeger export
([after-r1/jaeger-traces.json](after-r1/jaeger-traces.json), 210 root spans),
taking the first 10 root spans in start-time order as the baseline phase.

| Outcome | Before | After R1, whole run (210) | After R1, baseline phase (10) | After R1, load phase (200) |
|---|---|---|---|---|
| complete | not emitted | 192 | 7 | 185 |
| partial (degraded HTTP 200) | not emitted | 18 | 3 | 15 |
| refused | not emitted | 0 | 0 | 0 |

| Success rate, load phase | Before | After (R1) |
|---|---|---|
| loadgen (every HTTP 200) | 120 of 200 (60%) | 200 of 200 (100%) |
| useful (complete only) | 120 of 200 (60%), no degraded response existed | 185 of 200 (92.5%) |
| degraded (partial) | 0 | 15 of 200 (7.5%) |

Over the whole R1 run, the useful success rate is 192 of 210 (91.4%). Even
counting only complete responses, the after load phase (92.5%) is well above
the before load phase (60%).

## Prometheus p95 chart (visual evidence)

| Item | Before | After (R1) |
|---|---|---|
| PromQL | `histogram_quantile(0.95, sum by (le) (rate(http_server_request_duration_seconds_bucket{http_route="/quotes",http_request_method="POST"}[5m])))` | same |
| Window | 2026-12-31 12:15:30 to 12:19:00 America/Sao_Paulo, step 5s, range [5m] | 2027-01-01 08:56:41 to 08:59:51 America/Sao_Paulo (11:56:41 to 11:59:51 UTC), step 5s, range [5m] |
| Settled value | about 9.70s | about 0.23s (0.2295s at 08:57:56, 0.2298s at 08:58:01; [after-r1/prom-p95-post-quotes.json](after-r1/prom-p95-post-quotes.json)) |
| Scale | 0-12 s | 0-12 s |
| Chart | [baseline/prometheus-p95-post-quotes.png](baseline/prometheus-p95-post-quotes.png) | [after-r1/p95-latency-after.png](after-r1/p95-latency-after.png) |

The Prometheus value is a histogram interpolation and includes the 10 baseline
requests. The official latency values are the loadgen ones above.

The after series has only two valid points (08:57:56 and 08:58:01) because the
R1 load phase lasted 250 ms and Prometheus exports every 10 s; the line stays
close to the axis on the 0-12 s scale of the baseline chart. Chart command:
[after-r1/p95-chart-command.txt](after-r1/p95-chart-command.txt).

## RNF-04: p95 of responses served entirely from the cache

There is no "before" value for RNF-04: the baseline (stage 1, base commit) had no cache, so no response could be served entirely from the cache. RNF-04 is measured only in the "after" stage.

Computed from the R1 Jaeger export with
`jq -f docs/evidencias/scripts/rnf04-jaeger.jq --argjson loadgen_p95_ms 198 docs/evidencias/after-r1/jaeger-traces.json`
([after-r1/rnf04-jaeger.json](after-r1/rnf04-jaeger.json), command in
[after-r1/rnf04-command.txt](after-r1/rnf04-command.txt)).

| Item | Value |
|---|---|
| Criterion | load-phase root span `POST /quotes` with `cache.result=all_hit`, HTTP 200, no outgoing partner HTTP span and no short circuit |
| Sample size n | 160 (partial cache excluded: 40; no hit excluded: 0; inconsistent all_hit excluded: 0) |
| p95 (nearest rank) | 18.967 ms |
| Target (SAD, RNF-04) | <= 100 ms |
| Result | within target |
| Control | root-span p95 of all 200 load requests 195.095 ms vs loadgen p95 198 ms; difference 2.905 ms, tolerance 19.8 ms: control within tolerance |

## Notes

- Box rehearsal of R1 on PR #20 head 1a4a211 (Linux, not official): load phase p95 200-219 ms, success 200 of 200 ([box-rehearsal-39.md](box-rehearsal-39.md):45). Do not use these numbers in the official report.
- Captions state the round of origin: before, R1 or R2.
