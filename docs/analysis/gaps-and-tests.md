# Four gaps and the existing tests that pin current behavior (plan #5)

Analyzed at commit `0db02d3` (main). The application code and tests are identical to the base commit `cbc3c1e`. This document only records the analysis; no code or test was changed.

## 1. Gap → code → related existing tests

The table follows the four gaps in the order and grouping of `docs/enunciado.md:184-200`.

| Gap | Where in the code | Current behavior | Related existing tests |
|---|---|---|---|
| 1. No timeout on partner calls (mandatory) | `internal/partner/client.go:27-29`; request at `internal/partner/client.go:39-48` | `NewClient` builds an `http.Client` without `Timeout`, which means no timeout. The request is bound only to the caller's context. No circuit breaker sits in front of the call. Failures are reported as `*partner.Error` with the partner, status and reason (`internal/partner/client.go:51-58,69-77`). | `TestQuoteHonoursCancellation`, `TestQuoteIdentifiesThePartnerThatFailed`, `TestQuoteReadsThePartnerResponse`, `TestQuoteFailsOnUnreadableResponse` (`internal/partner/client_test.go`). The smoke tests in `cmd/partner-mock/feasibility_test.go` simulate a breaker on the default partner profiles without a cache and without the load generator (`cmd/partner-mock/feasibility_test.go:54-109,128-154`); they show that these profiles allow a breaker to open. |
| 2. Serial aggregation (optional bonus) | `internal/quotation/service.go:29-36` | The loop calls the partners one after another, so the latency of a quote is the sum of the three calls. Parallelizing these calls is the optional bonus (`docs/enunciado.md:198-200,395-399`). | `TestQuoteCallsThePartnersSerially` (`internal/quotation/service_test.go`). |
| 3. All or nothing (mandatory) | `internal/quotation/service.go:31-34`; `internal/quotation/handler.go:62-66,72-82` | The first error returns `Response{}, err` and discards the quotes already collected. Only when every partner responds are the collected quotes sorted by ascending premium and returned (`internal/quotation/service.go:38-40`). The handler turns any service error into 502. `Response` has no field describing a degraded response (`internal/quotation/request.go:64-68`). | `TestOnePartnerDownBringsDownTheWholeRequest`, `TestQuoteAggregatesTheThreePartnersSortedByPremium` (`internal/quotation/service_test.go`); `TestQuotesResponds502WithTheNameOfThePartnerThatWentDown`, `TestQuotesReturnsAggregatedQuotes` (`internal/quotation/handler_test.go`). |
| 4. No cache and no business instrumentation (mandatory) | **Cache:** `cmd/quotation-api/main.go:32-35`; `internal/platform/config.go:38-52`; `docker-compose.yml:41-60,133-138`<br><br>**Instrumentation:** `internal/platform/telemetry.go:27-96`; `cmd/quotation-api/main.go:27,39`; `internal/partner/client.go:28` | **Cache:** The API wires `partner.NewClient()` directly into the service, so every request calls the partners. A Redis server runs without persistence, but the API neither receives its address nor depends on it, and the module has no Redis client.<br><br>**Instrumentation:** The OpenTelemetry SDK is already initialized and exports traces and metrics (metrics every 10 seconds, `internal/platform/telemetry.go:23`). Instrumentation is limited to incoming HTTP (`InstrumentHandler`, `internal/platform/telemetry.go:84-92`), outgoing HTTP (`InstrumentTransport`, `internal/platform/telemetry.go:94-96`) and the Go runtime (`internal/platform/telemetry.go:69`). There are no metrics or trace markers for circuit breaker state, cache hits and misses, or domain-level partner latency. The planned additions are listed below. | **Cache:** No existing test covers a cache. `TestBrokerGoesInThePartnerRequest` shows that the broker is sent to the partner, which is why the cache key must contain the broker (`docs/enunciado.md:84`). `TestQuotesRejectsRequestWithoutTenant` and `TestQuotesRejectsUnknownBroker` show that broker validation happens before any partner call; with a cache, it must likewise happen before any cache lookup. `TestNormalizeFillsDefaultsAndTidiesUp` fixes request normalization.<br><br>**Instrumentation:** `TestTelemetryIsOnByDefault`, `TestTelemetryReadsTheStandardOTelVariables`, `TestTelemetryCanBeTurnedOff`, `TestTelemetryOffSkipsEndpointValidation` (`internal/platform/config_test.go`). None of them checks business metrics. |

The server in `cmd/quotation-api/main.go:37-41` sets `ReadHeaderTimeout` for incoming requests; it does not limit calls from the API to the partners.

### Planned telemetry

Design decision for the new instrumentation, on top of the existing generic telemetry, which stays unchanged (`docs/enunciado.md:104`):

