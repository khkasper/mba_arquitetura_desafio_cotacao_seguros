# Operations

This note points to the SAD. It does not repeat the alert expressions or the runbook.

## Alerts and runbook

SAD §6.1 defines the three alerts: `PartnerBreakerOpen`, `QuoteAvailabilityBurn`, and `PartnerTimeoutRatioHigh`. SAD §6.2 is the runbook, including what the on-call engineer does not do.

## Disaster recovery

SAD §7 describes the Brazil South active region, the Brazil Southeast pilot light, RTO and RPO, and the open checks: the Brazil Southeast allowlist, the DR partner-egress path, and the WORM plus Object Replication test.

## Configuration

`platform.LoadConfig` reads these variables (`internal/platform/config.go:61-95`, `internal/platform/config.go:179-185`):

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
| `OTEL_SERVICE_NAME` | `quotation-api` |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | `http://localhost:4317` |
| `OTEL_SDK_DISABLED` | unset, telemetry on |

Compose sets `REDIS_ADDR` to `redis:6379` (`docker-compose.yml:49`). The process prints the effective values at startup (`cmd/quotation-api/main.go:67-69`).

## TTL change

SAD §6.3 is the change path: the architecture owner and the operations owner approve it, the Compose environment carries `CACHE_TTL_CEILING`, the container is recreated, and the previous value is the rollback. A ceiling above 300 s is rejected at startup (`internal/platform/config.go:57`, `internal/platform/config.go:86`).
