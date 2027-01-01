# Insurance quotation platform

This repository holds the solution architecture document and a Go proof of concept for a multi-tenant insurance quotation API. The PoC adds a per-partner circuit breaker, a per-partner Redis cache, and a fallback that returns a partial HTTP 200 when one partner fails. The original assignment is in [docs/enunciado.md](docs/enunciado.md). The architecture is in [docs/sad.md](docs/sad.md). Operator notes are in [docs/operations.md](docs/operations.md).

## What was protected, and what it cost

The baseline called three partner insurers in sequence, with no timeout, breaker, cache, or fallback. One failing partner failed the whole quote. The PoC protects the broker request with a 2.5 s partner timeout, a breaker that opens after 3 consecutive failures and stays open for 10 s, a cache keyed by tenant and partner, and a fallback that keeps the offers that did arrive. On the standard load, that protection cut load-phase p95 from 8.01 s to 198 ms. The cost is a Redis dependency, a 300 s cache ceiling, and partner calls that are skipped while a breaker is open.

## Documents and evidence

- Assignment: [docs/enunciado.md](docs/enunciado.md)
- SAD: [docs/sad.md](docs/sad.md)
- Evidence index: [docs/evidencias/README.md](docs/evidencias/README.md)
- Official before/after report, stage 1 against stage 2: [docs/evidencias/before-after-report.md](docs/evidencias/before-after-report.md)
- After run R1: [docs/evidencias/after-r1/](docs/evidencias/after-r1/)
- Declared second round R2: [docs/evidencias/after-r2/](docs/evidencias/after-r2/)
- Baseline: [docs/evidencias/baseline/](docs/evidencias/baseline/)
- Operations: [docs/operations.md](docs/operations.md)

The official before/after report is stage 1 × stage 2: the baseline against R1, with resilience on and parallelization off ([docs/evidencias/before-after-report.md](docs/evidencias/before-after-report.md)). Stage 3, the optional parallelization bonus with `WithParallel` on, is complementary evidence in [docs/evidencias/stage3-parallel-report.md](docs/evidencias/stage3-parallel-report.md). Three runs on the target workstation at `0c0fd7c` recorded load-phase p95 205/199/200 ms, load-phase p99 213/216/219 ms, load-phase throughput 815.8/794.7/773.6 req/s, and load-phase HTTP 200 200/200 (`docs/evidencias/stage3-parallel-report.md:33-37`). Whole-run outcomes, over all 210 requests of each run (10 baseline + 200 load), were 192 complete / 18 partial / 0 refused, the same whole-run counts as stage 2 R1 (`docs/evidencias/stage3-parallel-report.md:35-37`, `docs/evidencias/after-r1/prom-instant-quotation_responses_total.json:20`, `docs/evidencias/before-after-report.md:69-72`). The 185 complete and 15 partial in the table below are the stage 2 load phase only. Baseline-phase p95, from 10 requests of which 5 are cold and equal to the maximum, was 1.69/1.68/1.68 s versus 2.05 s in stage 2, about 18% lower (`docs/evidencias/stage3-parallel-report.md:39`, `docs/evidencias/stage3-parallel-report.md:47`, `cmd/loadgen/report.go:86-94`). Under the standard load, load-phase throughput stays within run-to-run variation of stage 2, and load-phase p95 and p99 were 1 to 7 ms above stage 2 in all three runs; three runs are not enough to claim a gain or a loss under load (`docs/evidencias/stage3-parallel-report.md:57`).

## Measured before and after

Official values are the load phase of the standard load: 200 requests, 50 in flight. Source: [docs/evidencias/before-after-report.md](docs/evidencias/before-after-report.md) lines 36-39 and 77-79, and SAD §5 and §8.

| Metric | Before | After (R1) |
|---|---|---|
| p95 | 8.01 s | 198 ms |
| p99 | 8.03 s | 212 ms |
| HTTP 200 | 120/200 (60%) | 200/200 successful (100%), of which 185 complete and 15 partial |
| Throughput | 8.0 req/s | 799.3 req/s |