- A gauge for the circuit breaker state, `circuit_breaker_state` (label `partner`; 0 closed, 1 half-open, 2 open), and a counter for transitions, `circuit_breaker_transitions_total`, labeled by partner, `from` and `to` (`from` and `to` are `closed`, `open` or `half_open`). The transition counter can be read directly as a raw series, because `increase()` can miss a series that first appears with the value 1.
- Trace attributes marking a short-circuited request and a cache hit, also on the root span of the request (`docs/enunciado.md:377-382`).
- Counts of cache hits and misses, `cache_requests_total` (labels `partner` and `result`: `hit` or `miss`), and counts of Redis errors, `cache_errors_total` (label `operation`: `get` or `set`).
- Counts of partner outcomes, `partner_requests_total`, labeled by `partner` and `outcome`: `success`, `error`, `timeout`, `rejected` or `canceled`. A call rejected by the circuit breaker is counted only as `partner_requests_total{outcome="rejected"}`; there is no separate rejection counter. If the call returns an error and the caller's context is canceled or its deadline has passed (`ctx.Err() != nil`), the outcome is counted as `canceled` and does not change the breaker state (`docs/sad.md:221, docs/sad-appendix.md:50`). A successful call stays `success` even if the caller's context ends at the same moment. A cache hit does not increment `partner_requests_total` and does not set `partner.outcome` on the `resilience.quote` span.
- The response counter `quotation_responses_total{outcome=complete|partial|refused}`. A degraded response is counted as `quotation_responses_total{outcome="partial"}`; the metric has no `degraded` label.
- Each circuit breaker transition writes one INFO `slog` record, `breaker_transition`, with `partner`, `from`, `to`, `calls_sent` and `half_open_probes`, plus `trace_id` and `span_id` when the context has an active span (`docs/sad-appendix.md:98`). `calls_sent` is the per-partner monotonic counter of calls actually sent to that partner since process start (timeouts and cancellations after sending included; cache hits, short-circuits, and cancellations or caller deadlines before sending excluded). Its 1:1 mapping to the partner-mock `X-Partner-Seq` is an approximation: it is a per-partner count, not an ordering of log lines against sequence numbers. The mapping holds in the official runs, which use local HTTP/1.1 and have no write failures, and only when `quotation-api` and the partner mocks start together and no other client calls the partners, as in `make down && make reproduce`; it may diverge on connection failures. `half_open_probes` is the number of probes admitted and sent during the half-open period, including probes later canceled by the caller and excluding probes canceled before sending, which release their probe slot; it resets at the start of each period, set when leaving `half_open`, and 0 for other transitions.
- **Design decision — counting sent calls.** `calls_sent` and, for a half-open probe, `half_open_probes` are counted with the `WroteHeaders` callback of `net/http/httptrace`; writing the request headers defines a call as sent (`docs/sad-appendix.md:52,98`). The decorator attaches the trace to the per-call context it passes to the partner client, so the `quotation.Quoter` interface (`internal/quotation/service.go:20-22`) does not change, and the trace composes with the existing OpenTelemetry HTTP instrumentation. The callback can fire more than once per call, but `sync.Once` counts the call only once. Callbacks can run concurrently with the request or after it returns: the sent flag is set atomically, and each probe is bound to the breaker generation in which it was admitted, so it is never counted in another generation and its slot is released exactly once. If the hook never fires, the probe does not count in `half_open_probes`, and its slot is released once when the call returns. Both counters are atomic or guarded by the breaker lock. A dial failure or a timeout before the headers are written does not increment `calls_sent` or `half_open_probes`, but the outcome is still `error` or `timeout` and counts as a breaker failure.
- The request root span carries `cache.result` (`all_hit`, `partial` or `none`), `cache.hits`, `cache.skipped` (boolean), `circuit_breaker.short_circuited_count` and `quotation.outcome`. On each `resilience.quote` span, `circuit_breaker.state` is the string `closed`, `open` or `half_open` read at admission (the admission that ends the open period records `half_open`, `docs/sad.md:205, docs/sad-appendix.md:93`), and `circuit_breaker.short_circuited` is a boolean. Redis creates no spans.
- None of these business instruments declares a unit, so the Collector exports the Prometheus names listed here.
- Partner latency reusing the existing `http_client_request_duration_seconds` metric, as permitted by `docs/enunciado.md:383-385`, grouped by `server_address` and `server_port`. Grouping by both separates the partners in Compose and when the API runs on the host, where the partners are `localhost:9001` to `localhost:9003` (`internal/platform/config.go:42-44`). Short-circuited requests do not produce this HTTP client metric.

