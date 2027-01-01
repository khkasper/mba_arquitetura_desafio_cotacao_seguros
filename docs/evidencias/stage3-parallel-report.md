# Stage 3: resilience with parallel partner aggregation (bonus evidence)

This report is complementary bonus evidence for plan #25. It does not replace the official before/after report in [before-after-report.md](before-after-report.md), which stays the mandatory evidence and was measured with the defaults. Parallel aggregation is off by default; this stage turns it on only through the `PARALLEL_AGGREGATION` environment variable.

## The three stages

| Stage | What runs | Evidence |
|---|---|---|
| 1. Before | Unchanged baseline, no resilience | [baseline/](baseline/) and [before-after-report.md](before-after-report.md) |
| 2. After, parallel off | Resilience (timeout, circuit breaker, cache, fallback) with defaults | [after-r1/](after-r1/), [after-r2/](after-r2/) and [before-after-report.md](before-after-report.md) |
| 3. After, parallel on | Same as stage 2 plus `PARALLEL_AGGREGATION=true` | This report, [stage3-parallel-r1/](stage3-parallel-r1/), [stage3-parallel-r2/](stage3-parallel-r2/), [stage3-parallel-r3/](stage3-parallel-r3/) |

## How stage 3 was run

- Workstation: the same target machine used for the official report (see [environment-after.md](environment-after.md)).
- Commit: `0c0fd7cea7daac4a03f6ea4eb85e411e349ad039` (main after "Add optional parallel partner aggregation (plan #25) (#26)"), no tracked changes (the working tree had only untracked evidence folders).
- Command, once per run:

  ```sh
  export PARALLEL_AGGREGATION=true
  make down && make reproduce
  ```

  The variable is exported so that it reaches `make reproduce`, not only `make down`.
- Load and partner profiles: the standard load from `make reproduce` (10 serial baseline requests, then 200 requests with 50 in flight) and the default partner profiles, unchanged.
- Configuration check in every run: `check-compose-env.sh` passed for the defaults (partner timeout 2.5 s, breaker threshold 3, open duration 10 s, 3 half-open probes, cache TTL ceiling 300 s, Redis timeout 50 ms), the running container had `PARALLEL_AGGREGATION=true`, and the boot log line shows `parallel_aggregation=true`.
- Evidence was collected with `collect-round.sh` before the next `make down`, and the PII check passed in every run.

## Results per run

Latency, success and throughput come from the loadgen output in each run's `make-down-and-reproduce.txt`. Outcomes, timeouts and breaker transitions come from the Prometheus counters in each run folder (they cover all 210 requests of the run).

| Run | Start (UTC-3) | Load-phase p95 | Load-phase p99 | Load-phase success | Load-phase throughput | Whole-run complete / partial / refused (210 requests) | Whole-run partner timeouts (210 requests) | Whole-run breaker transitions (210 requests) |
|---|---|---|---|---|---|---|---|---|
| r1 | 2027-01-01 10:21:23 | 205 ms | 213 ms | 200/200 (100%) | 815.8 req/s | 192 / 18 / 0 | 0 | partner-flaky closed to open (1) |
| r2 | 2027-01-01 10:26:58 | 199 ms | 216 ms | 200/200 (100%) | 794.7 req/s | 192 / 18 / 0 | 0 | partner-flaky closed to open (1) |
| r3 | 2027-01-01 10:27:50 | 200 ms | 219 ms | 200/200 (100%) | 773.6 req/s | 192 / 18 / 0 | 0 | partner-flaky closed to open (1) |

The cold baseline phase (10 serial requests, 1 in flight, cache empty) had p95 1.69 s, 1.68 s and 1.68 s and 1.2 req/s in the three runs, with 10/10 successes. That baseline phase has 10 requests, only 5 of which are cold (5 distinct quotes), and with 10 samples the loadgen nearest-rank p95 is the maximum (`cmd/loadgen/report.go:86-94`).

In every run the partner-flaky breaker opened once at the start of the load phase and was still open when the run ended, so no half-open or close transitions were recorded inside the window. Partner requests per run: partner-flaky 29 successes and 18 errors, partner-slow 5 successes, partner-degrading 5 successes; the rest were cache hits.

