# Operations

This note points to the SAD. It does not repeat the alert expressions or the runbook.

## Alerts and runbook

[SAD §6.1](sad.md#61-alerts) defines the three alerts: `PartnerBreakerOpen`, `QuoteAvailabilityBurn`, and `PartnerTimeoutRatioHigh`. [SAD §6.2](sad.md#62-runbook-partner-breaker-open) is the runbook, including what the on-call engineer does not do.

## Disaster recovery

[SAD §7](sad.md#7-disaster-recovery) describes the Brazil South active region, the Brazil Southeast pilot light, RTO and RPO, and the open checks: the Brazil Southeast allowlist, the DR partner-egress path, and the WORM plus Object Replication test.

## Configuration

`platform.LoadConfig` reads these variables (`internal/platform/config.go:65-102`, `internal/platform/config.go:202-221`):

| Variable | Default |
|---|---|
| `PORT` | `8080` |
| `PARTNER_ENDPOINTS` | local partner URLs |
| `TENANTS` | `corretora-a,corretora-b` |
| `PARTNER_TIMEOUT` | `2.5s` |
| `BREAKER_FAILURE_THRESHOLD` | `3` |
| `BREAKER_OPEN_DURATION` | `10s` |
| `BREAKER_HALF_OPEN_PROBES` | `3` |
| `CACHE_TTL_CEILING` | `300s` |
| `REDIS_TIMEOUT` | `50ms` |
| `REDIS_ADDR` | `localhost:6379` |
| `PARALLEL_AGGREGATION` | `false` |
| `OTEL_SERVICE_NAME` | `quotation-api` |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | `http://localhost:4317` |
| `OTEL_SDK_DISABLED` | unset, telemetry on |

Compose sets `REDIS_ADDR` to `redis:6379` (`docker-compose.yml:49`). Compose interpolates `PARALLEL_AGGREGATION` from the shell environment and defaults it to false (`docker-compose.yml:50`, `internal/platform/config.go:99`). The process prints the effective values at startup, including `parallel_aggregation` (`cmd/quotation-api/main.go:67-69`). To turn parallel aggregation off, run `PARALLEL_AGGREGATION=false docker compose up -d --no-deps --force-recreate quotation-api` and confirm `parallel_aggregation=false` on the startup line. An ordinary restart does not change the container environment. Stage 3 measured `WithParallel` on in three runs on the target workstation at `0c0fd7c`. Those runs recorded 0 partner timeouts and one `partner-flaky` closed→open transition per run. Whole-run outcomes, over all 210 requests of each run, were 192 complete / 18 partial / 0 refused, the same whole-run counts as stage 2 R1 (`docs/evidencias/after-r1/prom-instant-quotation_responses_total.json:20`, `docs/evidencias/before-after-report.md:69-72`). Under the standard load, load-phase throughput stays within run-to-run variation of stage 2, and load-phase p95 and p99 were 1 to 7 ms above stage 2 in all three runs; three runs are not enough to claim a gain or a loss under load. The §6 alert thresholds stay unchanged (`docs/evidencias/stage3-parallel-report.md:35-37`, `docs/evidencias/stage3-parallel-report.md:57-59`).

## TTL change

[SAD §6.3](sad.md#63-ttl-change-management) is the change path: the architecture owner and the operations owner approve it. Compose does not pass `CACHE_TTL_CEILING` today (`docker-compose.yml:41-50`). The operator must add that variable to the `quotation-api` service environment; `platform.LoadConfig` then reads it (`internal/platform/config.go:65`, `internal/platform/config.go:90`). The container is recreated, and the previous value is the rollback. A ceiling above 300 s is rejected at startup (`internal/platform/config.go:61`, `internal/platform/config.go:90`).

## Moved from README

The process README now keeps only the five items required by the assignment. The notes below were moved here unchanged.

### Measured before and after

Official values are the load phase of the standard load: 200 requests, 50 in flight. Source: [docs/evidencias/before-after-report.md](evidencias/before-after-report.md) lines 36-39 and 77-79, and SAD §5 and §8.

| Metric | Before | After (R1) |
|---|---|---|
| p95 | 8.01 s | 198 ms |
| p99 | 8.03 s | 212 ms |
| HTTP 200 | 120/200 (60%) | 200/200 successful (100%), of which 185 complete and 15 partial |
| Throughput | 8.0 req/s | 799.3 req/s |

The before and the after were measured on the same Mac: Go 1.25.14, Docker CLI on Colima, Docker Compose v5.8.1 ([evidencias/baseline/environment.md](evidencias/baseline/environment.md), [evidencias/environment-after.md](evidencias/environment-after.md)). After a restart of that machine, run `colima start` before `make up`.

The official before/after report is stage 1 × stage 2: the baseline against R1, with resilience on and parallelization off ([evidencias/before-after-report.md](evidencias/before-after-report.md)). Stage 3, the optional parallelization bonus with `WithParallel` on, is complementary evidence in [evidencias/stage3-parallel-report.md](evidencias/stage3-parallel-report.md). Three runs on the target workstation at `0c0fd7c` recorded load-phase p95 205/199/200 ms, load-phase p99 213/216/219 ms, load-phase throughput 815.8/794.7/773.6 req/s, and load-phase HTTP 200 200/200 (`evidencias/stage3-parallel-report.md:33-37`). Whole-run outcomes, over all 210 requests of each run (10 baseline + 200 load), were 192 complete / 18 partial / 0 refused, the same whole-run counts as stage 2 R1 (`evidencias/stage3-parallel-report.md:35-37`, `evidencias/after-r1/prom-instant-quotation_responses_total.json:20`, `evidencias/before-after-report.md:69-73`). The 185 complete and 15 partial in the table above are the stage 2 load phase only. The baseline phase is 10 requests, 5 of them cold, and with 10 samples the loadgen p95 equals the maximum (`cmd/loadgen/report.go:86-94`). That baseline-phase p95 was 1.69/1.68/1.68 s versus 2.05 s in stage 2, about 18% lower (`evidencias/stage3-parallel-report.md:39`, `evidencias/stage3-parallel-report.md:47`, `cmd/loadgen/report.go:86-94`). Under the standard load, load-phase throughput stays within run-to-run variation of stage 2, and load-phase p95 and p99 were 1 to 7 ms above stage 2 in all three runs; three runs are not enough to claim a gain or a loss under load (`evidencias/stage3-parallel-report.md:57`).

### Run details

`make load` runs only when the stack is already up (`Makefile:35-37`). `quotation-api` enables cache and fallback in `cmd/quotation-api/wiring.go:39-48`, called from `cmd/quotation-api/main.go:82`. `WithCache` and `WithFallback` are off unless that boot passes them (`internal/quotation/service.go:63-71`, `internal/quotation/service.go:75-78`). `NewService(partners, quoter)` keeps the base all-or-nothing behavior. Without `WithFallback`, a down partner still returns HTTP 502 with the partner name (`internal/quotation/handler.go:82-88`).

`WithParallel` is implemented and off by default (`internal/quotation/service.go:84-88`, `docs/sad-appendix.md:244`). `LoadConfig` reads `PARALLEL_AGGREGATION` and treats an empty or unset value as false (`internal/platform/config.go:99`). The boot passes `WithParallel` only when that value is true (`cmd/quotation-api/wiring.go:39-48`, `cmd/quotation-api/main.go:82`). Compose defaults it to false (`docker-compose.yml:50`).

For a local process, `PARALLEL_AGGREGATION=true make run`. To return to the serial path:

```bash
PARALLEL_AGGREGATION=false docker compose up -d --no-deps --force-recreate quotation-api
```

Confirm `parallel_aggregation=false` on the startup line. An ordinary `docker compose restart` keeps the container's existing environment.

To reproduce the after measurement:

1. `colima start` if the Colima VM is stopped.
2. `make down && make reproduce`.
3. Compare the load-phase lines with the table above.

### Circuit-breaker evidence

The official circuit-breaker evidence is the declared R2 run, not R1. R1 was `make down && make reproduce` with defaults. It opened the partner-flaky breaker once, but the warm cache hid the partner, so R1 showed no short circuit and no full step (`evidencias/breaker-partner-flaky.md:3-6`, `evidencias/README.md:34-38`). R2 ran 36 s after R1 ended: `docker compose exec -T redis redis-cli FLUSHDB`, then `make load`, with no `make down` in between (`evidencias/README.md:43-49`, `evidencias/after-r1/run-times.txt:2`, `evidencias/after-r2/run-times.txt:1`). R2 artifacts are under [evidencias/after-r2/](evidencias/after-r2/). The chart, queries, and caption are in [evidencias/breaker-partner-flaky.md](evidencias/breaker-partner-flaky.md). Each load artifact names its round: before, R1, or R2. The `make test` output names the command itself.

R2 used the default partner profiles. `make smoke` stayed green (`evidencias/README.md:48`).

### Cache key and degraded contract

The cache key is written in full as:

`quote:v1:{tenant}:{partner}:{sha256(normalized risk)}`

The tenant comes from the `X-Tenant-Id` header, not from the request body. The normalized risk includes `driver.document`, `driver.birth_year`, `vehicle.plate`, `vehicle.model`, `vehicle.year`, `vehicle.value_cents`, and `coverage` (`internal/quotation/request.go:10-26`, `internal/quotation/cachekey.go:51-53`). The default TTL ceiling is 300 s, and that ceiling is the disposal period (`internal/platform/config.go:57`, `internal/platform/config.go:61`). A cached offer is marked with `source: "cache"`, `original_quote_id`, and `queried_at`.

With fallback enabled, one missing partner still returns HTTP 200. The body keeps the offers that arrived and adds a `degraded.missing_partners` list (`internal/quotation/request.go:59-69`, `docs/sad-appendix.md:181-206`). If every partner fails, the response is HTTP 503. A partial HTTP 200 counts as a successful response under the degraded contract.

### Metric details moved from the README

These names are the Prometheus names. The OpenTelemetry instruments use dots and are exported with underscores.

Partner latency query:

```promql
histogram_quantile(0.95, sum by (server_address, server_port, le) (rate(http_client_request_duration_seconds_bucket{job="quotation-api"}[5m])))
```

A short circuit and a cache hit do not enter that histogram, because no partner HTTP call is made. The client-side histogram measures only until the response headers arrive.

Metric attributes are the labels already shown on the Prometheus names above: `partner`, `from`, `to`, `outcome`, `result`, and `operation`.

The confirmation query `sum by (server_address, server_port) (http_client_request_duration_seconds_count{job="quotation-api"})` returned three partners in the baseline (`evidencias/baseline/prometheus-partner-counts.json`). On the target workstation, after a default run, the same query returned 3 series, one per partner, each with a count above zero: partner-degrading 5, partner-flaky 47, partner-slow 5 (`evidencias/stage3-parallel-report.md:67-73`). The R1 export records `partner_requests_total` for all three partners (`evidencias/after-r1/prom-instant-partner_requests_total.json`).

Breaker panels:

```promql
circuit_breaker_state{partner="partner-flaky"}
sum by (partner, from, to) (circuit_breaker_transitions_total{partner="partner-flaky"})
```

### Tests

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

The saved evidence run is [evidencias/make-test.txt](evidencias/make-test.txt).

### Limitations and open items

- Brazil Southeast subscription allowlist is still open.
- The DR partner-egress path is not verified.
- The WORM and Object Replication test is not done.
- `WithCache` and `WithFallback` are off unless `cmd/quotation-api/main.go` enables them.
- `WithParallel` is off unless `PARALLEL_AGGREGATION` is true. Stage 3 is complementary bonus evidence ([evidencias/stage3-parallel-report.md](evidencias/stage3-parallel-report.md)); the official report stays stage 1 × stage 2.
- The breaker lives in the memory of each process.
- The official breaker chart window is about 95 s, not 5 min. That shorter window is an accepted, declared deviation, as in SAD §6 (`evidencias/breaker-partner-flaky.md:32`, `docs/sad-appendix.md:418`).