Personal documents, license plates, `quote_id` and cache keys must not appear in spans or metrics (`docs/enunciado.md:387-390`). Metrics are exported every 10 seconds (`internal/platform/telemetry.go:23,56-58`) and Prometheus scrapes every 5 seconds (`deploy/prometheus/prometheus.yml:11`). A short half-open state can therefore be missed by the state gauge, which is why transitions are also counted. Measurements should wait at least one export interval after the load ends.

## 2. Tests that pin the current behavior

All four tests build the service with `NewService(threePartners, quoter)`, directly or through `testAPI` (`internal/quotation/handler_test.go:19-21`).

| Test | What it asserts | Conflict |
|---|---|---|
| `TestOnePartnerDownBringsDownTheWholeRequest` (`internal/quotation/service_test.go:100-116`) | With partner-flaky failing with 503, the request must return an error (`:104-106`; otherwise the failure message says there is a fallback where there should be none). The error must be a `*partner.Error` naming partner-flaky (`:108-111`), and partner-flaky must be the last partner called (`:113-115`). | The required fallback, which returns the quotes of the partners that did respond. If the fallback were always enabled, this test would fail. |
| `TestQuotesResponds502WithTheNameOfThePartnerThatWentDown` (`internal/quotation/handler_test.go:95-110`) | With partner-flaky failing, `POST /quotes` responds 502 (`:99-101`) and the error body names partner-flaky (`:103-109`). | A degraded response with HTTP 200 conflicts with this test if enabled by default. |
| `TestQuoteCallsThePartnersSerially` (`internal/quotation/service_test.go:83-98`) | Each partner takes 40 ms; the whole quote must take at least three times that delay (`:92-94`), and the peak number of concurrent partner calls must be exactly 1 (`:95-97`). | The optional parallelization bonus, which calls the partners concurrently. |
| `TestQuoteAggregatesTheThreePartnersSortedByPremium` (`internal/quotation/service_test.go:62-81`) | When all partners respond, there is no error and exactly 3 quotes (`:69-71`), ordered by ascending premium: partner-flaky, partner-degrading, partner-slow (`:72-77`), with `tenant_id` corretora-a (`:78-80`). | It does not forbid partial responses when a partner fails, but it requires three quotes on a fully successful request. A cache or a degraded response must not change the complete response. |

## 3. Tests and behavior to preserve

| Test | What it asserts | Why it must remain valid |
|---|---|---|
| `TestQuoteHonoursCancellation` (`internal/partner/client_test.go:88-100`) | If the caller's context is cancelled, the partner call returns an error. | Adding a timeout must keep propagating cancellation from the caller. |
| `TestBrokerGoesInThePartnerRequest` (`internal/quotation/service_test.go:118-144`) | The same quote sent by two different brokers produces different partner requests (`:129-132`); the request carries the `broker` and the vehicle (`:138-143`). | Quotes depend on the broker, so the cache key must include the broker. |
| `TestQuotesRejectsRequestWithoutTenant` (`internal/quotation/handler_test.go:51-61`) | A missing `X-Tenant-Id` returns 400 and no partner is called. | Tenant validation happens before any partner or cache access. |
| `TestQuotesRejectsUnknownBroker` (`internal/quotation/handler_test.go:63-73`) | A broker that is not enabled returns 403 and no partner is called. | Only enabled brokers may reach the partners or the cache. |
| `TestQuotesReturnsAggregatedQuotes` (`internal/quotation/handler_test.go:33-49`) | A valid request returns 200 with 3 quotes and the correct `tenant_id`. | The successful HTTP contract stays the same. |
| `TestQuoteReadsThePartnerResponse` (`internal/partner/client_test.go:20-55`) | The client posts JSON with the broker to `/quotes` and reads the partner's quote. | The partner request and the premium returned by the partner stay the same. |
| `TestQuoteIdentifiesThePartnerThatFailed` (`internal/partner/client_test.go:57-75`) | A 503 becomes a `*partner.Error` naming the partner and the status. | Timeouts and circuit breakers need to preserve which partner failed. |
| `TestQuoteFailsOnUnreadableResponse` (`internal/partner/client_test.go:77-86`) | An unreadable partner response is an error. | An unreadable response must still be treated as a failure and never cached as a quote. |
| `TestNormalizeFillsDefaultsAndTidiesUp` (`internal/quotation/request_test.go:5-23`) | Sets the default coverage, uppercases the plate and trims the document. | The cache key is built from the normalized request. |
| `TestNormalizeRejectsIncompleteRequest` (`internal/quotation/request_test.go:25-52`) | Rejects incomplete requests. | Invalid requests must be rejected before reaching the cache or the partners. |
| `TestQuotesRejectsInvalidBody` (`internal/quotation/handler_test.go:75-93`) | Malformed, incomplete and unknown-field bodies return 400. | The input validation contract stays the same. |

