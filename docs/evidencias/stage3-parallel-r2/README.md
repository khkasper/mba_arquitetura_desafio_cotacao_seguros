# Evidence

<!-- effective-config:stage3-parallel-r2:start -->

### Effective configuration — stage3-parallel-r2

Source: docker compose logs --no-color --no-log-prefix quotation-api.

~~~text
quotation-api: partner_timeout=2.5s breaker_failure_threshold=3 breaker_open_duration=10s breaker_half_open_probes=3 cache_ttl_ceiling=300s redis_timeout=50ms redis_addr=redis:6379 parallel_aggregation=true
~~~

<!-- effective-config:stage3-parallel-r2:end -->
