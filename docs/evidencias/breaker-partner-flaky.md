# Breaker state over time: partner-flaky (plan #27, plan #39)

Round of origin: **R1 + declared R2**. R1 (`make down && make reproduce`) opened
the partner-flaky breaker once but showed no short circuit and no half-open or
closed transition, because the warm cache kept requests away from partner-flaky.
The declared R2 (`FLUSHDB` on Redis only, then `make load`, without `make down`)
showed the rest of the cycle. See [README.md](README.md#declared-second-round-r2).

## R1 result (plan #39 check)

| Signal | R1 | Source |
|---|---|---|
| `breaker_transition` records | 1: partner-flaky closed→open, calls_sent=47, at 11:57:44.986760018Z | [after-r1/breaker-transitions.txt](after-r1/breaker-transitions.txt):1 |
| `circuit_breaker_transitions_total` | partner-flaky closed→open = 1; no other transition | [after-r1/prom-instant-circuit_breaker_transitions_total.json](after-r1/prom-instant-circuit_breaker_transitions_total.json) |
| `circuit_breaker_state{partner="partner-flaky"}` | 2 (open) at the end | [after-r1/prom-instant-circuit_breaker_state.json](after-r1/prom-instant-circuit_breaker_state.json) |
| Short-circuited traces | 0 | [after-r1/collect-console.txt](after-r1/collect-console.txt):629 |
| Traces with root `cache.result=all_hit` | 163 | [after-r1/collect-console.txt](after-r1/collect-console.txt):630 |
| partner-flaky cache | hit 163, miss 47 | [after-r1/prom-instant-cache_requests_total.json](after-r1/prom-instant-cache_requests_total.json) |

R1 does not show the short-circuited trace or the full step, so the declared R2
was run.

## Breaker state chart (R1 + declared R2)

![Breaker state over time, partner-flaky, R1 and declared R2](after-r2/breaker-state.png)

- Command: `python3 docs/evidencias/scripts/plot-evidence-charts.py docs/evidencias/after-r2`, run while the stack was up, after R2.
- PromQL (left): `circuit_breaker_state{partner="partner-flaky"}` ([after-r2/prom-breaker-state.json](after-r2/prom-breaker-state.json), [after-r2/prom-breaker-state.promql](after-r2/prom-breaker-state.promql))
- PromQL (right): `sum by (partner, from, to) (circuit_breaker_transitions_total{partner="partner-flaky"})` ([after-r2/prom-breaker-transitions.json](after-r2/prom-breaker-transitions.json), [after-r2/prom-breaker-transitions.promql](after-r2/prom-breaker-transitions.promql))
- Support only: `increase(circuit_breaker_transitions_total{partner="partner-flaky"}[5m])` ([after-r2/prom-breaker-transitions-increase.json](after-r2/prom-breaker-transitions-increase.json)) and `changes(circuit_breaker_state{partner="partner-flaky"}[5m])` ([after-r2/prom-breaker-state-changes.json](after-r2/prom-breaker-state-changes.json)).
- Window: 2027-01-01 08:57:26 to 08:59:01 America/Sao_Paulo, step 5 s ([after-r2/charts.txt](after-r2/charts.txt):4). Prometheus at localhost:9090.
- Declared window deviation: the chart covers about 95 s (08:57:26 to 08:59:01), not a 5-minute window. The Prometheus range exports were taken from the R1 start to the R2 end (08:56:26 to 08:59:04), which is the whole breaker activity of both rounds; the charts are rendered from those exports. Prometheus has no volume, and `make down` cleared it after the export, so a wider range cannot be queried again without a new run.
- Caption: the partner-flaky breaker goes closed → open in R1, stays recorded as open, returns to closed in R2 and opens again; half-open lasts less than the 10 s export interval, so it appears through the transitions open→half_open = 1 and half_open→closed = 1, and the order comes from the `from` and `to` labels. Round of origin: R1 + declared R2.

The R1 chart ([after-r1/breaker-state.png](after-r1/breaker-state.png), window
08:57:26 to 08:58:01, [after-r1/charts.txt](after-r1/charts.txt):4) shows only
closed → open.

## Transition log (R1 + declared R2)

[after-r2/breaker-transitions.txt](after-r2/breaker-transitions.txt), from
`docker compose logs --timestamps quotation-api`:

| # | Time (UTC) | Transition | calls_sent | half_open_probes | Round |
|---|---|---|---|---|---|
| 1 | 11:57:44.986760018Z | closed→open | 47 | 0 | R1 |
| 2 | 11:58:40.685048460Z | open→half_open | 47 | 0 | R2 |
| 3 | 11:58:40.846857487Z | half_open→closed | 48 | 1 | R2 |
| 4 | 11:58:46.766797028Z | closed→open | 51 | 0 | R2 |

Cumulative counters after R2: closed→open 2, open→half_open 1,
half_open→closed 1 ([after-r2/prom-instant-circuit_breaker_transitions_total.json](after-r2/prom-instant-circuit_breaker_transitions_total.json)).
Short-circuited traces after R2: 165, and
`partner_requests_total{partner="partner-flaky",outcome="rejected"}` = 165
([after-r2/collect-console.txt](after-r2/collect-console.txt):338,
[after-r2/prom-instant-partner_requests_total.json](after-r2/prom-instant-partner_requests_total.json)).
The log records contain partner, from, to, calls_sent and half_open_probes, and
no personal data.

Half-open admits up to 3 concurrent probes and closes on the first successful
probe (`docs/sad.md:218`, `docs/sad.md:264-265`;
`internal/resilience/breaker.go:114`, `internal/resilience/breaker.go:156-159`;
`cmd/quotation-api/wiring.go:20-21`, `HalfOpenSuccessThreshold: 1`). The
half_open→closed record with `half_open_probes=1` matches this.

## Open duration

From [after-r2/open-durations.txt](after-r2/open-durations.txt) and
[after-r2/open-durations.json](after-r2/open-durations.json):

> Open duration of partner-flaky, from the breaker_transition log timestamps (R1 + declared R2): closed→open at 11:57:44.987Z in R1, open→half_open at 11:58:40.685Z in R2, measured open time 55.698 s. This measured time includes the wait until the next admitted call: half-open is evaluated lazily, on the next request that reaches the breaker, and after R1 the warm cache kept requests away from partner-flaky until Redis was flushed for R2. It is not the configured 10 s BREAKER_OPEN_DURATION. The half-open interval in R2 lasted 0.162 s.

The second opening (11:58:46.766797028Z) was still recorded as open at the end
of the log. In R2, 5.920 s passed from half_open→closed to the next closed→open.

## Files

| File | Content |
|---|---|
| [after-r2/breaker-state.png](after-r2/breaker-state.png) | chart above |
| [after-r1/breaker-state.png](after-r1/breaker-state.png) | R1 chart, closed → open only |
| [after-r2/charts.txt](after-r2/charts.txt), [after-r1/charts.txt](after-r1/charts.txt) | PromQL and windows |
| after-r1/prom-breaker-*.json, after-r2/prom-breaker-*.json | Prometheus range exports with their .promql files |
| [after-r1/breaker-transitions.txt](after-r1/breaker-transitions.txt), [after-r2/breaker-transitions.txt](after-r2/breaker-transitions.txt) | `breaker_transition` records |
| [after-r1/open-durations.json](after-r1/open-durations.json), [after-r2/open-durations.json](after-r2/open-durations.json) | open durations from the log timestamps |

## Note: the second opening and the partner-flaky burst

The second closed→open record of R2 has `calls_sent=51` ([after-r2/breaker-transitions.txt](after-r2/breaker-transitions.txt):4). `calls_sent` counts the calls sent to that partner since the process started, and partner-flaky numbers each call it receives with `X-Partner-Seq` (`cmd/partner-mock/main.go:109`). R1 and R2 ran without `make down` in between, so partner-flaky kept its sequence, and `calls_sent` is aligned with `X-Partner-Seq`. The default partner-flaky profile fails on sequences 49 to 57 ([after-r2/make-smoke.txt](after-r2/make-smoke.txt):31, `docker-compose.yml:165-168`). After the half_open→closed record at `calls_sent=48`, the calls with sequences 49, 50 and 51 are the first three failures of that burst, and the third consecutive failure opens the breaker at `calls_sent=51`.