All tests in sections 2 and 3 must remain unchanged and green. Abbreviated references such as `:104-106` refer to the file named at the start of the same table row.

The fake `fakeQuoter` (`internal/quotation/service_test.go:32-56`) records calls and requests and tracks concurrency. It implements `quotation.Quoter` (`internal/quotation/service.go:20-22`) and can serve as a model for new tests.

### Full list of existing tests

Enumerated with `go test ./... -list .`. 64 top-level tests. `cmd/quotation-api` has no test files.

#### `cmd/loadgen/config_test.go`

| Test | Line | What it checks |
|---|---|---|
| `TestDefaultsReproduceTheScenarioWithNoArguments` | 13 | Without arguments, uses the default endpoint and broker and a load large enough to reproduce the scenario, with a baseline phase. |
| `TestEnvironmentPointsTheRunAndFlagsWin` | 38 | Reads the endpoint and broker from the environment; command-line flags override them. |
| `TestFlagsShapeTheRun` | 65 | Command-line flags set the parameters of the run. |
| `TestInvalidRunIsRefusedInsteadOfMeasuringNothing` | 84 | Rejects invalid configurations instead of running a load that measures nothing. |

#### `cmd/loadgen/report_test.go`

| Test | Line | What it checks |
|---|---|---|
| `TestSummaryCountsSuccessesAndTimesEveryRequest` | 27 | The summary counts successes and computes success rate, maximum, median and throughput. |
| `TestFailuresAreGroupedByCauseAndOrderedByWeight` | 47 | Groups failures by cause and orders the groups by number of failures. |
| `TestPercentileNeverInterpolates` | 73 | Percentiles return an observed value without interpolation; an empty phase gives zero. |
| `TestReportPutsBaselineAndLoadSideBySide` | 90 | Prints the baseline and load phases and their comparison. |
| `TestReportWithoutBaselineDoesNotCompare` | 119 | Omits the comparison when no baseline phase was run. |
| `TestUnreachableEnvironmentIsNotAResult` | 130 | A run with no answer means the environment is unavailable; an API answering 502 still makes the run valid. |
| `TestDurationsAreReadableInTheReport` | 147 | Formats durations in a readable way in the report. |

#### `cmd/loadgen/run_test.go`

| Test | Line | What it checks |
|---|---|---|
| `TestLoadPhaseHoldsTheConfiguredNumberOfRequestsInFlight` | 70 | The load phase sends all planned requests and reaches exactly the configured concurrency. |
| `TestBaselinePhaseSendsOneRequestAtATime` | 90 | The baseline phase sends its requests one at a time. |
| `TestFailureKeepsItsLatencyAndBlamesThePartner` | 105 | A 502 counts as a failure, keeps its latency and is attributed to the partner named by the API. |
| `TestRequestBeyondTheTimeoutIsAFailureOfTheRun` | 135 | A request exceeding the load generator's timeout is recorded as a timeout failure. |
| `TestRequestsCutShortByTheEndOfTheRunAreNotCounted` | 153 | Requests still unanswered when the run ends are not counted as results. |
| `TestEveryRequestIdentifiesTheBrokerAndRotatesTheQuotes` | 175 | Every request sends the broker header, and the generated quotes rotate evenly. |
| `TestGeneratedQuoteIsAValidRequest` | 207 | The generated quote bodies are valid requests for the API. |

#### `cmd/partner-mock/behavior_test.go`

| Test | Line | What it checks |
|---|---|---|
| `TestFailuresAreIdenticalAcrossRuns` | 32 | The same seed produces the same sequence of partner failures. |
| `TestDifferentSeedChangesTheSequence` | 43 | A different seed changes the sequence of partner failures. |
| `TestObservedFailureRateStaysCloseToTheConfiguredOne` | 57 | The observed failure rate stays close to the configured rate. |
| `TestFlakyProfileProducesBursts` | 72 | The flaky partner profile produces bursts of consecutive failures. |
| `TestRateZeroNeverFailsAndRateOneAlwaysFails` | 93 | A failure rate of zero never fails, and a rate of one always fails. |
| `TestJitterStaysWithinTheRange` | 110 | Latency jitter stays within the configured range. |
| `TestDegradationOnlyStartsAboveTheThreshold` | 130 | The degrading partner adds latency only above the configured concurrency threshold. |
| `TestDegradationIsOffWhenTheThresholdIsZero` | 161 | Setting the degradation threshold to zero disables degradation. |
| `TestAdmitCountsInFlightRequests` | 168 | The mock numbers incoming requests and tracks how many are in flight. |
| `TestQuoteIsStablePerRequest` | 187 | The same request to a partner produces a stable quote. |
| `TestDifferentPartnersQuoteDifferently` | 214 | Different partners produce different quotes for the same request. |

#### `cmd/partner-mock/config_test.go`