## Comparison with stage 2 (official run r1)

| Metric (phase) | Stage 2, parallel off | Stage 3, parallel on (r1 / r2 / r3) |
|---|---|---|
| Baseline-phase p95 (10 requests, 5 cold; p95 = maximum) | 2.05 s | 1.69 s / 1.68 s / 1.68 s |
| Baseline-phase throughput (10 requests) | 1.0 req/s | 1.2 req/s in all runs |
| Load-phase p95 (200 requests) | 198 ms | 205 ms / 199 ms / 200 ms |
| Load-phase throughput (200 requests) | 799.3 req/s | 815.8 / 794.7 / 773.6 req/s |
| Whole-run complete / partial / refused (210 requests) | 192 / 18 / 0 | 192 / 18 / 0 in all runs |
| Whole-run partner timeouts (210 requests) | 0 | 0 in all runs |

## Reading the results

- Parallel aggregation helps where the partners are actually called: on cold requests the slowest partner no longer adds to the others, and the baseline-phase p95 dropped from 2.05 s to about 1.68 s (about 18% lower). That p95 is the maximum of the 10 baseline requests, only 5 of which are cold.
- Under the standard load, almost every partner answer comes from the cache, so the load results stay close to stage 2: throughput is within run-to-run variation, and the load p95 and p99 were 1 to 7 ms higher than stage 2 in all three runs. Three runs are not enough to say whether that small difference is real, so this report does not claim a load-phase gain or loss from parallel mode.
- Outcomes are the same as stage 2 (192 complete, 18 partial, 0 refused), because the partner profiles are deterministic and parallel mode changes the order of calls, not which partners answer.
- In these three runs, parallel mode did not cause extra timeouts or extra breaker transitions compared with stage 2.

## Tests at this commit

`go clean -testcache && make test` on the same workstation at `0c0fd7c`: all eight packages passed. Output: [make-test-parallel.txt](make-test-parallel.txt).

`make smoke` in the same session: passed. Output: [make-smoke-parallel.txt](make-smoke-parallel.txt).

## Workstation confirmation of the per-partner HTTP client series

In the same session, after a default run (`make down && make reproduce` with `PARALLEL_AGGREGATION` unset; the boot log shows `parallel_aggregation=false`), this Prometheus query returned 3 series, one per partner, all with a count above zero (partner-degrading 5, partner-flaky 47, partner-slow 5):

```promql
sum by (server_address, server_port) (http_client_request_duration_seconds_count{job="quotation-api"})
```

The run used commit `6687b33`, which only adds evidence files on top of `0c0fd7c`, so the code is the same. Files: [workstation-confirmation/](workstation-confirmation/). That default run also reproduced the stage 2 numbers: cold baseline p95 2.04 s, load p95 202 ms, 200/200 successes, 774.8 req/s.

Query time window: the loadgen output in [workstation-confirmation/make-down-and-reproduce.txt](workstation-confirmation/make-down-and-reproduce.txt) places the baseline phase from 13:39:52 UTC to 13:40:02 UTC and the load phase from 13:40:02 UTC to 13:40:02 UTC on 2027-01-01. The instant query result in [workstation-confirmation/http-client-series.json](workstation-confirmation/http-client-series.json) carries the evaluation timestamp 1798810823.023, which is 2027-01-01 13:40:23 UTC, after the load phase ended. The check, its PASS criterion and the missing environment snapshot are described in [workstation-confirmation/README.md](workstation-confirmation/README.md).

## Notes on raw files

- `stage3-parallel-r1/commit.txt:2` and `stage3-parallel-r1/effective-config.txt:1` still show the round label `stage3-parallel`. They are raw capture output, written before that folder was renamed from `stage3-parallel` to `stage3-parallel-r1`, and they are kept unchanged.
- The service and breaker logs written by `collect-round.sh` are `*.log` files, which `.gitignore` excludes, so they are not committed. The breaker transition of each run is confirmed by the committed Prometheus counters ([stage3-parallel-r1/prom-instant-circuit_breaker_transitions_total.json](stage3-parallel-r1/prom-instant-circuit_breaker_transitions_total.json), and the same file in r2 and r3).