The before and the after were measured on the same Mac: Go 1.25.14, Docker CLI on Colima, Docker Compose v5.8.1 ([docs/evidencias/baseline/environment.md](docs/evidencias/baseline/environment.md), [docs/evidencias/environment-after.md](docs/evidencias/environment-after.md)). After a restart of that machine, run `colima start` before `make up`.

## How to run

Targets below exist in the [Makefile](Makefile).

```bash
make up          # Makefile:9-11
make smoke       # Makefile:41-43
make test        # Makefile:55-57
make down && make reproduce   # Makefile:13-15 and Makefile:30-33
make load        # Makefile:35-37, only when the stack is already up
```

`make down` removes the Compose volumes (`Makefile:13-15`). `make reproduce` starts Compose with `--wait` and then runs the standard load. `quotation-api` enables cache and fallback in `cmd/quotation-api/wiring.go:39-48`, called from `cmd/quotation-api/main.go:82`. `WithCache` and `WithFallback` are off unless that boot passes them (`internal/quotation/service.go:63-71`, `internal/quotation/service.go:75-78`). `NewService(partners, quoter)` keeps the base all-or-nothing behavior. Without `WithFallback`, a down partner still returns HTTP 502 with the partner name (`internal/quotation/handler.go:82-88`).

`WithParallel` is implemented and off by default (`internal/quotation/service.go:84-88`, `docs/sad.md:637`). `LoadConfig` reads `PARALLEL_AGGREGATION` and treats an empty or unset value as false (`internal/platform/config.go:99`). The boot passes `WithParallel` only when that value is true (`cmd/quotation-api/wiring.go:39-48`, `cmd/quotation-api/main.go:82`). Compose defaults it to false (`docker-compose.yml:50`).

Without parallelization, the official stage 2 path assumes `PARALLEL_AGGREGATION` is not exported as true. Set it false, or run `unset PARALLEL_AGGREGATION`, then:

```bash
make down && PARALLEL_AGGREGATION=false make reproduce
```

Confirm `parallel_aggregation=false` on the startup line (`cmd/quotation-api/main.go:67-69`).

Use this command to run with parallelization. The stage 3 measurement used the same load with `PARALLEL_AGGREGATION` exported (`docs/evidencias/stage3-parallel-report.md:17-24`). `make down` does not need the variable. `make reproduce` starts Compose, and Compose reads `PARALLEL_AGGREGATION` from the shell environment (`docker-compose.yml:50`):

```bash
make down && PARALLEL_AGGREGATION=true make reproduce
```

Confirm `parallel_aggregation=true` on the startup line (`cmd/quotation-api/main.go:67-69`). For a local process, `PARALLEL_AGGREGATION=true make run`. To return to the serial path:

```bash
PARALLEL_AGGREGATION=false docker compose up -d --no-deps --force-recreate quotation-api
```

Confirm `parallel_aggregation=false` on the startup line. An ordinary `docker compose restart` keeps the container's existing environment.

To reproduce the after measurement:

1. `colima start` if the Colima VM is stopped.
2. `make down && make reproduce`.
3. Compare the load-phase lines with the table above.

## Circuit-breaker evidence

The official circuit-breaker evidence is the declared R2 run, not R1. R1 was `make down && make reproduce` with defaults. It opened the partner-flaky breaker once, but the warm cache hid the partner, so R1 showed no short circuit and no full step (`docs/evidencias/breaker-partner-flaky.md:3-6`, `docs/evidencias/README.md:34-38`). R2 ran 36 s after R1 ended: `docker compose exec -T redis redis-cli FLUSHDB`, then `make load`, with no `make down` in between (`docs/evidencias/README.md:43-49`, `docs/evidencias/after-r1/run-times.txt:2`, `docs/evidencias/after-r2/run-times.txt:1`). R2 artifacts are under [docs/evidencias/after-r2/](docs/evidencias/after-r2/). The chart, queries, and caption are in [docs/evidencias/breaker-partner-flaky.md](docs/evidencias/breaker-partner-flaky.md). Each load artifact names its round: before, R1, or R2. The `make test` output names the command itself.