| Test | Line | What it checks |
|---|---|---|
| `TestDefaultConfigIsAWellBehavedPartner` | 12 | Without configuration, the mock has no latency, failures or degradation. |
| `TestConfigReadsTheFullProfile` | 32 | The mock reads every partner profile setting from the environment. |
| `TestInvalidConfigFailsInsteadOfFallingBackToTheDefault` | 68 | The mock rejects invalid configuration instead of falling back to defaults. |

#### `cmd/partner-mock/feasibility_test.go`

| Test | Line | What it checks |
|---|---|---|
| `TestFeasibilityBreakersOpenOnTheDefaultProfile` | 128 | Each simulated breaker policy opens within the expected number of requests on the default flaky profile. |
| `TestFeasibilityBreakersCloseAgain` | 144 | Each simulated breaker policy closes again after opening on the default profile. |
| `TestFeasibilityBurstIsWhereTheDocsSayItIs` | 156 | The longest burst is 9 consecutive failures, at sequences 49 to 57. |

#### `cmd/partner-mock/main_test.go`

| Test | Line | What it checks |
|---|---|---|
| `TestQuoteRespondsWithAQuoteWhenThePartnerIsHealthy` | 21 | A healthy mock partner responds with a quote. |
| `TestQuoteFailsWithTheConfiguredStatus` | 50 | A failing mock partner responds with the configured HTTP status. |
| `TestQuoteAppliesTheProfileLatency` | 69 | The mock applies the latency of its profile. |
| `TestQuoteGivesUpWhenTheClientGivesUp` | 86 | The mock stops waiting when the client cancels the request. |
| `TestHealthzIgnoresTheProfile` | 106 | The mock's health endpoint ignores latency and failure settings. |
| `TestConfigExposesTheEffectiveProfile` | 123 | The mock's configuration endpoint exposes the effective profile. |

#### `internal/partner/client_test.go`

| Test | Line | What it checks |
|---|---|---|
| `TestQuoteReadsThePartnerResponse` | 20 | The client posts JSON with the broker to /quotes and reads the partner's quote. |
| `TestQuoteIdentifiesThePartnerThatFailed` | 57 | A 503 from a partner becomes a partner error naming that partner and the status. |
| `TestQuoteFailsOnUnreadableResponse` | 77 | An unreadable partner response is an error. |
| `TestQuoteHonoursCancellation` | 88 | A cancelled context interrupts the partner call. |

#### `internal/platform/config_test.go`

| Test | Line | What it checks |
|---|---|---|
| `TestDefaultConfigPointsAtTheComposeEnvironment` | 12 | Default configuration uses port 8080, the three Compose partners and the two default brokers. |
| `TestConfigReadsPartnersAndTenantsFromTheEnvironment` | 34 | Reads port, partners and brokers from the environment. |
| `TestTelemetryIsOnByDefault` | 56 | Telemetry is enabled by default. |
| `TestTelemetryReadsTheStandardOTelVariables` | 68 | Reads the standard OpenTelemetry environment variables. |
| `TestTelemetryCanBeTurnedOff` | 83 | OTEL_SDK_DISABLED turns telemetry off. |
| `TestTelemetryOffSkipsEndpointValidation` | 94 | Skips validation of the collector endpoint when telemetry is off. |
| `TestInvalidConfigFails` | 103 | Rejects invalid API configuration. |

#### `internal/quotation/handler_test.go`

| Test | Line | What it checks |
|---|---|---|
| `TestQuotesReturnsAggregatedQuotes` | 33 | A valid request returns 200 with three quotes and the broker identifier. |
| `TestQuotesRejectsRequestWithoutTenant` | 51 | A request without X-Tenant-Id returns 400 and calls no partner. |
| `TestQuotesRejectsUnknownBroker` | 63 | A broker that is not enabled returns 403 and calls no partner. |
| `TestQuotesRejectsInvalidBody` | 75 | Malformed, incomplete and unknown-field bodies return 400. |
| `TestQuotesResponds502WithTheNameOfThePartnerThatWentDown` | 95 | A failing partner makes the API return 502 naming that partner. |
| `TestHealthz` | 112 | The API health endpoint returns 200. |

#### `internal/quotation/request_test.go`

| Test | Line | What it checks |
|---|---|---|
| `TestNormalizeFillsDefaultsAndTidiesUp` | 5 | Normalization sets the default coverage, uppercases the plate and trims the document. |
| `TestNormalizeRejectsIncompleteRequest` | 25 | Normalization rejects incomplete requests. |

#### `internal/quotation/service_test.go`

