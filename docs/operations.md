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