R2 used the default partner profiles. `make smoke` stayed green (`docs/evidencias/README.md:48`).

## Cache key and degraded contract

The cache key is written in full as:

`quote:v1:{tenant}:{partner}:{sha256(normalized risk)}`

The tenant comes from the `X-Tenant-Id` header, not from the request body. The normalized risk includes `driver.document`, `driver.birth_year`, `vehicle.plate`, `vehicle.model`, `vehicle.year`, `vehicle.value_cents`, and `coverage` (`internal/quotation/request.go:10-26`, `internal/quotation/cachekey.go:51-53`). The default TTL ceiling is 300 s, and that ceiling is the disposal period (`internal/platform/config.go:57`, `internal/platform/config.go:61`). A cached offer is marked with `source: "cache"`, `original_quote_id`, and `queried_at`.

With fallback enabled, one missing partner still returns HTTP 200. The body keeps the offers that arrived and adds a `degraded.missing_partners` list (`internal/quotation/request.go:59-69`, `docs/sad.md:473-493`). If every partner fails, the response is HTTP 503. A partial HTTP 200 counts as a successful response under the degraded contract.

## Metrics

These names are the Prometheus names. The OpenTelemetry instruments use dots and are exported with underscores.

| Prometheus name | Code |
|---|---|
| `circuit_breaker_state{partner}` | `internal/resilience/metrics.go:119` (`circuit_breaker.state`) |
| `circuit_breaker_transitions_total{partner,from,to}` | `internal/resilience/metrics.go:51`, `internal/resilience/metrics.go:81` |
| `partner_requests_total{partner,outcome}` | `internal/resilience/metrics.go:48`, `internal/resilience/metrics.go:55` |
| `cache_requests_total{partner,result}` | `internal/resilience/metrics.go:49`, `internal/resilience/metrics.go:64` |
| `cache_errors_total{operation}` | `internal/resilience/metrics.go:50`, `internal/resilience/metrics.go:73` |
| `quotation_responses_total{outcome}` | `internal/quotation/telemetry.go:37`, `internal/quotation/telemetry.go:42` |
| `http_client_request_duration_seconds` | base client histogram, grouped by `server_address, server_port` |

Partner latency query:

```promql
histogram_quantile(0.95, sum by (server_address, server_port, le) (rate(http_client_request_duration_seconds_bucket{job="quotation-api"}[5m])))
```

A short circuit and a cache hit do not enter that histogram, because no partner HTTP call is made. The client-side histogram measures only until the response headers arrive.

Metric attributes are the labels already shown on the Prometheus names above: `partner`, `from`, `to`, `outcome`, `result`, and `operation`.

Trace attributes created by the code use the meanings in SAD §6 (`docs/sad.md:357-366`).

Partner span `resilience.quote`:

| Attribute | Meaning | Code |
|---|---|---|
| `partner` | Partner name for that internal span | `internal/resilience/span.go:22` |
| `circuit_breaker.state` | `closed`, `open`, or `half_open`. On the admission that ends the open period, the value is `half_open` | `internal/resilience/span.go:37` |
| `circuit_breaker.short_circuited` | Boolean. `true` when the breaker rejected the call and the partner was not contacted | `internal/resilience/span.go:41` |
| `cache.result` | `hit`, `miss`, or `skipped` for that partner lookup | `internal/resilience/span.go:45` |
| `partner.outcome` | `success`, `error`, `timeout`, `rejected`, or `canceled`. Absent on a cache hit | `internal/resilience/span.go:49` |