| Test | Line | What it checks |
|---|---|---|
| `TestQuoteAggregatesTheThreePartnersSortedByPremium` | 62 | Returns three quotes sorted by ascending premium and keeps the broker identifier. |
| `TestQuoteCallsThePartnersSerially` | 83 | Calls partners one at a time, with a concurrency peak of 1. |
| `TestOnePartnerDownBringsDownTheWholeRequest` | 100 | One failing partner fails the whole request and stops calls to later partners. |
| `TestBrokerGoesInThePartnerRequest` | 118 | Sends the broker to the partner, so different brokers produce different requests. |

## 4. Other facts

- **Load generator success rule.** `Result.OK()` returns true only for HTTP 200 (`cmd/loadgen/run.go:26`). A degraded response with any other status would be counted as a failure. Conversely, the load generator counts partial HTTP 200 responses as successes (`cmd/loadgen/run.go:26`, `cmd/loadgen/report.go:44-51`) and cannot distinguish them from complete HTTP 200 responses. The "after" report must therefore show degraded responses next to the success rate. `cmd/loadgen/` must not be changed (`docs/enunciado.md:33`).
- **Dependencies.** `go.mod:5-14` requires the Redis client and the OpenTelemetry libraries. There is no circuit breaker library. The choice of circuit breaker library is left to the solution and must be justified in the SAD (`docs/enunciado.md:74`).
- **Redis in Docker Compose.** The `quotation-api` environment now includes `REDIS_ADDR` and `PARALLEL_AGGREGATION` (`docker-compose.yml:41-50`). It depends on the three partners, Redis, and the collector (`docker-compose.yml:51-65`). The `redis` service starts with persistence disabled (`docker-compose.yml:138-143`).
- **Planned Redis wiring (design decision).** Connecting the API to Redis is part of the delivery (`docs/enunciado.md:69,293-294`), and moderate changes to Compose are allowed (`docs/enunciado.md:31,174`). The implementation will add `REDIS_ADDR: "redis:6379"` to the `quotation-api` environment (`docker-compose.yml:41-48`). `internal/platform/config.go` will read `REDIS_ADDR` with the default `localhost:6379`, for `make run` on the host (`Makefile:51-53`, `docker-compose.yml:139-140`). `quotation-api` will also get `depends_on` → `redis` → `condition: service_started` with `required: false` (`docker-compose.yml:49-60`); the API starts fail-open if Redis is unhealthy, and `make reproduce` still uses `--wait`. Redis already has a health check (`docker-compose.yml:141-145`) and keeps persistence disabled. The partner profiles stay unchanged (`docs/enunciado.md:78-81`, `docker-compose.yml:147-191`). The dependency only affects startup: Redis calls will have a short timeout, and on a Redis error the API will call the partners. `/healthz` stays a process-only health check (`internal/quotation/handler.go:32-34`), so losing Redis does not mark the API as down. `REDIS_ADDR` only sets the address; the cache is still turned on by `WithCache`.
- **Cache key.** The key must contain at least the broker and the normalized identification of the quoted risk (`docs/enunciado.md:84,331-334`). Design decision (see `docs/sad.md` §4.4): the cache is per partner, with one decorator instance per partner, built with the partner's name. `PartnerRequest` is exported (`internal/quotation/cachekey.go:13-16`), and `quotation.CacheIdentity` reads the broker and the normalized risk from that typed request (`internal/quotation/cachekey.go:20-31`). The key is `quote:v1:{tenant}:{partner}:{sha256(normalized_risk)}`, using the normalized request (`internal/quotation/request.go:10-57`). If the broker is empty, the cache is skipped, with neither a read nor a write.
- **Cache TTL (SAD).** A cached successful quote expires after `min(ceiling, valid_for_seconds)`, using `valid_for_seconds` from the partner response (`internal/partner/client.go:25`). The ceiling comes from `CACHE_TTL_CEILING` in `platform.Config` (default 300 s) and is passed to `WithCache` in `cmd/quotation-api/main.go`. `CACHE_TTL_CEILING` uses Go duration syntax and must be greater than 0 and at most 300 s; an empty or unset value uses the default, and any other invalid value makes `LoadConfig` fail at startup (`docs/sad.md:224,236,244, docs/sad-appendix.md:139`). If `valid_for_seconds` is missing or less than or equal to 0, the quote is not cached: no SET. The Redis TTL clock starts at the write and does not subtract the time since the partner responded.
- **Configuration.** `internal/platform/config.go:65-102` reads the port, partners, tenants, telemetry, timeout, breaker, cache TTL, Redis, and `PARALLEL_AGGREGATION`. Planned single configuration source (`docs/sad.md` §4.2): `platform.Config` will add the fields below, loaded by `LoadConfig` and passed on by `cmd/quotation-api/main.go`. `LoadConfig` validates them: an empty or unset variable uses the default, and a non-empty invalid value fails at startup. Durations use Go duration syntax and must be greater than zero, as must the integer values; `PARTNER_TIMEOUT` must also be at most 5 s, `REDIS_TIMEOUT` at most 500 ms, and `CACHE_TTL_CEILING` at most 300 s (`docs/sad.md:240,244-245`), and `REDIS_ADDR` must be a non-empty `host:port`.

