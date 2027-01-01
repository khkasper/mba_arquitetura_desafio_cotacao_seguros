# SAD appendix

## DR partner egress premise

<a id="dr-egress"></a>

- **DR partner egress premise.** **ASSUMPTION.** During a full-region failover the cache is cold, so partner calls run at the uncached rate of 360,000 calls per day (§8.1). Over the ≤ 4 h RTO (§7.2) that is 360,000 × 4 / 24 = **60,000 partner calls**. The partner request is `quotation.PartnerRequest`, which carries the broker field and the risk (`internal/quotation/cachekey.go:13-16`), and `internal/partner/client.go:69` marshals that body. Using broker `corretora-a` and the assignment sample risk (`docs/enunciado.md:652-654`), the marshaled body is **188 bytes**. The partner response uses the quote fields in `internal/partner/client.go:19-25`; with the premiums in `docs/evidencias/baseline/post-quotes-check.txt:5` and the mock `quote_id` form (`cmd/partner-mock/behavior.go:92`), the largest response is **168 bytes** for `partner-degrading`. Request plus response is 356 bytes, and 60,000 × 356 = 21,360,000 bytes = **0.02136 GB** (1 GB = 1,000,000,000 bytes, matching the pricing page's 1 TB = 1,000 GB). Azure internet egress from South America, and Brazil South is the Zone 3 region named on that page, is free for the first 100 GB/month and then USD 0.181/GB for the next 10 TB on the Microsoft global network, or USD 0.12/GB on the transit-ISP route ([bandwidth pricing](https://azure.microsoft.com/en-us/pricing/details/bandwidth/), consulted 2027-01-01). The page does not name Brazil Southeast, so using the Brazil South South-America rate for the DR region is part of this **ASSUMPTION**. If the free 100 GB remains, the failover egress price is **USD 0.00**. If that free tier is already consumed, the price is 0.02136 × 0.181 = **USD 0.0039**, or 0.02136 × 0.12 = **USD 0.0026** on the transit-ISP route. The premise range is therefore **USD 0.00–0.0039** per failover. This section prices only internet bandwidth. Azure Firewall or NAT, Load Balancer, and public IP costs in the DR region during failover remain open, unpriced items. Verification of the DR egress path itself remains open (§7.1). Real production inter-zone traffic volumes are not yet metered.

Supporting tables, examples, and derivations moved out of [docs/sad.md](sad.md). The SAD keeps the decision, the threshold, and the open item, and links here.

## Circuit breaker: code mapping, states, and telemetry

<a id="breaker-code-and-telemetry"></a>

#### Parameter Mapping to Code

| SAD Parameter | Source | Default Value |
|---|---|---|
| Open threshold | `platform.Config.BreakerFailureThreshold` (`BREAKER_FAILURE_THRESHOLD`), copied into `BreakerConfig.FailureThreshold` | `3` |
| Open duration | `platform.Config.BreakerOpenDuration` (`BREAKER_OPEN_DURATION`), copied into `BreakerConfig.OpenTimeout` | `10 * time.Second` |
| Half-open probes | `platform.Config.BreakerHalfOpenProbes` (`BREAKER_HALF_OPEN_PROBES`), copied into `BreakerConfig.HalfOpenMaxProbes` | `3` |
| Close criterion | `BreakerConfig.HalfOpenSuccessThreshold` (frozen; not an environment variable) | `1` |
| Partner HTTP timeout | `platform.Config.PartnerTimeout` (`PARTNER_TIMEOUT`), passed to `partner.NewClient` as `http.Client.Timeout` | `2500 * time.Millisecond` |
| Cache TTL ceiling | `platform.Config.CacheTTLCeiling` (`CACHE_TTL_CEILING`), loaded and validated by `LoadConfig` and passed from `cmd/quotation-api/main.go` to `resilience.NewCachedQuoter(...)`. The constructor also returns an error if the ceiling is ≤ 0 or > 300 s. `quotation.WithCache` only receives the wrapper function. | `300 * time.Second` |
| Redis timeout | `platform.Config.RedisTimeout` (`REDIS_TIMEOUT`) | `50 * time.Millisecond` |
| Redis address | `platform.Config.RedisAddr` (`REDIS_ADDR`) | `localhost:6379` |
| Clock | `BreakerConfig.Now func() time.Time` | `time.Now` |

#### Three States and Outcome Classification

1. **Closed (`0`):** Calls pass through to the partner client. Consecutive failures increment the failure counter; any success resets it to 0. Reaching 3 consecutive failures transitions to **Open**.
2. **Half-Open (`1`):** Admits up to **3 concurrent probes**; further calls are rejected (short-circuited). The first successful probe closes the breaker, and any probe failure reopens it. A canceled half-open probe is neutral: it releases its probe slot and counts as neither success nor failure.
3. **Open (`2`):** **The partner is NOT called** — no HTTP connection is opened. Calls return `partner.ErrCircuitOpen` (`internal/partner/client.go:16-17`; `resilience.ErrCircuitOpen` is an alias, `internal/resilience/quoter.go:18`) immediately (short-circuit) and increment `partner_requests_total{partner, outcome="rejected"}`. After 10 s elapse, the next incoming request transitions the breaker to **Half-Open**.

| Call Outcome | Counts as |
|---|---|
| HTTP 5xx from partner | **Failure** |
| `http.Client.Timeout` fires while the parent context is still alive (`errors.As` finds a timeout) | **Failure** (timeout) |
| Network / connection error | **Failure** |
| Unreadable / malformed response body | **Failure** |
| Parent context canceled or deadline exceeded, and the call returned an error | **Neither success nor failure** for the breaker (not counted). `partner.outcome=canceled` and `partner_requests_total{outcome="canceled"}`. If headers were not written to the connection, the request is not sent and `calls_sent` is not incremented. |
| HTTP 200 with valid quote | **Success** (resets failure count / closes half-open), even if the parent context is done at the same moment |
| Short-circuit while open, or a half-open call beyond the 3 probes | **Not a call** (does not alter failure count) |
| Canceled half-open probe | **Neutral**: releases the probe slot; neither success nor failure. A probe whose request headers were not written does not count in `half_open_probes`. |

**Design decision — partner error wrapping.** `partner.Error` carries field `Err error` and `Unwrap` (`internal/partner/client.go:104-117`). The `c.http.Do` error is stored in `Err` (`internal/partner/client.go:81-82`), and the response body read or JSON decode error is stored in `Err` (`internal/partner/client.go:96-97`), so `errors.As` can see a `net.Error`. With `http.Client.Timeout`, a timeout while reading the body surfaces from the body reader or decoder as an error whose chain satisfies `net.Error` with `Timeout()==true`. Wrapping that error keeps it visible to `errors.As`, so the decorator classifies it as `timeout`. `Error()` output is unchanged, so the HTTP 502 message and the existing tests stay identical.

**Design decision — client constructor and timeout.** `WithTimeout(d time.Duration)` sets `http.Client.Timeout` (`internal/partner/client.go:46-53`). `NewClient(opts ...ClientOption)` applies those options (`internal/partner/client.go:55-63`). With no option, the default is the constant 2.5 s (`internal/partner/client.go:37-38`), equal to the frozen value, so `docs/enunciado.md:322` holds even when `main` is not the caller. Existing tests still call `NewClient()` with no option (`internal/partner/client_test.go:35`, `:63`, `:83`, and `:97`). `cmd/quotation-api/main.go` passes `cfg.PartnerTimeout` (`cmd/quotation-api/main.go:75`). Existing tests use fast servers, and `TestQuoteHonoursCancellation` cancels through the context (`internal/partner/client_test.go:88-100`), so the default timeout does not affect them. This timeout is the one deliberate behavior change on the base path required by `docs/enunciado.md:322`. Besides `WithTimeout`, `internal/partner/client.go` adds field `Err` and `Unwrap` on `partner.Error` (`internal/partner/client.go:104-117`). The `Quoter` interface does not change (`internal/quotation/service.go:20-22`).

**Design decision — timeout classification.** The decorator classifies in this order: (1) if the call returned an error and the parent `ctx.Err() != nil`, the outcome is `canceled` and the breaker does not count it; (2) else if `errors.As(err, &netErr) && netErr.Timeout()`, the outcome is `timeout` and counts as a failure. A timeout returned by `c.http.Do` is a `*url.Error` with `Timeout()==true`. With `http.Client.Timeout`, a timeout while reading the body surfaces from the body reader or decoder as an error whose chain satisfies `net.Error` with `Timeout()==true`; (3) any other error or HTTP 5xx is `error` and counts as a failure. A call that succeeded is `success` even if the parent context is canceled at the same moment. A call is sent only when request headers are written to the connection. A dial failure is not sent and is not counted in `calls_sent`. A cancel or deadline before that write is `canceled`, not sent, and not counted in `calls_sent`. A half-open probe whose headers were not written does not count in `half_open_probes` and releases its probe slot.

**Design decision — calls_sent instrumentation.** The resilience decorator attaches `httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{WroteHeaders: ...})` to the per-call context and increments `calls_sent` exactly once per call (`sync.Once`) when request headers are written. That write is the definition of sent. Dial failures and cancels before the write are not counted, which also closes the cancel-after-increment race. Besides `WithTimeout`, `internal/partner/client.go` adds field `Err` and `Unwrap` on `partner.Error` (`internal/partner/client.go:104-117`). The `Quoter` interface does not change (`internal/quotation/service.go:20-22`). The trace composes with otelhttp because `httptrace.WithClientTrace` runs the new hooks in addition to any hooks already registered on the context. **Design decision:** `WroteHeaders` can fire more than once per call, on redirects or on a transport retry of an idempotent request. The partner call is a POST (`internal/partner/client.go:74`). The transport may resend a request if no bytes reached the wire; `sync.Once` keeps a single count. **Design decision:** hook callbacks can run concurrently with the request or after it returns. A hook that fires after the call has returned must not count against already-finalized state. The sent flag is set atomically and the probe is bound to the breaker generation, the half-open period, in which it was admitted, so it is never counted in the wrong generation and its slot is released exactly once. If the hook never fires, the probe does not count in `half_open_probes` and its slot is released once, when the call returns. `calls_sent` and `half_open_probes` are atomic or guarded by the breaker lock, and tests run with `go test -race`. **Design decision:** a dial failure or a timeout before headers are written does not increment `calls_sent` or `half_open_probes`, but the outcome is still `error` or `timeout` and counts as a breaker failure.

**Design decision — breaker concurrency.** Breaker state is guarded by a mutex with a generation counter (`internal/resilience/breaker.go:33-44`). A result that comes back from a previous generation, because the state changed while the call was in flight, is ignored (`internal/resilience/breaker.go:143-145`).

**Design decision — panic in the wrapped quoter.** If the wrapped quoter panics, the breaker records a failure (outcome `error`), releases a half-open slot exactly once, and re-panics (`internal/resilience/quoter.go:107-111`).

**Design decision — effective state and the gauge.** `State()` reports the effective state: after the open timeout elapses it already reports `half_open`, before the recorded transition, which happens on the next admission under the mutex (`internal/resilience/breaker.go:65-72`, `internal/resilience/breaker.go:105-107`). The `circuit_breaker_state` gauge publishes the recorded state, not the effective `State()`, so the gauge and `circuit_breaker_transitions_total` stay consistent. The recorded state can stay `open` after the open timeout until the next admission. Cache hits never reach the breaker, so with a warm cache that recorded `open` can last indefinitely. The `breaker_transition` slog log is implemented: `wireResilienceTelemetry` sets `OnTransition` to increment `circuit_breaker_transitions_total` (`cmd/quotation-api/wiring.go:25-27`), and `internal/resilience` writes the INFO record (`internal/resilience/breaker.go:128-132`, `internal/resilience/breaker.go:179-183`, `internal/resilience/log.go:13-27`). Open-duration evidence depends on that log. An open period starts at `closed`→`open` or `half_open`→`open` and ends at the following `open`→`half_open`. The duration is the end timestamp minus the start timestamp. `circuit_breaker_transitions_total` only proves that those transitions occurred, because its resolution is the 10 s export interval. The gauge alone is not the duration source. The gauge is implemented and publishes the recorded state (`internal/resilience/metrics.go:102-147`, `internal/resilience/breaker.go:74-80`).

#### Alternatives Discarded and Negative Consequences

- **Discarded — decorator-held `context.WithTimeout`:** The earlier design put the partner deadline in the resilience decorator. The `http.Client.Timeout` design in `internal/partner/client.go` supersedes that design (`docs/enunciado.md:322`).
- **Discarded — P1 (≥ 50% failures in a 10-call window):** Validated in pre-gate feasibility testing; under the default load with caching enabled, P1 did not reliably complete the full open → half-open → closed cycle within a single run and was more sensitive to concurrency ordering than P3.
- **Review plan only — P2 (2 consecutive failures):** Retained solely as a documented fallback review plan if P3 fails to open under real measurement; not used in the PoC.
- **Discarded — `sony/gobreaker`:** Mature library, but adds an external dependency and makes exact half-open probe capping and injectable-clock deterministic testing less direct than a ~120-line in-house state machine.
- **Negative consequences accepted:** (a) While open for 10 s, a partner that recovers after 2 s remains bypassed for up to 8 s, slightly increasing partial responses; (b) per-process state means each replica learns independently in production (§4.9); (c) a 2.5 s timeout cuts slow-but-eventually-valid responses from `partner-degrading` under heavy saturation.

#### Observability Contract for Breaker and Partners

#### Telemetry names (frozen)

All business metrics are OpenTelemetry instruments. Prometheus exposition appends the suffixes shown in parentheses. These names are frozen for the PoC and are the names used in this SAD, including PromQL.

**Design decision — no instrument unit.** Instruments are created without a unit. A unitless counter named `circuit_breaker.transitions` is exported as `circuit_breaker_transitions_total`, with no duplicated `_total`. A gauge with unit `"1"` would become `_ratio`, which is why no unit is set. The same no-unit rule applies to the other instruments in this table.

| OTel instrument | Prometheus name | Kind | Attributes and values |
|---|---|---|---|
| `circuit_breaker.state` | `circuit_breaker_state` | Gauge | `partner`. Values: `0` closed, `1` half-open, `2` open. **Design decision:** the gauge publishes the recorded state, not the effective `State()` (`internal/resilience/breaker.go:65-72`). The recorded state can stay `open` after the open timeout until the next admission. Cache hits never reach the breaker, so with a warm cache that recorded `open` can last indefinitely. The `breaker_transition` slog log is implemented: `wireResilienceTelemetry` sets `OnTransition` to increment `circuit_breaker_transitions_total` (`cmd/quotation-api/wiring.go:25-27`), and `internal/resilience` writes the INFO record (`internal/resilience/breaker.go:128-132`, `internal/resilience/breaker.go:179-183`, `internal/resilience/log.go:13-27`). Open-duration evidence depends on that log. An open period starts at `closed`→`open` or `half_open`→`open` and ends at the following `open`→`half_open`. The duration is the end timestamp minus the start timestamp. `circuit_breaker_transitions_total` only proves that those transitions occurred, because its resolution is the 10 s export interval. The gauge alone is not the duration source. |
| `circuit_breaker.transitions` | `circuit_breaker_transitions_total` | Counter | `partner`, `from`, `to`. State values on `from` and `to`: `closed`, `open`, `half_open`. |
| `partner.requests` | `partner_requests_total` | Counter | `partner`, `outcome` in `{success, error, timeout, rejected, canceled}`. **Design decision:** per-partner count of breaker admission outcomes (`success`, `error`, `timeout`, `rejected`, `canceled`); cache hits are not counted. |
| `cache.requests` | `cache_requests_total` | Counter | `partner`, `result` in `{hit, miss}`. |
| `cache.errors` | `cache_errors_total` | Counter | `operation` in `{get, set}`. |
| `quotation.responses` | `quotation_responses_total` | Counter | `outcome` in `{complete, partial, refused}`. **Design decision:** no `degraded` label, because `partial` already means a degraded response. There is no `stale` outcome, because expired quotes are never served. Short-circuits are counted by `partner_requests_total{outcome="rejected"}`, not by a separate rejected counter. |

Partner latency reuses the existing histogram `http_client_request_duration_seconds`, grouped by `server_address, server_port`. That pair is what separates the three partners when the API runs with `make run` (`localhost:9001`, `localhost:9002`, `localhost:9003`); grouping by `server_address` alone collapses them (`docs/evidencias/baseline/README.md:110-116`). On the target workstation, after a default run, `sum by (server_address, server_port) (http_client_request_duration_seconds_count{job="quotation-api"})` returned 3 series, one per partner, each with a count above zero (`docs/evidencias/stage3-parallel-report.md:67-73`). That reuse is declared here.

`http_client_request_duration_seconds` is client-side and records each HTTP attempt to a partner. The base client sends that attempt through the instrumented transport (`internal/partner/client.go:58`, `internal/partner/client.go:80`; `internal/platform/telemetry.go:94-95`). A call that is short-circuited by the breaker, or served from cache, never reaches `http.Do`, so it does not enter this histogram. Histogram buckets at 1 s, 2.5 s, and 5 s make the `partner-slow` p95 an interpolated value. The client duration metric measures until response headers arrive.

Trace attributes (**design decision**):
- Server root span, because the per-partner `cache.result` alone cannot describe a request:
  - `cache.result` = `all_hit` | `partial` | `none`, aggregated over the 3 partners. **Design decision:** `all_hit` only when `cache.hits=3`; `none` when `cache.hits=0` (including skipped lookups, for example an empty tenant); `partial` when `cache.hits` is 1 or 2.
  - `cache.hits` (integer 0–3)
  - `cache.skipped=true|false` (**design decision:** root `cache.skipped` is `true` when `WithCache` is not enabled, or when `quotation.CacheKeyAllowed` rejects the tenant or a partner name (`internal/quotation/service.go:103`, `internal/quotation/service.go:225-238`). `CacheKeyAllowed` skips the cache when the tenant is empty, the partner name is empty, or either value contains `:` (`internal/quotation/cachekey.go:37-42`). The cache decorator also skips the lookup when `quotation.CacheIdentity` does not recognize the request type (`internal/resilience/cache.go:110-112`, `internal/quotation/cachekey.go:20-31`); that skip sets per-partner `cache.result=skipped`. `Service.Quote` always passes a `PartnerRequest` (`internal/quotation/service.go:102`), so the HTTP path is a recognized type. In the root skipped cases, root `cache.result=none`.)
  - `circuit_breaker.short_circuited_count` (integer 0–3)
  - `quotation.outcome` = `complete` | `partial` | `refused`. The attribute is omitted when the client cancels, when the parent deadline expires, and when a partner fails with fallback off: `Service.Quote` calls `annotateRootSpan` with an empty outcome, and the span setter writes `quotation.outcome` only when the outcome is non-empty (`internal/quotation/service.go:185-187`, `internal/quotation/telemetry.go:75-77`; `internal/quotation/root_span_test.go:69-93`).
- "Served entirely from cache" means root `cache.result=all_hit` and no CLIENT span whose `server.address` is a partner host. A partly short-circuited request is `partial`, never `all_hit`.
- Internal span `resilience.quote` (child: the partner HTTP client span): `partner`, `circuit_breaker.state` (`closed|open|half_open`; on the admission that ends the open period, the value is `half_open`), `circuit_breaker.short_circuited` (boolean), `cache.result=hit|miss|skipped`, `partner.outcome` (`success|error|timeout|rejected|canceled`, absent on a cache hit).
- `tenant_id` is a root quotation span attribute the code sets. It is omitted when the tenant is empty (`internal/quotation/telemetry.go:78-79`).

**Design decision — cache hit accounting.** A cache hit does not call the partner. `partner_requests_total` is not incremented. The hit is counted in `cache_requests_total{result="hit"}`. On `resilience.quote`, `cache.result=hit` and `partner.outcome` is absent.

**Implemented — breaker transition log.** `wireResilienceTelemetry` sets the breaker's `OnTransition` hook (`cmd/quotation-api/wiring.go:25-27`, `internal/resilience/breaker.go:27`). Each transition writes one structured record at level INFO, using `log/slog` only inside `internal/resilience` (`internal/resilience/log.go:13-27`). The hook increments `circuit_breaker_transitions_total` (`internal/resilience/metrics.go:81-89`). Open-duration evidence uses this log. The rest of the repository keeps the standard `log` package; generic telemetry is not rewritten. `msg="breaker_transition"`, fields `partner`, `from`, `to` (`closed|open|half_open`), `calls_sent`, and `half_open_probes`. When the context has an active span, the record also includes `trace_id` and `span_id`; otherwise those fields are omitted. `calls_sent` is the per-partner monotonic counter of calls actually sent to that partner since process start: admitted by the breaker, excluding cache hits and short-circuits. It is incremented exactly once, when request headers are written to the connection. Calls that time out (2.5 s) or are canceled after that write do increment `calls_sent`. A dial failure, or a parent-context deadline or cancel before that write, is not sent and does not increment `calls_sent`. `half_open_probes` is per breaker (per partner), resets to `0` at the start of each half-open period, and counts every admitted probe whose request headers were written, including probes later canceled by the client. A half-open probe whose headers were not written does not count in `half_open_probes` and releases its probe slot. It is set when leaving `half_open`, and `0` otherwise. The 1:1 mapping with the partner-mock `X-Partner-Seq` sequence (`docs/enunciado.md:634`) is a per-partner count, not an ordering of log lines against sequence numbers. **Design decision:** treating sent as `WroteHeaders` is an approximation: on HTTP/1.1 the headers may still be buffered, and on HTTP/2 the hook can fire even if the write fails. The 1:1 mapping holds in official runs, which use local HTTP/1.1 and have no write failures, and it may diverge on connection failures. The mapping also requires that `quotation-api` and the partner mocks start together and that no other client calls the partners, which is true in `make down && make reproduce`. The mapping lets evidence show where each opening happened relative to the 49–57 burst. The log timestamp lets the evidence measure open duration and half-open duration. An open period starts at `closed`→`open` or `half_open`→`open` and ends at the following `open`→`half_open`. The record contains no PII.

Forbidden in any metric attribute or trace attribute: CPF / `driver.document`, plate / `vehicle.plate`, `quote_id`, and the cache key.

PromQL used for the breaker and response panels:
- `circuit_breaker_state{partner="partner-flaky"}`
- `sum by (partner, from, to) (circuit_breaker_transitions_total{partner="partner-flaky"})`
- `sum by (partner) (partner_requests_total{outcome="rejected"})`
- `sum by (outcome) (quotation_responses_total)`
- `sum by (partner, result) (cache_requests_total)`

Cache hit rate and partner latency PromQL (our instruments have no unit):
- Hit rate by partner: `sum by (partner) (rate(cache_requests_total{result="hit"}[5m])) / sum by (partner) (rate(cache_requests_total[5m]))`. A partner with no hits or no requests yields no series (empty, not 0). The panel should treat absence as 0. Do not use a bare `or vector(0)`, which drops labels.
- Partner p95: `histogram_quantile(0.95, sum by (server_address, server_port, le) (rate(http_client_request_duration_seconds_bucket{job="quotation-api"}[5m])))`
- Partner p99: `histogram_quantile(0.99, sum by (server_address, server_port, le) (rate(http_client_request_duration_seconds_bucket{job="quotation-api"}[5m])))`

| Failure case | What the trace records |
|---|---|
| Cache GET error or timeout | `resilience.quote` does not fail the request; `cache.result=miss`. The call continues to the breaker. |
| Cache SET error | Best effort. The response still returns the partner quote. The failure is counted in `cache_errors_total{operation="set"}`. |
| Breaker open | No partner HTTP child span. `circuit_breaker.short_circuited=true`, `partner.outcome=rejected`. |
| 2.5 s timeout | Partner HTTP child span ends with error. `partner.outcome=timeout`. |
| Upstream 5xx | Partner HTTP child span ends with error. `partner.outcome=error`. |
| All partners down | Root span status error, `quotation.outcome=refused`, HTTP 503. |
| Client cancels, or the parent deadline expires, and the call returned an error | `partner.outcome=canceled` and `partner_requests_total{outcome="canceled"}`. The breaker does not count the call as success or failure. A successful call stays `success` even if the parent context is done at the same moment. A canceled half-open probe releases its probe slot. If request headers were not written, `calls_sent` is not incremented, and a half-open probe does not count in `half_open_probes`. |

Breaker-step evidence is one graph that overlays the gauge `circuit_breaker_state{partner="partner-flaky"}` with the raw counter `sum by (partner, from, to) (circuit_breaker_transitions_total{partner="partner-flaky"})`. `increase()` and `changes()` are supporting views only. `increase()` can return 0 for a series that is born at 1, so it is not the required evidence. The legend must say that the half-open state lasts less than the 10 s export interval, so the raw transitions counter is what proves each transition. The gauge publishes the recorded state, which can stay `open` after the open timeout until the next admission. Cache hits never reach the breaker, so with a warm cache that recorded `open` can last indefinitely. The `breaker_transition` slog log is implemented: `wireResilienceTelemetry` sets `OnTransition` to increment `circuit_breaker_transitions_total` (`cmd/quotation-api/wiring.go:25-27`), and `internal/resilience` writes the INFO record (`internal/resilience/breaker.go:128-132`, `internal/resilience/breaker.go:179-183`, `internal/resilience/log.go:13-27`). Open-duration evidence depends on that log. An open period starts at `closed`→`open` or `half_open`→`open` and ends at the following `open`→`half_open`. The duration is the end timestamp minus the start timestamp. `circuit_breaker_transitions_total` only proves that those transitions occurred, because its resolution is the 10 s export interval. The gauge alone is not the duration source.


## Cache: TTL, invalidation, disposal, and failure policies

<a id="cache-policies"></a>

#### TTL, Invalidation, Disposal (LGPD), and Failure Policies

| Policy | Decision | Justification |
|---|---|---|
| **TTL** | **`min(ceiling, valid_for_seconds)`** | **Design decision.** The ceiling `CACHE_TTL_CEILING` (default 300 s) is loaded and validated by `LoadConfig` and passed from `cmd/quotation-api/main.go` to `resilience.NewCachedQuoter(...)`. The constructor also returns an error if the ceiling is ≤ 0 or > 300 s. `quotation.WithCache` only receives the wrapper function. The partner field is `valid_for_seconds` (`internal/partner/client.go:25`). A value ≤ 0 or absent (decodes as 0) is not cached. The Redis TTL clock starts at the write and does not subtract the time since the partner responded. That gap is bounded by the partner timeout plus the Redis timeout. The bound holds for the defaults, 2.5 s + 50 ms, and the validation maxima keep it true for every accepted configuration: `PARTNER_TIMEOUT` ≤ 5 s and `REDIS_TIMEOUT` ≤ 500 ms. 300 s is the default ceiling, not a fixed TTL. The default cap is shorter than the guide's 1 h example (`docs/guia-sad.md:23`). Consistent with assumption **A-01**. |
| **LGPD disposal** | Physical Redis TTL ≤ the configured ceiling (default 300 s); no RDB/AOF persistence in PoC or production | Data disposal period is an **LGPD legal obligation**, not a container configuration detail (`docs/enunciado.md:346`). In production, Redis uses volatile in-memory storage with no disk snapshots (§7.2). |
| **What is cached** | **Successes only** (HTTP 200 valid offers) | Errors, timeouts, and short-circuits are never cached (no negative caching), so recovery is never delayed by stale errors. |
| **Open-breaker policy** | Cache consulted **before** breaker. Valid (non-expired) cache hit is served even if breaker is open; **expired entries are NEVER served** | Prevents returning quotes past their `valid_for_seconds` and honors the LGPD disposal limit of the configured ceiling (default 300 s). |
| **Redis unavailable** | **50 ms** default covers the whole GET or SET, with **no retry**. Client: `github.com/redis/go-redis/v9` v9.7.3, `MaxRetries: -1`, `DialTimeout`/`ReadTimeout`/`WriteTimeout` = `REDIS_TIMEOUT` (default 50 ms), `ContextTimeoutEnabled: true`, and per-operation `context.WithTimeout` of that duration. A GET failure or timeout is a miss (fail-open). A SET failure increments `cache_errors_total{operation="set"}`, is logged, and never affects the response, which returns the partner quote. | **Design decision.** Cache must not become a single point of failure; loss of Redis degrades latency and cost, not availability (§7.4). |
| **Invalidation** | TTL expires entries after `min(ceiling, valid_for_seconds)`, with default ceiling 300 s. A format or pricing-rule change bumps the key prefix from `v1` to `v2`. | Time-based staleness stays bounded by `valid_for_seconds` and by the ceiling. The `v1` prefix is the invalidation mechanism for format and pricing-rule changes. Price changes inside the default 300 s window remain Known Limit **L3** (§4.8). |
| **Traceability** | Cached payload stores `original_quote_id`, `queried_at` (RFC3339), and `source: "cache"`. Existing `Response` fields are `internal/quotation/request.go:59-64`. Optional quote origin fields are on `partner.Quote` (`internal/partner/client.go:26-30`). | **Design decision:** add new optional per-quote fields `source` (`"partner"` or `"cache"`), `original_quote_id`, and `queried_at`. A cache-served quote sets `source: "cache"` and carries the original quote id and original query timestamp. Satisfies **RF-04** and SUSEP audit traceability (§4.5, §7.3). |

#### Alternatives Discarded and Negative Consequences

- **Discarded — Aggregated (whole-quote) cache:** Simpler key space, but a failure of `partner-flaky` prevents caching the valid offers from `partner-slow` and `partner-degrading`, defeating partial-response resilience.
- **Discarded — Longer TTL (e.g., 1 h or 24 h) or stale-while-open cache:** Would increase hit rate, but violates `valid_for_seconds` (partner default 300 s), risks presenting expired premiums, and extends personal data retention beyond the declared LGPD disposal window.
- **Negative consequences accepted:** (a) Three Redis lookups per quote instead of one (still well under the 100 ms RNF-04 target); (b) price updates by an insurer take up to the default ceiling of 300 s to become visible (L3); (c) under a full Redis loss, a cold-cache burst hits all partners simultaneously (L1, §7.4).

## Fallback: response examples

<a id="fallback-examples"></a>

#### Response examples (design decision)

`X-Tenant-Id` is echoed on a successful base response (`internal/quotation/handler.go:68`). Error responses written by `respondPartnerFailure` and by the 400/403 paths do not set that header (`internal/quotation/handler.go:38-47`, `internal/quotation/handler.go:72-91`). The examples below are the implemented `WithFallback` contract. Premium values are illustrative.

Complete response, HTTP 200, header `X-Tenant-Id: corretora-a`:

```json
{
  "tenant_id": "corretora-a",
  "quotes": [
    {
      "partner": "partner-slow",
      "quote_id": "partner-slow-3f2a1c0b9d8e7f60",
      "premium_cents": 84210,
      "currency": "BRL",
      "coverage_cents": 5000000,
      "valid_for_seconds": 300,
      "source": "partner"
    }
  ],
  "elapsed_ms": 1873
}
```

Partial / degraded response, HTTP 200, header `X-Tenant-Id: corretora-a`:

```json
{
  "tenant_id": "corretora-a",
  "quotes": [
    {
      "partner": "partner-slow",
      "quote_id": "partner-slow-3f2a1c0b9d8e7f60",
      "premium_cents": 84210,
      "currency": "BRL",
      "coverage_cents": 5000000,
      "valid_for_seconds": 300,
      "source": "cache",
      "original_quote_id": "partner-slow-3f2a1c0b9d8e7f60",
      "queried_at": "2026-12-31T15:16:26Z"
    }
  ],
  "elapsed_ms": 42,
  "degraded": {
    "missing_partners": [
      {"partner": "partner-flaky", "reason": "circuit_open"},
      {"partner": "partner-degrading", "reason": "timeout"}
    ]
  }
}
```

Refused response, HTTP 503. **Design decision:** the body is exactly the JSON below. The message stays `no partner insurer available`. There is no separate error-code field.

```json
{
  "error": "no partner insurer available",
  "degraded": {
    "missing_partners": [
      {"partner": "partner-slow", "reason": "timeout"},
      {"partner": "partner-flaky", "reason": "circuit_open"},
      {"partner": "partner-degrading", "reason": "upstream_error"}
    ]
  }
}
```


## PoC code structure and wiring

<a id="implementation-map"></a>

### 5.2 PoC Code Structure and Wiring

The local PoC runs in Docker Compose. `quotation-api` is the Compose service that hosts the timeout, the breaker, the cache decorator, the fallback, and the configuration (`docker-compose.yml:32-50`). Redis is the Compose service `redis` (`docker-compose.yml:138-140`). Generic traces and metrics already leave `quotation-api` through `otel-collector`, `jaeger`, and `prometheus` (`docker-compose.yml:95-133`). The production target is the Azure topology in §5.1: `quotation-api` on Azure Brazil South, Managed Redis, and the WORM audit store. Those Azure resources are a **proposal** and are not provisioned.

`cmd/quotation-api/main.go` is the only place that enables the resilience options. It builds the partner client, the breaker group, the Redis store, and the service (`cmd/quotation-api/main.go:75-91`). `internal/quotation` does not import `internal/resilience`.

| Mechanism | Where it lives | Hosted locally | Production target | Status |
|---|---|---|---|---|
| Partner timeout | `partner.WithTimeout` sets `http.Client.Timeout` (`internal/partner/client.go:46-53`). `NewClient` defaults to 2.5 s (`internal/partner/client.go:37-38`, `internal/partner/client.go:55-63`). `main.go` passes `cfg.PartnerTimeout` (`cmd/quotation-api/main.go:75`). | Compose service `quotation-api` (`docker-compose.yml:32`) | Azure Brazil South, §5.1 (**proposal**) | Implemented |
| Circuit breaker | In-house state machine in `internal/resilience/breaker.go`. `resilience.Config.Now` is injectable (`internal/resilience/breaker.go:21-26`). One `Group` holds one breaker per partner (`internal/resilience/quoter.go:21-26`, `internal/resilience/quoter.go:73-121`). `main.go` builds the group through `wireResilienceTelemetry` (`cmd/quotation-api/main.go:76`, `cmd/quotation-api/wiring.go:15-35`). | Compose service `quotation-api`; state stays in that process (§4.9) | Same process model on each Azure replica, §5.1 and §7.1 (**proposal**) | Implemented |
| Cache and Redis | Key builder `quotation.QuoteCacheKey` (`internal/quotation/cachekey.go:51`) and fail-closed check `quotation.CacheKeyAllowed` (`internal/quotation/cachekey.go:37-42`). Decorator `resilience.NewCachedQuoter` (`internal/resilience/cache.go:56`, `internal/resilience/cache.go:74-101`). Redis adapter `cache.NewRedis` (`internal/cache/redis.go:20-25`). `WithCache` wraps the breaker group (`internal/quotation/service.go:63-71`, `cmd/quotation-api/wiring.go:52-59`). The go-redis client is created in `main.go` with `MaxRetries: -1` (`cmd/quotation-api/main.go:52-60`). | Compose services `quotation-api` and `redis` (`docker-compose.yml:32`, `docker-compose.yml:138-140`, `docker-compose.yml:49`) | Managed Redis in Azure Brazil South, §5.1 and §7.1 (**proposal**) | Implemented |
| Fallback and partial response | `quotation.WithFallback` (`internal/quotation/service.go:75-78`). `Service.Quote` collects missing partners and sets `Response.Degraded` (`internal/quotation/service.go:174-221`, `internal/quotation/request.go:59-64`). The handler maps no available partner to HTTP 503 (`internal/quotation/handler.go:72-91`). `main.go` enables the option (`cmd/quotation-api/wiring.go:42`). | Compose service `quotation-api` | Same API contract on Azure, §5.1 (**proposal**) | Implemented |
| Configuration | `platform.Config` and `LoadConfig` (`internal/platform/config.go:13-29`, `internal/platform/config.go:65-102`). Defaults are the frozen values (`internal/platform/config.go:52-59`). `main.go` loads config at `cmd/quotation-api/main.go:37` and prints the effective values (`cmd/quotation-api/main.go:67-69`). | Compose environment on `quotation-api`, including `REDIS_ADDR: "redis:6379"` (`docker-compose.yml:41-50`) | Same variables on the Azure deployment, §5.1 (**proposal**) | Implemented |
| Base telemetry | OpenTelemetry SDK start, 10 s metric interval, and HTTP handler instrumentation (`internal/platform/telemetry.go:23`, `internal/platform/telemetry.go:27`, `internal/platform/telemetry.go:84`). Partner HTTP transport instrumentation (`internal/partner/client.go:58`, `internal/platform/telemetry.go:94-95`). | Compose services `otel-collector`, `jaeger`, and `prometheus` (`docker-compose.yml:95-133`) | Observability stack in Azure Brazil South, §7.1 (**proposal**) | Implemented |
| Business telemetry | Frozen names in §4.3: `circuit_breaker_state`, `circuit_breaker_transitions_total`, `partner_requests_total` (`outcome` includes `canceled`), `cache_requests_total`, `cache_errors_total`, `quotation_responses_total`, the `resilience.quote` span, and the `breaker_transition` log. `wireResilienceTelemetry` binds the recorded-state gauge, sets `OnTransition`, and calls `InitSeries` and `InitResponseSeries` (`cmd/quotation-api/wiring.go:15-35`, `internal/resilience/metrics.go:102-190`, `internal/quotation/telemetry.go:42-58`, `internal/resilience/log.go:13-27`). | Compose service `quotation-api`, exported through `otel-collector` (`docker-compose.yml:95-133`) | Same export path on Azure (**proposal**) | Implemented |
| Parallel aggregation | `quotation.WithParallel` (`internal/quotation/service.go:84-88`), off by default. `Service.Quote` fans out in `quotePartnersParallel` (`internal/quotation/service.go:106-107`, `internal/quotation/service.go:133-157`). `LoadConfig` reads `PARALLEL_AGGREGATION` (`internal/platform/config.go:99`). `quotationServiceOptions` passes `WithParallel` only when that value is true (`cmd/quotation-api/wiring.go:39-48`), and `main.go` builds the service through `buildQuotationService` (`cmd/quotation-api/main.go:82`). Compose passes `PARALLEL_AGGREGATION`, default false (`docker-compose.yml:50`). | Compose service `quotation-api` | Same API on Azure (**proposal**) | Implemented, off by default |

**Breaker library.** The breaker is the in-house implementation in `internal/resilience`. `go.mod` has no circuit-breaker dependency (`go.mod:5-14`). The in-house machine is used because the tests inject the clock and assert the three states directly (§4.3). `sony/gobreaker` was discarded in §4.3.

**Implemented slice and proposal.** Timeout, breaker, cache, fallback, configuration, base OpenTelemetry, business telemetry, and `WithParallel` (off by default) are in the current code. The Azure hosting resources and the WORM audit store remain proposals. The official before/after report is stage 1 × stage 2. Stage 3 is complementary bonus evidence: three runs on the target workstation at `0c0fd7c` with `WithParallel` on recorded load-phase p95 205/199/200 ms, load-phase p99 213/216/219 ms, load-phase throughput 815.8/794.7/773.6 req/s, and load-phase HTTP 200 200/200. Whole-run outcomes, over all 210 requests of each run (10 baseline + 200 load), were 192 complete, 18 partial, and 0 refused (`docs/evidencias/stage3-parallel-report.md:15-37`). Stage 2 R1 has the same whole-run counts (`docs/evidencias/after-r1/prom-instant-quotation_responses_total.json:20`, `docs/evidencias/before-after-report.md:69-73`). The official 185 complete and 15 partial below are the stage 2 load phase only. The baseline phase is 10 requests, 5 of them cold, and with 10 samples the loadgen p95 equals the maximum (`cmd/loadgen/report.go:86-94`). That baseline-phase p95 was 1.69/1.68/1.68 s versus 2.05 s in stage 2. Under the standard load, load-phase throughput stays within run-to-run variation of stage 2, and load-phase p95 and p99 were 1 to 7 ms above stage 2 in all three runs; three runs are not enough to claim a gain or a loss under load (`docs/evidencias/stage3-parallel-report.md:56-57`). The official after-load measurement is R1 on commit `c881f64`, with defaults, 200 requests and 50 in flight (`docs/evidencias/before-after-report.md:12-21`, `docs/evidencias/after-commit.txt:1`). Load-phase results, identical to §8: p95 8.01 s → 198 ms, p99 8.03 s → 212 ms, HTTP 200 120/200 (60%) → 200/200 successful (100%), of which 185 complete (92.5%) and 15 partial (7.5%), and throughput 8.0 → 799.3 req/s (`docs/evidencias/before-after-report.md:36-39`, `docs/evidencias/before-after-report.md:71-78`, `docs/evidencias/after-r1/make-down-and-reproduce-after.txt:513-515`, `docs/evidencias/baseline/make-down-and-reproduce-before.txt:479-481`). RNF-04 all-hit p95 is 18.967 ms (n=160), within the 100 ms target (`docs/evidencias/before-after-report.md:115-118`).


## Verification, tests, and evidence matrix

<a id="test-matrix"></a>

### 5.3 Verification, Tests, and Evidence Matrix

Breaker tests advance a fake clock and do not sleep (`internal/resilience/breaker_test.go:16-29`). `make test` runs `go test ./...` (`Makefile:55-57`) and is the regression suite: it must keep the base tests green (`docs/enunciado.md:397-398`). `make smoke` runs the deterministic feasibility check `go test ./cmd/partner-mock -run Feasibility` (`Makefile:41-43`, `docs/enunciado.md:546`). The `make test` output is saved in `docs/evidencias/` (`docs/enunciado.md:431`).

| Mechanism | Deterministic tests |
|---|---|
| Partner timeout | `internal/partner/client_timeout_test.go`: `TestNewClientDefaultTimeoutIsTwoPointFiveSeconds`, `TestNewClientWithTimeoutSetsTheHTTPClientTimeout`, `TestQuoteTransportTimeoutIsANetTimeout`, `TestQuoteBodyReadTimeoutIsANetTimeout`. `internal/resilience/breaker_test.go`: `TestTimeoutCountsAsBreakerFailure`. |
| Circuit breaker | `internal/resilience/breaker_test.go`: `TestBreakerOpensAfterThreeConsecutiveFailures`, `TestOpenBreakerDoesNotCallThePartner`, `TestHalfOpenAdmitsAtMostThreeConcurrentProbes`, `TestFirstSuccessfulProbeClosesTheBreaker`, `TestFailedProbeReopensTheBreaker`, `TestCanceledOutcomeIsNotCounted`, `TestStateReportsHalfOpenWithoutMutating`. `internal/resilience/breaker_sad_test.go`: `TestTwoConsecutiveFailuresStayClosedAndTheThirdOpens`, `TestOpenBreakerAdmitsAProbeOnlyAtOpenTimeout`. |
| Cache and Redis | `internal/resilience/cache_test.go`: `TestCacheHitDoesNotCallTheQuoterAndMarksTheSource`, `TestCacheTTLIsMinOfCeilingAndValidForSeconds`, `TestEmptyBrokerSkipsTheCache`, `TestStoreErrorFallsThroughToTheQuoter`. `internal/resilience/cache_hit_skips_breaker_test.go`: `TestCacheHitNeverReachesTheBreaker`. `internal/resilience/cache_hit_after_open_timeout_test.go`: `TestCacheHitAfterOpenTimeoutDoesNotConsumeHalfOpenProbe`. `internal/quotation/cachekey_test.go`: `TestQuoteCacheKeyMatchesTheSADFormat`, `TestCacheKeyAllowedRejectsColonInTenantOrPartner`. `internal/quotation/cache_isolation_service_test.go`: `TestIsolationSecondBrokerDoesNotReceiveTheFirstBrokersCachedQuote`. `internal/quotation/cache_isolation_key_test.go`: `TestIsolationQuoteCacheKeyDiffersPerBrokerAndKeepsLiteralFormat`. `internal/quotation/cache_isolation_handler_test.go`: `TestIsolationHandlerUsesTenantFromHeaderInTheLiteralKey`. `internal/quotation/cache_open_breaker_test.go`: `TestOpenBreakerServesValidCacheHitWithoutCallingClientOrBreaker`, `TestOpenBreakerDoesNotServeExpiredCacheEntry`. `internal/cache/redis_test.go`: `TestRedisGetAndSetAgainstUnreachableAddrFailWithinTimeout`. |
| Fallback and partial response | `internal/quotation/service_fallback_test.go`: `TestFallbackOnePartnerFailureReturnsTheOthersSorted`, `TestFallbackAllPartnersFailReturnsUnavailable`, `TestFallbackOffKeepsAllOrNothing`, `TestFallbackCanceledContextIsNotAPartnerFailure`. `internal/quotation/handler_fallback_test.go`: `TestFallbackHandlerOnePartnerDownReturns200WithDegraded`, `TestFallbackHandlerAllPartnersDownReturns503`, `TestFallbackOffHandlerStillReturns502`. `internal/quotation/fallback_breaker_cache_test.go`: `TestFallbackUsesValidCacheHitForAFailingPartner`, `TestFallbackExpiredCacheIsNotServed`. |
| Configuration | `internal/platform/config_resilience_test.go`: `TestResilienceConfigDefaultsMatchTheSAD`, `TestResilienceConfigEmptyValuesUseDefaults`, `TestInvalidResilienceConfigFails`. `cmd/quotation-api/main_test.go`: `TestInvalidConfigFailsBeforeServing`, `TestFormatBootSecondsKeepsFractionalSeconds`. |
| Base telemetry | `internal/platform/config_test.go`: `TestTelemetryIsOnByDefault`, `TestTelemetryCanBeTurnedOff`. |
| Business telemetry | `internal/resilience/telemetry_test.go`: `TestGaugePublishesRecordedStateAndStaysOpenAfterTimeout`, `TestTransitionsCounterAndSlogOnCloseCycleAndFailedProbe`, `TestBreakerTransitionSlogHasNoPersonalData`, `TestCanceledCallIsRecordedAsCanceledNotFailure`, `TestCacheHitMissAndErrorMetrics`, `TestResilienceQuoteSpanMarksShortCircuitAndCacheHit`. `internal/quotation/telemetry_test.go`: `TestDegradedCounterOnPartial200AndRefused503`, `TestCanceledClientKeeps502AndIsNotADegradedOrCompleteResponse`. `internal/quotation/root_span_test.go`: `TestRootCacheSkippedWhenTenantContainsColon`, `TestCanceledRequestOmitsQuotationOutcomeOnRootSpan`. `cmd/quotation-api/wiring_test.go`: `TestWireResilienceTelemetryInitializesBootSeriesAndCountsTransitions`. `internal/resilience/bind_breaker_state_test.go`: `TestBindBreakerStateRegistersOncePerPartner`. |
| Parallel aggregation | `internal/quotation/service_parallel_test.go`: `TestParallelQuoteOverlapsTheThreePartnerCalls` (`:79`), `TestParallelOrderedResultEqualsTheSerialResult` (`:118`), `TestParallelOnePartnerFailureAppliesTheSameFallback` (`:150`), `TestParallelAllPartnersFailReturnsTheSame503BodyAsSerial` (`:182`), `TestParallelCanceledClientKeeps502AndRecordsNoOutcome` (`:227`), `TestParallelCanceledContextIsNotAPartnerFailure` (`:269`). `internal/quotation/service_parallel_cache_test.go`: `TestParallelCacheHitSkipsTheInnerQuoterAndTheBreaker` (`:33`), `TestParallelFallbackUsesValidCacheHitForAFailingPartner` (`:196`), `TestParallelPartnerSpansOverlapUnderTheRootSpan` (`:278`). `internal/quotation/cache_isolation_parallel_test.go`: `TestParallelIsolationSameBodyWritesDifferentKeysPerBroker` (`:28`). `cmd/quotation-api/parallel_wiring_test.go`: `TestBuildQuotationServiceEnablesParallelOnlyWhenConfigured` (`:66`). `internal/quotation/service_test.go`: `TestQuoteCallsThePartnersSerially` still requires the serial path. There is no separate parallel-path test that waits for the 2.5 s client timeout; each parallel call still uses that timeout through the same client. |

Evidence today includes the baseline under `docs/evidencias/baseline/` (`docs/evidencias/baseline/README.md`) and the R1 after run on `c881f64` (`docs/evidencias/before-after-report.md:12-21`). The same load-phase numbers are repeated in §8: p95 198 ms, p99 212 ms, HTTP 200 200/200 successful (100%), of which 185 complete (92.5%) and 15 partial (7.5%), throughput 799.3 req/s, and RNF-04 all-hit p95 18.967 ms (n=160) (`docs/evidencias/before-after-report.md:36-39`, `docs/evidencias/before-after-report.md:71-78`, `docs/evidencias/before-after-report.md:115-116`).

## Azure line-item prices and Redis memory estimate

<a id="cloud-price-lines"></a>

### 8.3 Cloud Infrastructure — Azure (Brazil South Active, Brazil Southeast Pilot Light) [Proposal]

Public on-demand retail prices consulted on **2026-12-31** via the Azure Retail Prices API (`https://prices.azure.com/api/retail/prices`) for `brazilsouth` and `brazilsoutheast`, 730 hours/month.

| Line Item | USD / Month | Notes / Premise |
|---|---:|---|
| 2 × B2als_v2 VMs (`quotation-api`, 2 AZs) | 88.33 | Brazil South, Linux on-demand |
| 2 × E4 LRS OS disks | 8.96 | Brazil South |
| Azure Managed Redis B1, 2 nodes (primary + replica) | 65.70 | Brazil South, zone-redundant. Memory estimate below. |
| Standard Load Balancer | 18.25 | Brazil South |
| Load Balancer public IP | 3.65 | Brazil South |
| 2 × NAT Gateways (egress to partners) | 65.70 | Brazil South |
| 2 × NAT Gateway public IPs | 7.30 | Brazil South |
| Azure DNS Zone | 0.50 | Global |
| Traffic Manager (2 endpoints) | 0.72 | Global |
| 2 × Azure Container Registry (Basic, active + DR) | 10.13 | Brazil South + Brazil Southeast |
| Key Vault operations (**ASSUMPTION** ≤ 100k ops/month) | 0.30 | Active + DR |
| Azure Managed Grafana (1 node + 1 user) | 55.93 | Brazil South |
| Managed Prometheus metrics (**ASSUMPTION** 300 series @ 15 s) | 0.83 | Brazil South |
| Log ingestion (**ASSUMPTION** 1–2 KB per quote) | 12.14 – 24.29 | 2.64M quotes/month |
| Audit WORM writes, 1 object/quote (ZRS 23.10 + replication read 1.48 + DR write 24.02) | 48.60 | Synchronous RPO = 0 (§7.2) |
| Cross-region replication transfer | 0.42 – 0.84 | Brazil South → Brazil Southeast |
| **Monthly subtotal (excluding cumulative storage)** | **387.46 – 400.03** | Sum of the displayed line items |
| Inter-zone, partner egress, and NAT data processing (**ASSUMPTION** range, unmeasured volume) | 1.00 – 15.00 | Unmeasured egress band |
| **Monthly subtotal (with traffic)** | **388.46 – 415.03** | Sum |
| **In BRL (exchange rate ASSUMPTION A-04: R$ 5.66–5.79)** | **R$ 2,198.68 – R$ 2,403.02** | 388.46 × 5.66 = 2,198.6836, rounded to R$ 2,198.68; 415.03 × 5.79 = 2,403.0237, rounded to R$ 2,403.02 |

#### 1-Year and 5-Year Cumulative Cloud Cost

| Horizon | Cumulative Storage (Active + DR, USD) | Steady-State Subtotal (USD) | Pilot Light Tests, 8 h/year (USD) | Total (USD) | Total (BRL, A-04) |
|---|---:|---:|---:|---:|---:|
| **Year 1** | 17.12 – 34.24 | 4,649.52 – 4,800.36 | 3.73 | **4,670.37 – 4,838.33** | **R$ 26,434 – R$ 28,014** |
| **Year 5** | 401.62 – 803.24 | 23,247.60 – 24,001.80 | 18.65 | **23,667.87 – 24,823.69** | **R$ 133,960 – R$ 143,729** |

- **Cumulative totals and traffic:** The Year 1 and Year 5 totals above use the steady-state subtotal **excluding** the USD 1.00–15.00/month traffic range (387.46–400.03 × 12 and × 60, plus storage and pilot-light tests). They do not include that traffic band. USD totals are the unrounded sums. BRL totals convert those unrounded USD totals at A-04 and round only the final real: Year 1 is 4,670.37 × 5.66 = 26,434.29 and 4,838.33 × 5.79 = 28,013.93; Year 5 is 23,667.87 × 5.66 = 133,960.14 and 24,823.69 × 5.79 = 143,729.17.
- **Redis B1 memory estimate.** This is an estimate, not a measured Redis `used_memory`. The cache stores one entry per tenant, partner, and risk (`docs/sad.md:282`). The Compose allowlist has 2 tenants (`docker-compose.yml:44`, `docs/enunciado.md:687`), and each quote calls 3 partners. At 120,000 quotes per business day and a 300 s TTL ceiling, an upper bound that treats every partner lookup inside one TTL window as a new entry is 120,000 × 3 × 300 / 86,400 = **1,250 entries**. The 2 tenants do not multiply that bound, because the 120,000 quotes are the total volume and each quote belongs to one tenant. Peak traffic is not specified in the SAD; the estimate assumes a uniform day. The stored value is the JSON cache entry (`internal/resilience/cache.go:24-27`, `internal/resilience/cache.go:150-158`). Marshaling that entry with the premiums in `docs/evidencias/baseline/post-quotes-check.txt:5` and the mock `quote_id` form `{partner}-{16 hex}` (`cmd/partner-mock/behavior.go:92`) gives 204 to **214 bytes**. The longest key, `quote:v1:corretora-b:partner-degrading:` plus a 64-character SHA-256 hex digest, is **103 bytes** (`internal/quotation/cachekey.go:51-53`). Azure documents about 50 to 100 bytes of per-key overhead and about 20% of B1 memory reserved, and B1 is 1 GB ([plan tiers and capacity](https://learn.microsoft.com/en-us/azure/redis/plan-tiers-and-capacity), consulted 2027-01-01; [Managed Redis pricing](https://azure.microsoft.com/en-us/pricing/details/managed-redis/), consulted 2027-01-01). Using 100 bytes of overhead, one entry is 214 + 103 + 100 = 417 bytes, and 1,250 entries are about **521 KB**. That fits in the roughly 0.8 GB usable on B1. The replica does not require doubling the SKU for this estimate.
- **Capacity:** The measured local load-phase throughput is 799.3 req/s on one `quotation-api` process in the student's Mac Compose stack (`docs/evidencias/before-after-report.md:39`, `docs/evidencias/after-r1/make-down-and-reproduce-after.txt:515`). That figure is not an Azure sizing measurement. Capacity per Azure instance was not measured.
- **Price research:** The Azure price survey was limited to 45 minutes (**PREMISE**). Where a public price was missing, the line uses the declared assumption range. Nothing was contracted or provisioned.
- **Pilot light (separated):** Running 2 DR tests/year × 4 h = 8 h/year of standby compute/Redis in Brazil Southeast adds **USD 3.73/year** (**USD 18.65** over 5 years). DR partner egress is excluded from steady state because it runs only during DR activation/tests. §8.7 prices only internet bandwidth, as the premise range USD 0.00–0.0039 per failover. Azure Firewall or NAT, Load Balancer, and public IP costs in the DR region during failover remain open, unpriced items. Path verification remains open in §7.1.
- **Documented alternative — Batch audit writes:** Batching audit records reduces PUT costs from USD 48.60/month to ~USD 0.49/month, but violates local RPO = 0 (§7.2); not adopted.
- **Documented alternative — D2as_v5 compute:** Upgrading the 2 API VMs from B2als_v2 to D2as_v5 provides non-burstable baseline CPU if sustained load demands it, at higher compute cost.


## Audit storage volume and on-premise estimate

<a id="audit-and-onprem"></a>

### 8.4 Audit Storage Volume (1–2 KB/Record Assumption)

Volume per month: 2,640,000 quotes × 1–2 KB = **2.64–5.28 GB/month** (**31.68–63.36 GB/year**).

The audit cost is separate from the cache cost because the cache disposes of entries within 300 s (`CACHE_TTL_CEILING`), while the SUSEP audit trail is retained for five years in WORM storage (§7.3). The 300 s ceiling is enforced at `internal/platform/config.go:61` and `internal/platform/config.go:90`.

| Horizon | At 1 KB / Record | At 2 KB / Record |
|---|---:|---:|
| End of Year 1 (single copy) | 31.68 GB | 63.36 GB |
| End of Year 5 (single copy) | 158.40 GB | 316.80 GB |
| End of Year 5 (active + DR copy) | 316.80 GB | 633.60 GB |

### 8.5 Equivalent On-Premise Estimate and Personnel (Assumptions)

All on-premise costs and on-premise operations labor below are **unquoted ASSUMPTIONS**, without vendor quotes (explicitly declared per §5.1).

| Item | Scope | Min Monthly (R$) | Max Monthly (R$) | Origin |
|---|---|---:|---:|---|
| Hardware (5-year depreciation) | 4 servers (2 per site), rack network & power | 2,000 | 5,000 | **ASSUMPTION** (no quote) |
| Colocation & power (incl. cooling) | 2 sites | 3,000 | 8,000 | **ASSUMPTION** (no quote) |
| Network & redundant links | 2 links/site + inter-site link | 2,000 | 6,000 | **ASSUMPTION** (no quote) |
| Immutable storage & backup | 2 audit copies (5-year WORM) | 500 | 2,000 | **ASSUMPTION** (no quote) |
| Licenses & support | OS, virtualization, backup (0 if OSS self-supported) | 0 | 2,000 | **ASSUMPTION** (no quote) |
| On-premise operations labor | On-call, patching, Redis, storage, DR tests | 8,000 | 20,000 | **ASSUMPTION** (no quote) |
| **Total On-Premise** | | **15,500** | **43,000** | Sum |

| Phase | Roles | Headcount / Allocation | Monthly Cost |
|---|---|---|---|
| **Build** | Engineering, Architecture, QA, DevOps | **ASSUMPTION**: 4 people, one for each role already named in this table. The SAD separates the PoC phase from the production-proposal phase (§1.2) and does not state a build duration, so the duration is **ASSUMPTION**: 2 to 4 months. The 8–12 h challenge effort (`docs/enunciado.md:470`) does not size this production build. | **ASSUMPTION**: one-off **R$ 141,587 – R$ 512,635**. Method: team size × months × loaded monthly cost. Loaded monthly cost = survey salary × 1.8. The 1.8 multiplier is an **ASSUMPTION** for charges above salary. Salary source: Código Fonte TV, Pesquisa Salarial de Programadores 2026, Go filter, consulted 2027-01-01, `https://pesquisa.codigofonte.com.br/2026/linguagem/go`: Pleno R$ 9,832.43 and Sênior R$ 17,799.83. Low end: 4 × 2 × 9,832.43 × 1.8 = R$ 141,586.99, rounded to R$ 141,587. High end: 4 × 4 × 17,799.83 × 1.8 = R$ 512,635.10, rounded to R$ 512,635. The loaded monthly cost, R$ 17,698.37 to R$ 32,039.69, stays above the cloud-operations **ASSUMPTION** of R$ 2,000–6,000/month, which is only a fraction of 1 FTE. |
| **Operations — Cloud** | SRE / on-call (no physical hardware management) | **ASSUMPTION**: fraction of 1 FTE | **ASSUMPTION**: **R$ 2,000 – R$ 6,000/month** (no quote) |
| **Operations — On-Premise** | Hardware, network, storage, on-call | **ASSUMPTION**: dedicated operational allocation | **ASSUMPTION**: **R$ 8,000 – R$ 20,000/month** (included above) |

## Constraints and decisions table

<a id="constraints-table"></a>

| Type | Item | Description | Source / Traceability |
|---|---|---|---|
| **Constraint** | Base stack and repository integrity | Go HTTP API, Redis, OpenTelemetry Collector, Jaeger, Prometheus in `docker-compose.yml`. Existing tests (`make test`, `make smoke`) must remain green without modifying them or `cmd/partner-mock`. `cmd/loadgen` is also left unchanged. | `docs/enunciado.md:63-76` (required technologies), `docs/enunciado.md:78-82` (`cmd/partner-mock` and base tests), `docs/enunciado.md:33` and `docs/enunciado.md:172` (`cmd/loadgen`), `docker-compose.yml` |
| **Constraint** | Multi-tenancy and PII | Every quote request carries the broker identifier in `X-Tenant-Id` (`internal/quotation/handler.go:12`) and includes personal data (`driver.document`, `vehicle.plate`; `internal/quotation/request.go:17,22`). Cross-tenant data leakage is a critical failure; `driver.document`, `vehicle.plate`, `quote_id`, and the cache key must not appear in telemetry labels/attributes. | `docs/enunciado.md:53, 327-348` |
| **Constraint** | Regulatory retention vs. disposal | Presented quotes require a **5-year immutable audit trail** (SUSEP), while cached personal data must honor an explicit disposal TTL (LGPD). | `docs/enunciado.md:605-608` (SUSEP), `docs/enunciado.md:346` (LGPD disposal), `docs/guia-sad.md` |
| **Constraint** | Backward-compatible API contract | Existing fields in `Response` (`internal/quotation/request.go:60-62`) cannot be renamed; `Degraded` is the new optional field (`internal/quotation/request.go:63`), and the base `NewService` behavior (HTTP 502 on partner failure) remains intact when resilience options are disabled. | `docs/enunciado.md:353-366`, `internal/quotation/handler_test.go:95` |
| **Constraint** | Premium source of truth | The premium shown to the broker always comes from the partner (live call) or from a traceable cache entry of that partner's own quote (original quote id, original query timestamp, `source=cache`). `quotation-api` never computes, adjusts, or extrapolates a premium. The cache key always includes the broker (tenant) — `quote:v1:{tenant}:{partner}:{sha256(normalized_risk)}` — so one broker never receives another broker's cached quote. | `docs/enunciado.md:85` (premium is always from the partner or from traceable cache; the platform calculates no value), `docs/enunciado.md:569-570` (Prumo does not price; it is a facade over pricing engines it does not control), `docs/enunciado.md:677-679` (the partner mock generates the premium), `docs/enunciado.md:53-54` (isolation between brokers), `docs/enunciado.md:84` (the cache key contains the broker), `docs/enunciado.md:336-338` (a cache key without `tenant_id` returns one broker's premium to another), §4.4, §4.5 |
| **Decision** | Resilience wiring | The 2.5 s timeout is `http.Client.Timeout` in `internal/partner/client.go`. The circuit breaker lives in `internal/resilience`, which imports `internal/quotation` (`internal/resilience/quoter.go:12`). `internal/quotation` does not import `internal/resilience`. **Implemented:** `quotation.WithCache(wrap func(Quoter) Quoter)` is a functional option of `Service` (`internal/quotation/service.go:63-71`), off by default. `cmd/quotation-api/wiring.go:52-59` injects `resilience.NewCachedQuoter(...)` (`internal/resilience/cache.go:56`) over the breaker `Group`, which holds one breaker per partner (`internal/resilience/quoter.go:21-26`). The cache wraps that one `Group`, so the per-partner order stays cache → circuit breaker → partner HTTP client. **Implemented:** `quotation.WithFallback()` is a functional option of `Service` (`internal/quotation/service.go:75-78`), off by default in the constructor. `cmd/quotation-api/main.go:82`, `cmd/quotation-api/wiring.go:39-48` enables `WithCache` and `WithFallback`. The challenge file tree places cache and fallback in `internal/quotation/service.go` (`docs/enunciado.md:27`). New parameters are fields of `platform.Config` (§4.2). | Design decision (§4.1, §4.2, §4.4) |
| **Decision** | Circuit breaker policy | Per-partner breaker, P3 (3 consecutive failures), 10 s open, up to 3 probes in half-open, closes on 1st probe success, 2.5 s client timeout counting as failure; minimal in-house implementation with injectable clock. | Design decision (§4.3) |
| **Decision** | Cache design | `WithCache` is a `Service` option and is implemented. `main.go` injects the resilience cache decorator over one breaker `Group` that holds one breaker per partner. Per-partner order is cache → circuit breaker → partner HTTP client, so the cache is consulted before the breaker. The key is built by `quotation.QuoteCacheKey` (`internal/quotation/cachekey.go:51`) as `quote:v1:{tenant}:{partner}:{sha256(normalized_risk)}` and used by `internal/resilience`. TTL `min(ceiling, valid_for_seconds)` with default ceiling 300 s; `valid_for_seconds` ≤ 0 or absent is not cached; successes only; fail-closed on empty tenant; fail-open to breaker on Redis outage. `internal/quotation` does not import `internal/resilience` (`docs/enunciado.md:27`). | Implemented (§4.4) |
| **Decision** | Fallback contract | Implemented. `quotation.WithFallback()` (`internal/quotation/service.go:75-78`) is wired in `cmd/quotation-api/wiring.go:42`. Single partial-response strategy: HTTP 200 with optional `degraded` block when ≥ 1 partner responds or hits cache; HTTP 503 when all fail. Expired cache entries are never served. | Implemented (§4.5) |
| **Decision** | Hosting & DR topology | Cloud in Brazil (**proposal**): Azure Brazil South (active, 3 availability zones) + Brazil Southeast (pilot light, no zones), with 5-year append-only WORM audit storage and custom object replication. | Design decision (§5.1, §7, §8) |

## Measurement declarations and control comparison

<a id="measurement-declarations"></a>

#### Measurement Declarations and Control Comparison

1. **Control comparison (baseline verified):** In the baseline run (`docs/evidencias/baseline/README.md`), `loadgen` client-side load-phase latencies (**p95 = 8.01 s, p99 = 8.03 s**) were cross-checked against server-side Jaeger root spans for the same 200 load traces using the exact same nearest-rank method (**p95 = 8,009.149 ms, p99 = 8,031.675 ms** — ~1 ms overhead). The same control comparison will be repeated in the "after" measurement.
2. **Client vs. server Prometheus difference:** Prometheus `[5m]` p95 settled at ~9.70 s in the baseline because `http_server_request_duration_seconds` has buckets at 5, 7.5, and 10 s (linear interpolation inside 7.5–10 s) and includes the 10 baseline requests. Prometheus is therefore declared as **visual evidence**, while `loadgen` load phase is the official value for RNF-01 and RNF-02.
3. **Synthetic load hit rate excluded from RNFs:** `cmd/loadgen` sends 200 requests across only 5 distinct quotes, producing an artificial ~98% cache hit rate. **No RNF uses this ~98% figure as a target or "today" value.** Production cache hit rate (**30%**) is tracked solely as a **monitored business assumption** (**A-01**, §1.4 and §8.2), not a circular acceptance target.

## Hosting options and decision record

<a id="hosting-options"></a>

- **Context:** Choosing where the production platform runs (on-premise, cloud, or hybrid) must be justified by **retention** (5-year immutable SUSEP audit trail), **residency** (Brazilian data location under LGPD Art. 33), and **segregation** (strict multi-tenant broker isolation) — not by generic preference (`docs/guia-sad.md`). Provisioning cloud resources is out of scope; this section records the production design proposal.
- **Options considered:**
  1. **Cloud in Brazil — Azure Brazil South (active, 3 availability zones) + Brazil Southeast (pilot light, no zones) [Proposal]:** Managed multi-zone compute, managed Redis, and append-only Blob Storage with WORM immutability policy and custom object replication across two Brazilian regions.
  2. **On-premise (2 sites):** Dedicated servers, colocation, redundant links, immutable storage appliances, and 24×7 hardware/OS operations.
  3. **Hybrid:** API/Redis on-premise with cloud WORM archive (or vice versa), combining on-premise hardware overhead with cross-environment networking and dual operational models.
- **Choice (design decision — proposal):** **Option 1 — Cloud in Brazil**, using **Azure Brazil South (active, 3 zones)** and **Azure Brazil Southeast (pilot light, no zones)** as the single topology and price reference across hosting (§5.1), disaster recovery (§7), and TCO (§8). AWS (`sa-east-1`) and GCP (`southamerica-east1`) currently offer only a single region in Brazil, so achieving two-region DR inside Brazil requires Azure.
- **Compliance justification:**
  - **Retention (SUSEP, 5 years):** Append-only object storage with locked WORM immutability policies provides verifiable non-rewritable storage for an estimated **31.68 to 63.36 GB/year** (**158.4 to 316.8 GB** over 5 years; **316.8 to 633.6 GB** with the DR copy), based on **ASSUMPTION A-02** (1–2 KB per audit record × 2,640,000 quotes/month).
  - **Residency (LGPD):** Keeping both active and DR regions in Brazil is declared as **ASSUMPTION A-03** (LGPD does not mandate general data residency, but regulates international transfers under Art. 33). Staying in-country avoids international transfer clauses.
  - **Segregation (Multi-tenancy):** Per-tenant logical isolation in cache keys (§4.4), audit record partitioning/prefixes by `X-Tenant-Id`, and tenant-free telemetry labels (§3.2, RNF-05) are enforced uniformly without operating dedicated per-tenant hardware.
- **Cost reference (§8):** Itemized Azure infrastructure totals **USD 388.46–415.03/month** (**R$ 2,198.68–2,403.02/month** at PTAX R$ 5.66–5.79, **ASSUMPTION A-04**); with estimated operations (**R$ 4,233–8,395/month**), it is substantially below the equivalent two-site on-premise estimate of **R$ 15,500–43,000/month** (**ASSUMPTION** without vendor quotes, §8.5–8.6).
- **Discarded alternatives:**
  - **On-premise:** Higher estimated monthly TCO (R$ 15,500–43,000/month), higher operational burden for 5-year WORM and dual-site DR, and upfront hardware depreciation. Reversal trigger: if real vendor quotes place equivalent on-premise below **~R$ 8,400/month**, this hosting decision is revisited (§8.6).
  - **Hybrid:** Dismissed on qualitative grounds. It combines both cost bases — the on-premise estimate of R$ 15,500–43,000/month and the cloud infrastructure — plus integration costs (VPN or egress, dual runbooks, and two operational models). No separate hybrid quote was prepared.
- **Negative consequences and risks accepted:**
  - Recurring cloud OPEX and vendor lock-in to Azure.
  - **Process dependency:** Azure Brazil Southeast is a restricted region requiring a Microsoft support ticket allowlist per subscription (§7.1).
  - **Service asymmetry in DR:** Container Apps and NAT Gateway are unavailable in Brazil Southeast, so the pilot light runs on VM or AKS with Azure Firewall, Standard Load Balancer outbound rules, or a public IP (§7.1).
- **Defined fallback (not triggered):** If service verification had shown that Brazil Southeast lacked the required services, or if the Azure TCO recalculation had exceeded the project budget, the decision would fall directly to **Option 2: AWS `sa-east-1` active + DR outside Brazil**, declaring international transfer under LGPD Art. 33 with standard contractual clauses and legal/ANPD/SUSEP review. Service verification **approved Brazil Southeast with the reservations recorded in §7.1**, so this fallback was not triggered.

The file-by-file implementation map is in the [SAD appendix](sad-appendix.md#implementation-map).

The deterministic test matrix and the evidence pointers are in the [SAD appendix](sad-appendix.md#test-matrix). `make test` remains the regression suite (§5.3).



## Breaker evidence order and official R2 declaration

<a id="breaker-evidence"></a>

**Breaker evidence order.** Collect the official breaker evidence first with `make down && make reproduce` (`Makefile:31-33`), using the delivery defaults, with cache and fallback enabled (`cmd/quotation-api/main.go:82`, `cmd/quotation-api/wiring.go:52-59`, `cmd/quotation-api/wiring.go:42`). If that run shows the short-circuited trace and the closed → open → half-open → closed step, it is the official evidence. The open-time caption must say that the measured time includes the wait until the next admitted call and is not the 10 s parameter. Only if that run does not show the step, and only in the disposable local Compose environment, run `docker compose exec redis redis-cli FLUSHDB` and then `make load` (`Makefile:36-37`) without `make down` in between. Declare that second round with the command, the artifact, and the caption, and state that the warm cache hid the flaky partner. The evidence uses the default partner profiles, and `make smoke` stays green (`docs/enunciado.md:402`). This `FLUSHDB` is not an incident action.

**Official breaker evidence for this delivery.** The warm cache hid the partner in R1, which is why R2, after `FLUSHDB`, is the official breaker evidence, as the declaration rule above requires (`docs/evidencias/README.md:47`, `docs/evidencias/breaker-partner-flaky.md:3-6`). R1 (`make down && make reproduce`) opened the partner-flaky breaker once and showed no short circuit and no full step (`docs/evidencias/breaker-partner-flaky.md:13-20`, `docs/evidencias/README.md:34-38`). The official breaker evidence is therefore the declared R2 run: `FLUSHDB` on Redis only, then `make load`, started 36 s after R1 ended, with no `make down` in between (`docs/evidencias/README.md:32-49`, `docs/evidencias/after-r1/run-times.txt:2`, `docs/evidencias/after-r2/run-times.txt:1`). The measured open time is 55.698 s. That interval includes the wait until the next admitted call, so it is not the 10 s `BREAKER_OPEN_DURATION` parameter (`docs/evidencias/breaker-partner-flaky.md:71`, `docs/evidencias/after-r2/open-durations.txt:2`). The half-open interval lasted 0.162 s (`docs/evidencias/breaker-partner-flaky.md:71`, `docs/evidencias/README.md:28`). R2 recorded 165 short-circuits (`docs/evidencias/breaker-partner-flaky.md:53-55`, `docs/evidencias/README.md:49`). The breaker chart window was about 95 s (08:57:26 to 08:59:01 America/Sao_Paulo), not 5 min. That shorter window is an accepted declared deviation (`docs/evidencias/breaker-partner-flaky.md:32`).

## Runbook: partner breaker open

<a id="runbook"></a>

### 6.2 Runbook: partner breaker open

**Symptom.** PartnerBreakerOpen fires for one partner, or a broker reports degraded quotes that omit one partner. Replace every `partner` selector below with the partner named by the alert.

**Confirm.**
1. Query the PartnerBreakerOpen rejection-ratio expression in §6.1 for that partner. Also query `sum by (partner, from, to) (circuit_breaker_transitions_total{partner="<alert partner>"})`, `circuit_breaker_state{partner="<alert partner>"}`, and `partner_requests_total{partner="<alert partner>",outcome="rejected"}` (`internal/resilience/metrics.go:55-62`, `internal/resilience/metrics.go:81-89`, `internal/resilience/metrics.go:102-147`). The gauge is context only. Read the latest `breaker_transition` log entry for that partner (`internal/resilience/log.go:13-27`).
2. Query the PartnerTimeoutRatioHigh expression in §6.1 for that partner. The dashboard p95 panel is grouped by `server_address` and `server_port` (§4.3): under Compose the partners listen on port `8080` with host ports `9001`, `9002`, and `9003`.
3. In Jaeger, look for a `POST /quotes` trace with no client span to that partner, or with a client span that ends near 2.5 s.
4. Read the startup line `quotation-api: partner_timeout=...` (`cmd/quotation-api/main.go:67-69`) and confirm the process is running the frozen defaults. `LoadConfig` accepts `PARTNER_TIMEOUT` only when it is greater than 0 and at most 5 s, default 2.5 s, and `REDIS_TIMEOUT` only when it is greater than 0 and at most 500 ms, default 50 ms (`internal/platform/config.go:53`, `internal/platform/config.go:58`, `internal/platform/config.go:78`, `internal/platform/config.go:93`). Config is loaded at `cmd/quotation-api/main.go:37`.
5. Check Redis. In the local Compose stack, run `docker compose exec redis redis-cli ping`. Failures appear in `cache_errors_total{operation="get"}` and `cache_errors_total{operation="set"}` (`internal/resilience/metrics.go:73-79`). A full Redis loss is §7.4. The local Redis has no persistence, so restoring it starts with a cold cache and a burst of partner calls (L1).

**Probable cause.** Three consecutive failures opened that partner's breaker (§4.3). A warm cache can keep serving that partner's valid quotes while the breaker is open, so a missing degraded block does not prove the breaker is closed. Cache hits are not counted in `partner_requests_total`, so a warm cache can also keep PartnerBreakerOpen from firing until the first miss.

**Action.**
1. Leave the breaker to probe. Do not restart `quotation-api` just to clear in-memory breaker state.
2. If Redis is down, quoting continues fail-open (§4.4, §7.4). Restore Redis; do not flush it during the incident. Expect a cold-cache burst after Redis returns (L1).
3. If PartnerTimeoutRatioHigh stays firing after the breaker closes, keep the partner under observation and open an escalation.
4. If `PARALLEL_AGGREGATION` is true and `partner-degrading` is under simultaneous timeout or breaker pressure, run `PARALLEL_AGGREGATION=false docker compose up -d --no-deps --force-recreate quotation-api`. Compose interpolates that variable from the shell (`docker-compose.yml:50`). Confirm `parallel_aggregation=false` on the startup line (`cmd/quotation-api/main.go:67-69`). The alert checks are the PromQL expressions in §6.1, and the partner p95 query is in §4.3; run them in Prometheus. No alert-rule file or dashboard is shipped.

**Recovery verification.** Use the latest `breaker_transition` log entry for that partner, or `increase()` of the transitions and rejected counters since the incident started. Do not use the cumulative counter totals, which retain earlier `half_open`→`closed` transitions. Recovery is a latest `half_open`→`closed` entry, rejected outcomes that have stopped increasing, and new traces with a successful client span to that partner.

**Escalation.** **Design decision:** escalate if PartnerBreakerOpen is still firing for the same partner 30 min after that alert starts firing. The rejection-ratio alert stays active for the whole sustained outage, so this rule matches an alert that has not cleared. Also escalate if QuoteAvailabilityBurn is firing, or if two partners have PartnerBreakerOpen at once. The escalation goes to the SRE on-call and the architecture owner.

**Do not.**
- Do not raise `PARTNER_TIMEOUT` above the frozen 2.5 s to hide the degradation.
- Do not serve an expired cache entry while the breaker is open.
- Do not disable the breaker or the fallback to restore a complete three-offer response.
- Do not put `driver.document`, `vehicle.plate`, `quote_id`, or the cache key into a dashboard query or a ticket.


## Disaster recovery topology, scenarios, and diagram

<a id="dr-detail"></a>

### 7.1 Reference Topology (Proposal)

All cloud resources in this section are **production design proposals**, not provisioned in the local PoC.

- **Active region:** **Azure Brazil South** (São Paulo), with **3 availability zones** — 2 `quotation-api` replicas across separate zones, Managed Redis with primary + replica across separate zones, Standard Load Balancer, 2 NAT Gateways for outbound partner calls, and append-only Blob Storage (ZRS) with locked WORM immutability policy.
- **DR region (pilot light):** **Azure Brazil Southeast** (Rio de Janeiro), **no availability zones** — pre-provisioned immutable WORM audit copy, replicated configuration/secrets/IaC/container images; compute, Redis, and observability scale up only during disaster failover or DR tests.
- **Open external items.** These checks are not done. DR must not be treated as ready until each one is closed.
  - **Open — Brazil Southeast access:** Brazil Southeast requires a Microsoft support ticket allowlist per subscription, validated by Microsoft engineering. This process dependency is still open.
  - **Open — partner egress during DR:** Azure Container Apps and NAT Gateway are not listed in Brazil Southeast. The pilot light therefore uses **VM or AKS** for `quotation-api`, and outbound traffic to partner insurers uses **Azure Firewall**, a **Standard Load Balancer outbound rule**, or a **public IP on the VM**. That DR egress path has not been verified against the partner insurers. §8.7 prices only the internet-bandwidth premise. Azure Firewall or NAT, Load Balancer, and public IP costs in the DR region during failover remain open, unpriced items.
  - **Service availability in DR:** The VM or AKS, firewall, load-balancer outbound, and public-IP options above are the recorded DR hosting choice. They remain a **proposal**.
  - **Cross-region audit replication:** Because Brazil South's default Azure paired region is South Central US (outside Brazil), replication to Brazil Southeast uses **custom-configured Object Replication** (not GRS). Object Replication requires **Blob versioning** on both accounts and **Change Feed** on the source; priority replication covers 99% of objects within **15 minutes**.
  - **Open — WORM immutability test:** The DR copy can carry its own WORM immutability policy **only if the audit trail is strictly append-only** (new blobs only, no overwrites, no deletion replication). The policy must be configured and **locked** on the destination account. The combined Object Replication + locked immutability flow has not been tested, so this item stays open.

### 7.2 RTO and RPO by Data Class

| Data Class | RPO | RTO | Justification |
|---|---|---|---|
| **Audit trail** (SUSEP, 5 years, non-rewritable) | Local: **0** (synchronous write to WORM before responding). Regional: **design target ≤ 15 min for 99% of objects** (priority replication; the remaining objects are reconciled after the source region recovers, and only if those source objects still exist). The replication-lag alert is a production proposal, not one of the three alerts in §6.1. | **≤ 4 h** on full region loss | Losing audit records is a regulatory violation (`docs/guia-sad.md`). The 15 min figure is the Object Replication priority target for 99% of objects, not a guarantee for every object. |
| **Redis cache** | **Full loss acceptable** (ephemeral, reconstructible) | **≤ 5 min** on replica failover; **≤ 15 min** on total loss (API fails open to partners) | Cache loss impacts cost and latency, not compliance. No cross-region replication and no disk snapshots (RDB/AOF) so the cache TTL `min(ceiling, valid_for_seconds)`, with default ceiling 300 s, remains the strict LGPD disposal boundary. |
| **Configuration & secrets** | **Last commit** / last replicated secret version | **≤ 4 h** | Stored in Git repository and replicated secret store (Key Vault) in DR region. |
| **Telemetry (metrics & traces)** | **Loss acceptable** in affected zone/region | **≤ 4 h** | Operational data, not business or regulatory data. |
| **Circuit breaker state** | **N/A** (in-process memory) | Replica restart | Every new process starts with a clean closed breaker state (§4.9). |

#### Synchronous 1-by-1 Audit Write vs. Batching

| Option | Local RPO | Write Cost Impact | Decision |
|---|---|---|---|
| **1 object per presented quote, written synchronously before responding** | **0** | 1 PUT per quote (2,640,000 quotes/month → USD 48.60/month across active + replication read + DR write, §8.3) | **Adopted** (production design; local PoC does not write audit, so it does not affect PoC p95/p99). |
| **Time-windowed batch writes** | Equal to batch interval (> 0) | Reduces PUT cost from USD 48.60/month to ~USD 0.49/month | **Documented alternative**; violates local RPO = 0, so rejected unless PUT costs alter the §8 verdict. |

### 7.3 WORM and LGPD Reconciliation

- **Audit trail (5 years):** Contains presented quotes and broker/customer traceability required by SUSEP. Retained for 5 years under locked WORM immutability (defended under **LGPD Art. 16, I** — compliance with legal/regulatory obligation; final legal confirmation tracked as an open item).
- **Redis cache (default ceiling 300 s):** Strictly volatile, no persistence, TTL ≤ the configured ceiling (default 300 s) and ≤ `valid_for_seconds`, satisfying LGPD minimization and disposal obligations (`docs/enunciado.md:346`).

### 7.4 Scenario (a): Total Loss of Redis

1. **Detection:** Redis health check fails and cache error/miss metrics spike.
2. **Immediate behavior:** `quotation-api` treats Redis failures as cache misses (fail-open, 50 ms client timeout, **A-05**) and routes requests directly to the per-partner circuit breakers (§4.4).
3. **Impact:** Cache hit rate drops to 0% (partner cost temporarily returns to R$ 316,800/month run rate); cold-cache burst can saturate `partner-degrading` (**L1**, §4.8), triggering 2.5 s timeouts and degraded HTTP 200 responses. **Which effect comes first:** the extra partner cost starts on the first uncached quote, because every miss is a paid partner call. Pushing `partner-degrading` past 5 concurrent calls comes later, and only if the cold-cache burst is large enough to exceed that concurrency (L1, `docker-compose.yml:194-196`).
4. **Recovery:** Managed Redis fails over to its zone-2 replica (**RTO ≤ 5 min**), or a clean Redis instance is provisioned (**RTO ≤ 15 min**) with no data restoration needed (cache warms organically). In the local Compose stack, start Redis again with `docker compose up -d --no-deps redis`, then run `docker compose exec redis redis-cli ping`. The cache is empty after that restart, because local Redis has no persistence (`docker-compose.yml:143`).
5. **Degraded-mode cost:** With the cache unavailable, partner queries return to the uncached run rate of **R$ 14,400/day** (`docs/enunciado.md:590`). A 15-minute total loss, at a uniform share of that daily volume, costs up to **R$ 150** in partner queries (15/1,440 × R$ 14,400). The monthly run rate while the cache stays down is **R$ 316,800**.
6. **What degrades and what stops:** Quoting continues. What degrades is latency and partner cost, and a cold-cache burst can produce partial responses when `partner-degrading` saturates. What stops is cache service: Redis GETs and SETs fail until Redis returns. Quote serving itself does not stop.

### 7.5 Scenario (b): One Partner Insurer Down for 6 Hours

1. **Detection:** 3 consecutive failures open that partner's circuit breaker (per replica); `circuit_breaker_state` transitions to `2` (open) and `circuit_breaker_transitions_total` increments.
2. **Immediate behavior:** All non-cached calls to the failing partner are short-circuited for 10 s windows (up to 3 half-open probes every 10 s per replica). Quotes continue returning **HTTP 200** with offers from the remaining 2 partners plus the `degraded` block (§4.5).
3. **Impact:** Valid cache entries (within the default ceiling of 300 s) for the failing partner continue to be served until they expire; after that window, quotes omit that partner. No cascading latency impact on healthy partners.
4. **Recovery:** Automatic — the first successful half-open probe after the partner recovers closes the breaker without manual intervention.
5. **Degraded-mode cost:** Six hours is one quarter of a business day. Uncached partner spend for that window at the full three-partner rate is **R$ 3,600** (6/24 × R$ 14,400). After cached entries for the failed partner expire (default ceiling 300 s), that partner is not called except for half-open probes, so paid calls fall to the two healthy partners: about **R$ 2,400** for the six hours, plus probes. With 2 replicas, 3 probes every 10 s for 6 hours is at most 2 × 3 × 2,160 = 12,960 probes, or **R$ 518.40**. These figures are calculations from the assignment volume and the frozen probe limits, not measurements.
6. **What degrades and what stops:** Quoting continues as HTTP 200 with the offers that are still available. What degrades is the response: after the default 300 s cache ceiling, the failed partner is omitted and the `degraded` block names it. What stops is ordinary traffic to that partner while its breaker is open; only half-open probes still call it.

### 7.6 Scenario (c): Zone Loss and Full Region Loss

- **Single availability zone loss (Brazil South):** Standard Load Balancer stops routing to the failed zone; the surviving `quotation-api` replica continues serving traffic, Managed Redis fails over to the surviving zone (≤ 5 min), and ZRS Blob Storage remains available with **RPO = 0**.
- **Full region loss (Brazil South):**
  1. Declare regional disaster and execute IaC to spin up `quotation-api` (VM or AKS), fresh Redis, and observability stack in **Brazil Southeast** using replicated container images and Key Vault secrets (**RTO ≤ 4 h**).
  2. Verify outbound partner connectivity via Azure Firewall / Standard LB outbound rule / public IP and confirm audit writes to the local locked WORM account.
  3. Switch DNS / Traffic Manager failover to Brazil Southeast.
  4. Reconcile any audit gap once Brazil South recovers. The regional design target is 99% of objects within 15 min. Reconciliation covers the rest only if the source objects still exist.
- **Degraded-mode cost:** A zone loss that keeps Redis available after failover (≤ 5 min) does not by itself remove the cache. If the cache is unavailable for those 5 minutes, uncached partner queries cost up to **R$ 50** (5/1,440 × R$ 14,400). A full region loss starts Brazil Southeast with a cold cache, so partner queries are all paid, up to **R$ 14,400/day**, until the cache warms. Quoting in Brazil South stops until DNS switches, so the cold cache receives traffic only after failover. Charging the uncached rate across the whole ≤ 4 h RTO gives a conservative upper bound of **R$ 2,400**, not a measurement of the warm-up alone. The steady hit rate assumed after the cache warms is **A-01** (30% requote within 300 s), not the synthetic load hit rate. Breakers on the new replicas start closed (`internal/resilience/breaker.go:52-59`).
- **What degrades and what stops:** On a single zone loss, quoting continues on the surviving replica; what stops is traffic to the failed zone, and Redis may degrade for up to 5 minutes during failover. On a full region loss, quoting in Brazil South stops until failover completes (RTO ≤ 4 h). After failover, quoting resumes in Brazil Southeast; what degrades is cost and latency while the new cache is cold.
- **Combined failover peak:** Cold cache, all queries paid, up to **R$ 14,400/day**. New replicas start with closed breakers, so the first calls are ordinary partner calls. After three consecutive failures, half-open probing can add up to **6 probes** against `partner-degrading`'s limit of 5 concurrent calls (3 probes per replica × 2 replicas).

### 7.7 Production Deployment Diagram (Proposal)

```mermaid
flowchart LR
  C[Insurance Brokers] --> DNS[DNS / Traffic Manager Failover - Proposal]
  subgraph BS["Azure Brazil South (Active, 3 AZs) - Proposal"]
    LB[Standard Load Balancer - Proposal]
    A1[quotation-api replica 1 - Zone 1]
    A2[quotation-api replica 2 - Zone 2]
    RP[(Managed Redis Primary - Zone 1)]
    RR[(Managed Redis Replica - Zone 2)]
    W[(WORM Audit Storage ZRS - Proposal)]
    OBS[Observability Stack - Proposal]
    NAT[2x NAT Gateways]
    LB --> A1
    LB --> A2
    A1 --> RP
    A2 --> RP
    RP -. zone replication .-> RR
    A1 --> W
    A2 --> W
    A1 --> NAT
    A2 --> NAT
  end
  subgraph BSE["Azure Brazil Southeast (Pilot Light, No AZs) - Proposal"]
    WDR[(Immutable WORM Copy - Proposal)]
    CFG[Config, Secrets, IaC & ACR Images - Proposal]
    DR[API on VM/AKS, Redis & Observability: started only on DR]
    OUT[DR Egress: Azure Firewall / LB Outbound / Public IP]
  end
  DNS --> LB
  DNS -. disaster failover .-> DR
  DR --> OUT
  OUT -.-> P
  W -. "Custom Object Replication (versioning + change feed)" .-> WDR
  NAT --> P[Partner Insurers]
```

### 7.8 DR Testing Cadence

- **Schedule:** **2 DR tests per year**, **4 hours each** (8 hours/year total — costed explicitly in §8.3 at USD 3.73/year).
- **Mandatory pre-production validation, still open:** Verify the Brazil Southeast subscription allowlist, verify partner egress during DR, and test append-only Object Replication into a **locked** WORM policy on the destination account before relying on DR in production.

## Alert queries, behavior notes, and parallelization operations

<a id="alert-queries"></a>

PartnerBreakerOpen, `for: 5m`:

```promql
(sum by (partner) (rate(partner_requests_total{job="quotation-api",outcome="rejected"}[5m])) / sum by (partner) (rate(partner_requests_total{job="quotation-api",outcome!="canceled"}[5m]))) > 0.5
and sum by (partner) (rate(partner_requests_total{job="quotation-api",outcome!="canceled"}[5m])) > 0.1
```

QuoteAvailabilityBurn, `for: 5m`:

```promql
(sum(rate(quotation_responses_total{job="quotation-api",outcome="refused"}[5m])) / sum(rate(quotation_responses_total{job="quotation-api"}[5m]))) > 0.05
and sum(rate(quotation_responses_total{job="quotation-api"}[5m])) > 0.1
```

PartnerTimeoutRatioHigh, `for: 10m`:

```promql
(sum by (partner) (rate(partner_requests_total{job="quotation-api",outcome="timeout"}[5m])) / sum by (partner) (rate(partner_requests_total{job="quotation-api",outcome=~"success|error|timeout"}[5m]))) > 0.05
and sum by (partner) (rate(partner_requests_total{job="quotation-api",outcome=~"success|error|timeout"}[5m])) > 0.1
```

**PartnerBreakerOpen behavior.** A normal open period lasts 10 s, then the next admitted call moves the breaker to half-open and a successful probe closes it (§4.3). That short burst of rejections cannot keep the rejection ratio above `0.5` for the 5 min `for` duration, so one normal opening does not fire the alert. During a sustained outage with traffic, each cycle is 10 s fully rejected plus at most 3 failed probes (§4.3). The rejection ratio stays high across those cycles, so the alert stays active for the whole outage. That persistence is what the 30 min escalation in §6.2 uses. The gauge `circuit_breaker_state` is context only: it publishes the recorded state and can stay `open` after the open timeout when a warm cache keeps hits away from the breaker (§4.3; `internal/resilience/metrics.go:102-147`). Cache hits are not counted in `partner_requests_total`. If the cache is warm and no request misses it, a stuck-open breaker produces `0/0` and the ratio alert does not fire. That is intended, because clients are still served from the cache. Detection then relies on the first miss, or on the `breaker_transition` log (`internal/resilience/log.go:13-27`). With no traffic there is nothing to alert on.

**PartnerTimeoutRatioHigh limits.** This alert is per partner. RNF-01 is the end-to-end p95 of `POST /quotes`. With sequential calls, every partner can stay under the timeout ratio while the quote p95 still exceeds 2.5 s. After the breaker opens, short-circuited calls are `outcome="rejected"` and leave the timeout-ratio denominator, so this alert can clear while the partner is still failing; PartnerBreakerOpen is the alert for that case. The partner p95 histogram stays a dashboard panel, not an alert: `http_client_request_duration_seconds` has buckets at 1 s and 2.5 s and none between them, so interpolated p95 is unreliable near the timeout. Normal `partner-slow` latency is 1500 ms plus up to 200 ms of jitter, so 1500–1700 ms (`docker-compose.yml:161-162`, `cmd/partner-mock/behavior.go:46-52`). That range interpolates to a p95 of 2.425 s (`docs/evidencias/baseline/prometheus-p95-per-partner-server-port.json`). The panel query remains `histogram_quantile(0.95, sum by (server_address, server_port, le) (rate(http_client_request_duration_seconds_bucket{job="quotation-api"}[5m])))` (`docs/evidencias/baseline/prometheus-queries.txt:63`).

Mandatory breaker panels: `circuit_breaker_state{partner="partner-flaky"}` and `sum by (partner, from, to) (circuit_breaker_transitions_total{partner="partner-flaky"})`. Both series are implemented (`internal/resilience/metrics.go:81-89`, `internal/resilience/metrics.go:102-147`). `increase()` and `changes()` stay supporting views (§4.3).

**Parallelization.** `WithParallel` is implemented and off by default. Each quote still sends at most one call to each partner. A cache hit sends no partner call in either mode (`internal/resilience/cache.go:86-90`). With fallback on and a cache miss, both modes call all three partners. With fallback off, the serial path stops at the first partner failure (`internal/quotation/service.go:123-125`), while `quotePartnersParallel` has already started every partner call (`internal/quotation/service.go:133-157`). Parallel fan-out does not add calls per quote. Under concurrent requests, every in-flight quote with a cache miss for `partner-degrading` that the breaker admits calls that partner at the same time, instead of only the fraction of quotes currently on that serial step, so that partner's in-flight count rises with the number of those admitted misses in flight. Its latency is the configured base plus jitter, plus degradation from the in-flight count (`cmd/partner-mock/behavior.go:47-62`). Degradation starts only after more than 5 in-flight calls and adds 300 ms per extra call, up to a 6000 ms cap (`cmd/partner-mock/behavior.go:54-62`, `cmd/partner-mock/config.go:107-109`, `docker-compose.yml:194-196`). The code has no per-partner concurrency cap (L1). What bounds a call is the 2.5 s client timeout (`internal/partner/client.go:37-38`, `cmd/quotation-api/main.go:75`), breaker admission that rejects when the breaker is open (`internal/resilience/quoter.go:83-92`), the half-open limit of 3 probes (`internal/resilience/breaker.go:114-119`), and a cache hit that never reaches the partner (`internal/resilience/cache.go:74-101`). The operator watches the documented PromQL expressions in §6.1 for PartnerTimeoutRatioHigh on `partner-degrading` and PartnerBreakerOpen, the partner p95 query in §4.3, and the refused ratio. Those names are queries in this document. The repository ships no Prometheus rule file and no Grafana dashboard (`deploy/prometheus/prometheus.yml` has no `rule_files`). If that pressure is the incident, run `PARALLEL_AGGREGATION=false docker compose up -d --no-deps --force-recreate quotation-api`. Compose reads `PARALLEL_AGGREGATION` from the shell environment (`docker-compose.yml:50`). An ordinary restart keeps the container environment. Confirm `parallel_aggregation=false` on the startup line (`cmd/quotation-api/main.go:67-69`). Stage 3, three runs on the target workstation at `0c0fd7c` with `WithParallel` on, recorded 0 partner timeouts and one `partner-flaky` closed→open transition per run, still open at the end of the run, the same breaker behavior as the sequential path (`docs/evidencias/stage3-parallel-report.md:35-37`, `docs/evidencias/stage3-parallel-report.md:41`, `docs/evidencias/stage3-parallel-report.md:59`). Under the standard load, throughput stays within run-to-run variation of stage 2, and load p95 and p99 were 1 to 7 ms above stage 2 in all three runs; three runs are not enough to claim a gain or a loss under load (`docs/evidencias/stage3-parallel-report.md:57`). The §6 alert thresholds stay unchanged.

## TTL change management detail

<a id="ttl-change-detail"></a>

`CACHE_TTL_CEILING` is a business parameter. The default ceiling is 300 s (§4.2).

- **Who approves.** A ceiling change needs the architecture owner and the operations owner. A value above 300 s is rejected at startup.
- **Hard limit.** `LoadConfig` accepts `CACHE_TTL_CEILING` only when it is greater than 0 and at most 300 s (`internal/platform/config.go:61`, `internal/platform/config.go:90`, `internal/platform/config.go:121-133`).
- **`valid_for_seconds` precedence.** The stored TTL is `min(ceiling, valid_for_seconds)`. A value ≤ 0 is not cached. If `valid_for_seconds` is above the ceiling, the ceiling wins (`internal/resilience/cache.go:169-178`).
- **Rollout.** The Compose service `quotation-api` does not currently pass `CACHE_TTL_CEILING` (`docker-compose.yml:41-50`). Add the variable to that service environment and recreate the container with `docker compose up -d quotation-api`. `docker compose restart` keeps the container's existing environment. Copy the `cache_ttl_ceiling` value from the startup line into the change record (`cmd/quotation-api/main.go:67-69`). Recreating the process resets the in-memory breakers to closed. Existing entries keep the TTL written at their SET. A cache hit does not renew the TTL: the Redis adapter only performs GET and SET (`internal/cache/redis.go:27-52`). New writes use the new ceiling. In production (§7.1), apply the same variable to both `quotation-api` replicas and recreate them.
- **Rollback.** Restore the previous `CACHE_TTL_CEILING` in Compose, recreate with `docker compose up -d quotation-api`, and confirm the startup line. Entries already written keep their previous TTL until they expire.
- **Key-prefix invalidation.** A TTL change does not invalidate entries. The prefix `quote:v1:` is hard-coded in `internal/quotation/cachekey.go:53`. A cache-key format change or a pricing-rule input change requires a code change that bumps the prefix from `v1` to `v2`, then a deploy (§4.4, L3). Old `quote:v1` entries expire on their own within at most 300 s at the default ceiling. A rollback to the previous version during that window can read unexpired old entries again. Local cleanup, if needed, is `SCAN` plus `DEL` of keys with the old prefix, and only in the disposable local Compose environment.
- **How to verify.** The hit-rate chart uses `sum by (partner) (rate(cache_requests_total{result="hit"}[5m])) / sum by (partner) (rate(cache_requests_total[5m]))`. A cumulative hit ratio is supporting only. Compare that rate before and after the change, watch `cache_errors_total`, and compare partner request volume. Both cache series are implemented (`internal/resilience/metrics.go:64-79`). Use production-like traffic, not the synthetic load (A-01). A lower ceiling should not increase partner errors. Redis starts the TTL at write time. The documented freshness gap is the partner timeout plus the Redis timeout, 2.55 s with the defaults (§4.4). On a cached response, compare `queried_at` with the response time: the age must stay within `valid_for_seconds` plus that bound. `queried_at` is stored as RFC 3339 without fractional seconds (`internal/resilience/cache.go:20`, `internal/resilience/cache.go:152`), so the measured age can exceed that bound by less than 1 s even when Redis behaves as designed. Lowering the ceiling does not rewrite existing entries. They remain readable until their original TTL expires, up to the previous ceiling. If the reduction is required for privacy, disposal is not immediate.
- **Business and regulatory note.** An expired quote is never served, including while the breaker is open (§4.4). The cache TTL is the LGPD disposal period. It is separate from the 5-year audit retention (§7.3).

## Break-even and payback table

<a id="payback-table"></a>

### 8.6 Break-Even Hit Rate, Payback Period, and Hosting Verdict

Two distinct financial questions are answered separately:
1. **Break-even hit rate (`h*`):** Minimum hit rate needed for monthly partner savings to cover the additional monthly cloud infrastructure cost (R$ 2,198.68–2,403.02/month):
   `h* = Additional monthly cost ÷ R$ 316,800 = 0.0069 to 0.0076` (**~0.7% to 0.8%**). The unrounded quotients are 2,198.68 / 316,800 = 0.006940 and 2,403.02 / 316,800 = 0.007585.
2. **Payback period (in months):** Infrastructure is recurring, so the monthly savings must first cover the monthly infrastructure. The remaining savings recover the one-off build cost:
   `Payback = build one-off ÷ (monthly savings − monthly infrastructure)`.
   Infra-only break-even stays ~0.7%–0.8%. The table below uses the build range from §8.5 and the monthly infrastructure range R$ 2,198.68–2,403.02.

| Assumed Hit Rate (`h`) | Monthly Savings | Break-Even Hit Rate (`h*`) | Payback Period (Months) |
|---|---:|---:|---:|
| 5% | R$ 15,840 | 0.0069 – 0.0076 (~0.7%–0.8%) | **10.38 – 38.15 months** |
| 20% | R$ 63,360 | 0.0069 – 0.0076 (~0.7%–0.8%) | **2.31 – 8.41 months** |
| **30% (A-01)** | **R$ 95,040** | **0.0069 – 0.0076 (~0.7%–0.8%)** | **1.53 – 5.53 months** |
| 40% | R$ 126,720 | 0.0069 – 0.0076 (~0.7%–0.8%) | **1.14 – 4.12 months** |

Low end = build low R$ 141,586.99 ÷ (savings − infrastructure low R$ 2,198.68). High end = build high R$ 512,635.10 ÷ (savings − infrastructure high R$ 2,403.02). At 30%: 141,586.99 / (95,040 − 2,198.68) = 1.53 months, and 512,635.10 / (95,040 − 2,403.02) = 5.53 months. At 5%: 141,586.99 / (15,840 − 2,198.68) = 10.38 months, and 512,635.10 / (15,840 − 2,403.02) = 38.15 months. At 20%: 141,586.99 / (63,360 − 2,198.68) = 2.31 months, and 512,635.10 / (63,360 − 2,403.02) = 8.41 months. At 40%: 141,586.99 / (126,720 − 2,198.68) = 1.14 months, and 512,635.10 / (126,720 − 2,403.02) = 4.12 months.

#### Total Monthly Comparison (Cloud vs. On-Premise)

| Option | Min (R$/month) | Max (R$/month) |
|---|---:|---:|
| Cloud Azure — infrastructure only (5-year monthly average) | 2,233 | 2,395 |
| **Cloud Azure — with estimated operations (ASSUMPTION)** | **4,233** | **8,395** |
| **Equivalent On-Premise — with operations (ASSUMPTION)** | **15,500** | **43,000** |

- **Rounding:** The 5-year monthly averages are the Year 5 BRL totals divided by 60 and rounded to the nearest real: 133,960 / 60 = 2,232.67 → **2,233**, and 143,729 / 60 = 2,395.48 → **2,395**. Adding the operations assumption to those rounded averages gives 2,233 + 2,000 = **4,233** and 2,395 + 6,000 = **8,395**.
- **Verdict:** **Cloud Azure (Brazil South active + Brazil Southeast pilot light)** is financially superior under current assumptions, costing **R$ 4,233–8,395/month** (with operations) versus **R$ 15,500–43,000/month** on-premise. The cache breaks even against cloud infrastructure at **~0.7%–0.8% hit rate**. Including the one-off build **ASSUMPTION**, payback at the 30% A-01 premise is **1.53–5.53 months**. Across the 5%–40% sensitivity range, that build-inclusive payback is **1.14–38.15 months**.
- **Region recovery.** A zone loss with the cache unavailable for 5 minutes costs up to **R$ 50** in partner queries. A full region loss has a conservative upper bound of **R$ 2,400** in uncached partner queries across the ≤ 4 h RTO (§7.6). Pilot-light tests add **USD 3.73/year**. These are temporary recovery costs. They do not change the hosting verdict. Adding the R$ 2,400 region-recovery upper bound to the high build investment gives 512,635.10 + 2,400 = R$ 515,035.10. At the A-01 30% premise, the high-end payback becomes 515,035.10 / (95,040 − 2,403.02) = **5.56 months**, compared with 5.53 months in the base case without region recovery. The steady-state cloud-versus-on-premise comparison stays in favor of cloud.
- **Hybrid.** Hybrid hosting is discarded because it combines both cost bases, the on-premise estimate and the cloud infrastructure, plus integration costs, and no separate hybrid quote was prepared (§5.1). It does not enter this spreadsheet.
- **Breaker limit.** The breaker lives in the memory of each replica (§4.9), so a partner can receive up to 2× the probe calls when both replicas probe.
- **Reversal trigger:** If real vendor quotes for an equivalent two-site on-premise setup with 5-year WORM and operations come in below **~R$ 8,400/month**, this hosting verdict reverses and §5.1 must be revisited.