Root quotation span:

| Attribute | Meaning | Code |
|---|---|---|
| `cache.result` | Aggregate over the partners: `all_hit` only when every partner was a cache hit, `partial` when some but not all were hits, `none` when there were no hits, including skipped lookups | `internal/quotation/telemetry.go:70` |
| `cache.hits` | Integer count of cache hits for the request | `internal/quotation/telemetry.go:71` |
| `cache.skipped` | `true` when cache is not enabled, or when the tenant or a partner name is rejected for the cache key. In those cases root `cache.result` is `none` | `internal/quotation/telemetry.go:72` |
| `circuit_breaker.short_circuited_count` | Integer count of partners short-circuited on the request | `internal/quotation/telemetry.go:73` |
| `quotation.outcome` | `complete`, `partial`, or `refused`. Omitted when the client cancels, when the parent deadline expires, and when a partner fails with fallback off (`docs/sad.md:363`) | `internal/quotation/telemetry.go:76` |
| `tenant_id` | Broker tenant. Allowed on the span; omitted when the tenant is empty | `internal/quotation/telemetry.go:79` |

The confirmation query `sum by (server_address, server_port) (http_client_request_duration_seconds_count{job="quotation-api"})` returned three partners in the baseline (`docs/evidencias/baseline/prometheus-partner-counts.json`). On the target workstation, after a default run, the same query returned 3 series, one per partner, each with a count above zero: partner-degrading 5, partner-flaky 47, partner-slow 5 (`docs/evidencias/stage3-parallel-report.md:67-69`). The R1 export records `partner_requests_total` for all three partners (`docs/evidencias/after-r1/prom-instant-partner_requests_total.json`).

Breaker panels:

```promql
circuit_breaker_state{partner="partner-flaky"}
sum by (partner, from, to) (circuit_breaker_transitions_total{partner="partner-flaky"})
```

## Implemented and proposed

Implemented in the PoC: partner timeout, circuit breaker, Redis cache, fallback, configuration, the metrics above, and `WithParallel` (off by default).

Still a proposal in the SAD: Azure hosting, the WORM audit store, and disaster recovery.

## Tests

The tests that came with the repository stay in place, including `TestOnePartnerDownBringsDownTheWholeRequest`, `TestQuotesResponds502WithTheNameOfThePartnerThatWentDown`, and `TestQuoteAggregatesTheThreePartnersSortedByPremium`. No test uses `t.Skip`. `make test` on this branch printed:

```
go test ./...
ok  	github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/cmd/loadgen	1.753s
ok  	github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/cmd/partner-mock	0.122s
ok  	github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/cmd/quotation-api	0.010s
ok  	github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/cache	0.003s
ok  	github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/partner	0.213s
ok  	github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/platform	0.006s
ok  	github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/quotation	0.130s
ok  	github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/resilience	0.009s
```

The saved evidence run is [docs/evidencias/make-test.txt](docs/evidencias/make-test.txt).

## Limitations and open items

- Brazil Southeast subscription allowlist is still open.
- The DR partner-egress path is not verified.
- The WORM and Object Replication test is not done.
- `WithCache` and `WithFallback` are off unless `cmd/quotation-api/main.go` enables them.
- `WithParallel` is off unless `PARALLEL_AGGREGATION` is true. Stage 3 is complementary bonus evidence ([docs/evidencias/stage3-parallel-report.md](docs/evidencias/stage3-parallel-report.md)); the official report stays stage 1 × stage 2.
- The breaker lives in the memory of each process.
- The official breaker chart window is about 95 s, not 5 min. That shorter window is an accepted, declared deviation, as in SAD §6 (`docs/evidencias/breaker-partner-flaky.md:32`, `docs/sad.md:707`).

## What would be done differently

Parallel aggregation would be measured only after the sequential evidence, and only with its own report. The DR egress path and the WORM replication test would be checked before treating the production proposal as ready.