| Config field | Environment variable | Default | Limits |
|---|---|---|---|
| `PartnerTimeout` | `PARTNER_TIMEOUT` | `2.5s` | duration > 0 and ≤ 5 s |
| `BreakerFailureThreshold` | `BREAKER_FAILURE_THRESHOLD` | `3` | integer > 0 |
| `BreakerOpenDuration` | `BREAKER_OPEN_DURATION` | `10s` | duration > 0 |
| `BreakerHalfOpenProbes` | `BREAKER_HALF_OPEN_PROBES` | `3` | integer > 0 |
| `CacheTTLCeiling` | `CACHE_TTL_CEILING` | `300s` | duration > 0 and ≤ 300 s |
| `RedisTimeout` | `REDIS_TIMEOUT` | `50ms` | duration > 0 and ≤ 500 ms |
| `RedisAddr` | `REDIS_ADDR` | `localhost:6379` (Compose sets `redis:6379`) | non-empty host:port |

- **Tenant handling.** The handler takes `X-Tenant-Id` as received and checks it against the enabled brokers (`internal/quotation/handler.go:38-48`). The service puts that value in the partner request as `broker` (`internal/quotation/service.go:102`, `internal/quotation/cachekey.go:13-16`). A decorator of `quotation.Quoter` receives that request as an `any`. `PartnerRequest` is exported (`internal/quotation/cachekey.go:13-16`), and `quotation.CacheIdentity` reads the broker and the normalized risk (`internal/quotation/cachekey.go:20-31`). There is one decorator instance per partner, built with the partner's name, so the decorator does not re-marshal the request.

## 5. Handling of the conflicts

**Assignment requirements.** The existing tests must stay unchanged and green:

- Don't break what already passes: the tests that come with the repository remain green (`docs/enunciado.md:82`).
- The repository starts green, with no skipped or broken test; a test that turns red later counts against the delivery (`docs/enunciado.md:181-182`).
- `make test` must pass, including the existing tests; breaking existing behavior to fit new code is a regression (`docs/enunciado.md:397-398`).

The base must be extended, not rewritten: "do not rewrite the base; the delivery is its extension" (`docs/enunciado.md:83`, translated from Portuguese). The repository map allows extending `internal/partner/client.go`, `internal/quotation/service.go`, `internal/platform/config.go` and, for wiring, `cmd/quotation-api/main.go`, as well as creating new packages under `internal/` (`docs/enunciado.md:26-31`). New tests go next to the code they test (`docs/enunciado.md:39-40`), and resilient behavior should be tested deterministically (`docs/enunciado.md:399-400`).

**Design decisions** (not dictated by the assignment). Resilience is added as opt-in options, disabled by default and enabled in `cmd/quotation-api/wiring.go:39-48`, called from `cmd/quotation-api/main.go:82`:

