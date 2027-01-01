# Stage 3 evidence, run r1 (parallel aggregation on)

<!-- effective-config:stage3-parallel-r1:start -->

### Effective configuration — stage3-parallel-r1

Source: docker compose logs --no-color --no-log-prefix quotation-api.

~~~text
quotation-api: partner_timeout=2.5s breaker_failure_threshold=3 breaker_open_duration=10s breaker_half_open_probes=3 cache_ttl_ceiling=300s redis_timeout=50ms redis_addr=redis:6379 parallel_aggregation=true
~~~

<!-- effective-config:stage3-parallel-r1:end -->

Loadgen time window on 2027-01-01, from [make-down-and-reproduce.txt](make-down-and-reproduce.txt): baseline phase 13:22:34 UTC to 13:22:42 UTC, load phase 13:22:42 UTC to 13:22:42 UTC. Results and method: [stage3-parallel-report.md](../stage3-parallel-report.md).
