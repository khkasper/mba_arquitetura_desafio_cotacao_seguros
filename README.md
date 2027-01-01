# Insurance quotation platform

The architecture is in [docs/sad.md](docs/sad.md). Supporting tables and derivations are in [docs/sad-appendix.md](docs/sad-appendix.md). Evidence is in [docs/evidencias/README.md](docs/evidencias/README.md). The official before/after report is [docs/evidencias/before-after-report.md](docs/evidencias/before-after-report.md). Operator notes are in [docs/operations.md](docs/operations.md). The original assignment is in [docs/enunciado.md](docs/enunciado.md).

The baseline called three partner insurers in sequence, with no timeout, breaker, cache, or fallback, so one failing partner failed the whole quote. The PoC protects the broker request with a 2.5 s partner timeout, a per-partner breaker, a Redis cache keyed by tenant and partner, and a fallback that keeps the offers that did arrive. On the standard load, load-phase p95 fell from 8.01 s to 198 ms. The cost is a Redis dependency, a 300 s cache ceiling, and partner calls skipped while a breaker is open.

## How to bring the environment up and reproduce

Docker Compose v2.20.2 or newer is required because `quotation-api` uses `depends_on` with `required: false` for Redis (`docker-compose.yml:58-60`). Go 1.25 is required for `make test`, `make smoke`, `make build`, and `make run`.

```bash
make up
make smoke
make test
make down && make reproduce
```

`make down` removes the Compose volumes. `make reproduce` starts the stack and runs the standard load: 10 serial baseline requests, then 200 requests with 50 in flight. The official measurement leaves parallel aggregation off. `REDIS_ADDR` must be `host:port`. A hostname may use letters, digits, dots, and hyphens; an IPv6 address must be in brackets; a leading or trailing space, an underscore in the hostname, or a port outside 1–65535 is rejected at startup (`internal/platform/config.go:148-168`, `internal/platform/config.go:175-187`). Compose sets `REDIS_ADDR` to `redis:6379` (`docker-compose.yml:49`).

The official serial path assumes `PARALLEL_AGGREGATION` is not exported as true:

```bash
make down && PARALLEL_AGGREGATION=false make reproduce
```

Confirm `parallel_aggregation=false` on the startup line (`cmd/quotation-api/main.go:67-69`). To run with parallel aggregation:

```bash
make down && PARALLEL_AGGREGATION=true make reproduce
```

Confirm `parallel_aggregation=true`. Further run notes are in [docs/operations.md](docs/operations.md).

## What was implemented, and what remains a proposal

Implemented in the PoC: the 2.5 s partner timeout, the per-partner circuit breaker, the Redis cache, the partial-response fallback, configuration loading, the business metrics below, and optional parallel aggregation (`WithParallel`, off by default). The cache key is `quote:v1:{tenant}:{partner}:{sha256(normalized risk)}`. The tenant comes from `X-Tenant-Id`.

Still a proposal in the SAD: Azure hosting, the WORM audit store, and disaster recovery.

## Metric and attribute names

Prometheus names:

| Prometheus name | Code |
|---|---|
| `circuit_breaker_state{partner}` | `internal/resilience/metrics.go:119` |
| `circuit_breaker_transitions_total{partner,from,to}` | `internal/resilience/metrics.go:51`, `internal/resilience/metrics.go:81` |
| `partner_requests_total{partner,outcome}` | `internal/resilience/metrics.go:48`, `internal/resilience/metrics.go:55` |
| `cache_requests_total{partner,result}` | `internal/resilience/metrics.go:49`, `internal/resilience/metrics.go:64` |
| `cache_errors_total{operation}` | `internal/resilience/metrics.go:50`, `internal/resilience/metrics.go:73` |
| `quotation_responses_total{outcome}` | `internal/quotation/telemetry.go:37`, `internal/quotation/telemetry.go:42` |
| `http_client_request_duration_seconds` | base client histogram, grouped by `server_address, server_port` |

Trace attributes use the meanings in SAD §4.3. Partner span `resilience.quote`: `partner`, `circuit_breaker.state`, `circuit_breaker.short_circuited`, `cache.result`, `partner.outcome` (`internal/resilience/span.go:22-49`). Root quotation span: `cache.result`, `cache.hits`, `cache.skipped`, `circuit_breaker.short_circuited_count`, `quotation.outcome`, `tenant_id` (`internal/quotation/telemetry.go:70-79`).

## What would be done differently

Parallel aggregation would be measured only after the sequential evidence, and only with its own report. The DR egress path and the WORM replication test would be checked before treating the production proposal as ready.