| Piece | Decision | Effect on existing tests |
|---|---|---|
| Service constructor | `NewService(partners, quoter, opts ...Option)` keeps the behavior of the current two-argument call (`internal/quotation/service.go:50-58`). | Existing callers compile and keep the serial, all-or-nothing behavior. |
| Fallback | `WithFallback` on `quotation.Service`. When enabled, a partner failure yields a partial HTTP 200 response with a `degraded` block listing the missing partners; if no partner responds, the API returns 503. Expired quotes are never served. Each response increments `quotation_responses_total{outcome=complete|partial|refused}`; a partial response records `outcome="partial"`. New HTTP tests cover the case of 1 partner down and the case of 3 partners down. | Without `WithFallback`, the existing tests still get the error and the 502. The load generator counts partial HTTP 200 responses as successes (`cmd/loadgen/run.go:26`, `cmd/loadgen/report.go:44-51`), so the "after" report must show degraded responses next to the success rate. |
| Timeout and circuit breaker | Both are mandatory. The circuit breaker is wired in `cmd/quotation-api/wiring.go:15-35`, called from `cmd/quotation-api/main.go:76`, as a wrapper around the partner client that implements `quotation.Quoter`, with one circuit breaker per partner. The timeout lives in `internal/partner/client.go` as `http.Client.Timeout`: `NewClient(opts ...ClientOption)` accepts `WithTimeout` and defaults to 2.5 s; `cmd/quotation-api/main.go` passes `platform.Config.PartnerTimeout`. The decorator does not add its own timeout context. The call path is cache (when enabled), then circuit breaker, then the partner client with its timeout. `partner.Error` gains `Err error`, set from errors of both `c.http.Do` and reading or decoding the response body, and an `Unwrap` method; its `Error()` message stays unchanged. The decorator classifies errors in this order: (1) if the call returns an error and the caller's context is canceled or its deadline has passed, the outcome is `canceled` and the breaker does not count it; (2) otherwise, if the error is a `net.Error` with `Timeout()` true, the outcome is `timeout` and counts as a failure; (3) any other error is `error` and counts as a failure. A successful call stays `success` even if the caller's context ends at the same moment. | Existing `NewClient()` calls still compile. The 2.5 s default timeout is the one deliberate change to the direct client; existing tests use fast servers or cancel the context, so they remain valid, as does the two-argument `NewService`. |
| Cache and circuit breaker | `quotation.WithCache(wrap)` is a functional option of `quotation.Service`, off by default and enabled only in `cmd/quotation-api/main.go`. `main.go` passes `resilience.NewCachedQuoter`, so each partner is wrapped as cache → breaker → client. There is one circuit breaker per partner. | The cache remains disabled by default, the same as the other options. The direct client used by existing tests applies only the default 2.5 s timeout, with no cache or circuit breaker. |
| Parallelization bonus | `WithParallel` is implemented and off by default (`internal/quotation/service.go:84-88`). The boot enables it only when `PARALLEL_AGGREGATION` is true (`internal/platform/config.go:99`, `cmd/quotation-api/wiring.go:39-48`). Stage 3 was measured in three runs on the target workstation at `0c0fd7c` with `WithParallel` on. Load-phase p95 was 205/199/200 ms and load-phase HTTP 200 was 200/200. Whole-run outcomes, over all 210 requests of each run (10 baseline + 200 load), were 192 complete / 18 partial / 0 refused (`docs/evidencias/stage3-parallel-report.md:15-37`, `docs/evidencias/stage3-parallel-r1/prom-instant-quotation_responses_total.json:20`). | Without `WithParallel`, calls remain serial and `TestQuoteCallsThePartnersSerially` stays green. |

Each enabled option gets its own new tests. Because the cache runs before the circuit breaker, a cache hit does not reach the partner or the breaker. The procedure for collecting the circuit breaker evidence is defined in the SAD (`docs/sad.md:256`).

Tests planned for the implementation (in addition to the fallback HTTP tests above):

- `LoadConfig` with `CACHE_TTL_CEILING` set to `0s`, a negative duration, `301s` or a value that is not a duration fails at startup; `300s` is accepted, and an empty or unset value uses 300 s.
- For each resilience environment variable in section 4, an invalid value fails at startup, and an empty value uses that variable's default.
- Boundary values: `PARTNER_TIMEOUT` = `5s` is accepted and `5.001s` fails at startup; `REDIS_TIMEOUT` = `500ms` is accepted and `501ms` fails at startup. Zero and negative values fail for both; empty or unset values use 2.5 s and 50 ms.
- `resilience.NewCachedQuoter` (and `platform.LoadConfig`) validate the ceiling: `TestCacheTTLCeilingRules` checks that 0 and 301 seconds fail construction and that 300 seconds is accepted; `TestInvalidResilienceConfigFails` and `TestCacheTTLCeilingAtTheSADMaximumIsAccepted` cover the same bounds in `LoadConfig`.
- A partner quote with `valid_for_seconds` ≤ 0 or absent is not written to the cache.
- Redis GET and SET use a 50 ms limit with no retry: a GET failure or timeout is a miss; a SET failure increments `cache_errors_total{operation="set"}` and does not affect the response.
- `calls_sent` increments once when the request headers are written, even if the callback fires more than once, including on a partner timeout during the response and on a cancellation after sending.
- `half_open_probes` counts only probes whose request headers were written, including probes canceled after sending, and resets at the start of each half-open period.
- The first admission after the open period records `circuit_breaker.state=half_open`.
- A timeout returned by the HTTP transport is classified as `timeout`, and a timeout while reading the response body is also classified as `timeout`; both count as breaker failures.
- A parent context canceled after the request was sent is classified as `canceled` and increments `calls_sent`.
- A connection refused before the headers are written increments neither `calls_sent` nor `half_open_probes`; the outcome is `error` and counts as a breaker failure.
- A call canceled before sending increments neither `calls_sent` nor `half_open_probes`; the outcome is `canceled`, and a half-open probe releases its slot once.
- A parent context deadline, either before or after sending, classifies a failed call as `canceled` and does not change the breaker state. It increments neither counter if it expires before the headers are written, and increments them if the call was already sent.
- A successful call that races with cancellation of the parent context remains `success`.
- Late callbacks, after the call returns or after the breaker enters another generation, do not double-count calls or release a probe slot twice; the counter tests run with `go test -race`.
