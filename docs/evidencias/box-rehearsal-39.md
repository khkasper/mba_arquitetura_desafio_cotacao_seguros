# Box rehearsal for plan #39 (not delivery evidence)

Rehearsal on the team's Linux box, 2027-01-01, about 01:32-01:46 America/Sao_Paulo.
The official evidence is collected on the student's own Mac (assignment line 189).

## Setup

- Compose project `evid39`, with a box-only override (compose.evid39.yml) that
  changes only container names and host ports. Host ports 8080 and 9001-9003
  were already used by other processes on the shared box.
- Default partner profiles and the default load. No ARGS.
- Boot line on both commits: `partner_timeout=2.5s breaker_failure_threshold=3 breaker_open_duration=10s breaker_half_open_probes=3 cache_ttl_ceiling=300s redis_timeout=50ms redis_addr=redis:6379`.

## Current main 3d52e34

Main has the cache, the breaker and the fallback, but not the telemetry of
plan #24: no `breaker_transition` log, no `circuit_breaker_*`,
`partner_requests_total` or `cache_requests_total`. Transitions can only be
inferred from traces and the generic HTTP client metric.

| Round | partner-flaky calls (HTTP client metric, cumulative) | Traces | Observation |
|---|---|---|---|
| R1 `make down && make reproduce` | 47 (29 x 200, 18 x 503) | 210 | partner-flaky stops being called at call 47, the same point where PR #20 logs closed→open |
| R2 `FLUSHDB` + `make load` | 51 (30 x 200, 21 x 503) | 420 | only 4 more calls to partner-flaky, the same pattern as PR #20 in R2 |

Files: main-3d52e34/.

## PR #20 head 1a4a211 (plan #24, telemetry), unmerged

Two passes. The first pass used manual snapshots. The second pass ran the kit
scripts exactly as the runbook says (collect-round.sh, plot-evidence-charts.py).
Both passes agree.

### R1: `make down && make reproduce`

| Signal | Result |
|---|---|
| breaker_transition log | 1 record: partner-flaky closed→open, calls_sent=47 |
| circuit_breaker_transitions_total | partner-flaky closed→open = 1; no other transition |
| circuit_breaker_state{partner="partner-flaky"} | 2 (open) at the end |
| partner_requests_total | partner-flaky success 29, error 18, rejected 0 |
| cache_requests_total | partner-flaky hit 163, miss 47; partner-slow and partner-degrading hit 205, miss 5 each |
| quotation_responses_total | complete 192, partial 18 |
| Jaeger | 210 traces; 0 with a short-circuited span; 163 with root cache.result=all_hit |
| Load phase | p95 200-219 ms, success 200 of 200 |

R1 does not show the short-circuited trace or the full step.

### R2: `FLUSHDB` on Redis only, then `make load`, no `make down`

| Signal | Result |
|---|---|
| breaker_transition log | open→half_open (calls_sent=47), half_open→closed (calls_sent=48, half_open_probes=1), closed→open (calls_sent=51) |
| circuit_breaker_transitions_total (cumulative) | closed→open 2, open→half_open 1, half_open→closed 1 |
| partner_requests_total (cumulative) | partner-flaky rejected 165, success 30, error 21 |
| Jaeger | 420 traces; 165 with a short-circuited resilience.quote span |
| quotation_responses_total (cumulative) | complete 234, partial 186 |

Together, R1 and R2 show closed→open→half_open→closed→open for partner-flaky.

Open duration from the breaker_transition timestamps (docker compose
`--timestamps` prefix): 89.439 s in the first pass and 31.602 s in the kit
trial. It is longer than the configured 10 s because the breaker stays recorded
as open until the next admitted call, and in R1 no call reaches partner-flaky
after it opens. The half-open interval lasted about 157 ms.

### Checks on 1a4a211

- `make smoke`: PASS.
- `go test -count=1 ./...`: all packages ok, no SKIP.
- `go test -race -count=1 ./...`: ok.
- PII check on all collected files: OK.

Files: pr20-1a4a211-first-pass/ and pr20-1a4a211-kit-trial/.

One discarded attempt: in the kit trial's first R2 attempt, the FLUSHDB command
was mistyped and did not run, so `make load` ran on a warm cache. That attempt
is kept in ../pr20-kit-trial2/ and is not used.
