# Four gaps and the existing tests that pin current behavior (plan #5)

Analyzed at commit `0db02d3` (main). The application code and tests are identical to the base commit `cbc3c1e`. This document only records the analysis; no code or test was changed.

## 1. Gap → code → related existing tests

| Gap | Where in the code | Current behavior | Related existing tests |
|---|---|---|---|
| No timeout on partner calls | `internal/partner/client.go:27-29`; request at `internal/partner/client.go:39-48` | `NewClient` builds an `http.Client` without `Timeout`, which means no timeout. The request is bound only to the caller's context. No circuit breaker sits in front of the call. Failures are reported as `*partner.Error` with the partner, status and reason (`internal/partner/client.go:51-58,69-77`). | `TestQuoteHonoursCancellation`, `TestQuoteIdentifiesThePartnerThatFailed`, `TestQuoteReadsThePartnerResponse`, `TestQuoteFailsOnUnreadableResponse` (`internal/partner/client_test.go`). The smoke tests in `cmd/partner-mock/feasibility_test.go` show that the default partner profiles allow a breaker to open. |
| Serial, all-or-nothing aggregation | `internal/quotation/service.go:29-36` | The loop calls the partners one after another. The first error returns `Response{}, err` and discards the quotes already collected. Successful quotes are sorted by ascending premium (`internal/quotation/service.go:38-40`). The handler turns any service error into 502 (`internal/quotation/handler.go:62-66,72-82`). `Response` has no field describing a degraded response (`internal/quotation/request.go:64-68`). | `TestQuoteCallsThePartnersSerially`, `TestOnePartnerDownBringsDownTheWholeRequest`, `TestQuoteAggregatesTheThreePartnersSortedByPremium` (`internal/quotation/service_test.go`); `TestQuotesResponds502WithTheNameOfThePartnerThatWentDown`, `TestQuotesReturnsAggregatedQuotes` (`internal/quotation/handler_test.go`). |
| No cache | `cmd/quotation-api/main.go:32-35`; `internal/platform/config.go:38-52`; `docker-compose.yml:41-60,133-138` | The API wires `partner.NewClient()` directly into the service, so every request calls the partners. A Redis server runs without persistence, but the API neither receives its address nor depends on it, and the module has no Redis client. | No existing test covers a cache. `TestBrokerGoesInThePartnerRequest`, `TestQuotesRejectsRequestWithoutTenant` and `TestQuotesRejectsUnknownBroker` fix the broker information that the cache key must contain (`README.md:82`). `TestNormalizeFillsDefaultsAndTidiesUp` fixes request normalization. |
| No business instrumentation | `internal/platform/telemetry.go:27-96`; `cmd/quotation-api/main.go:27,39`; `internal/partner/client.go:28` | The OpenTelemetry SDK is already initialized and exports traces and metrics (metrics every 10 seconds, `internal/platform/telemetry.go:23`). Instrumentation is limited to incoming HTTP (`InstrumentHandler`, `internal/platform/telemetry.go:84-92`), outgoing HTTP (`InstrumentTransport`, `internal/platform/telemetry.go:94-96`) and the Go runtime (`internal/platform/telemetry.go:69`). There are no metrics or trace markers for circuit breaker state, cache hits and misses, or domain-level partner latency. | `TestTelemetryIsOnByDefault`, `TestTelemetryReadsTheStandardOTelVariables`, `TestTelemetryCanBeTurnedOff`, `TestTelemetryOffSkipsEndpointValidation` (`internal/platform/config_test.go`). None of them checks business metrics. |

The server in `cmd/quotation-api/main.go:37-41` sets `ReadHeaderTimeout` for incoming requests; it does not limit calls from the API to the partners.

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

Abbreviated references such as `:104-106` refer to the file named at the start of the same table row.

The fake `fakeQuoter` (`internal/quotation/service_test.go:32-56`) records calls and requests and tracks concurrency. It implements `quotation.Quoter` (`internal/quotation/service.go:12-14`) and can serve as a model for new tests.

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

- **Load generator success rule.** `Result.OK()` returns true only for HTTP 200 (`cmd/loadgen/run.go:26`). A degraded response with any other status would be counted as a failure. Conversely, the load generator cannot distinguish a degraded HTTP 200 from a complete HTTP 200; `cmd/loadgen/` must not be changed (`README.md:31`).
- **Dependencies.** `go.mod:5-35` contains only OpenTelemetry libraries and their indirect dependencies. There is no Redis client and no circuit breaker library. The choice of circuit breaker library is left to the solution and must be justified in the SAD (`README.md:72`).
- **Redis in Docker Compose.** The `quotation-api` environment is `PORT`, `PARTNER_ENDPOINTS`, `TENANTS`, `OTEL_SERVICE_NAME` and `OTEL_EXPORTER_OTLP_ENDPOINT` (`docker-compose.yml:41-48`). It depends on the three partners and the collector (`docker-compose.yml:49-60`). The `redis` service starts with persistence disabled (`docker-compose.yml:133-138`), and no service receives its address.
- **Configuration.** `internal/platform/config.go:38-73` reads the port, partners, tenants and telemetry settings; there are no settings for timeout, cache TTL, circuit breaker or Redis.
- **Tenant handling.** The handler takes `X-Tenant-Id` as received and checks it against the enabled brokers (`internal/quotation/handler.go:38-48`). The service puts that value in the partner request as `broker` (`internal/quotation/service.go:27`, `internal/quotation/request.go:59-62`). A decorator of `quotation.Quoter` receives the broker only inside the request body typed as `any`.

## 5. Handling of the conflicts

**Assignment requirements.** The existing tests must stay unchanged and green:

- Don't break what already passes: the tests that come with the repository remain green (`README.md:80`).
- The repository starts green, with no skipped or broken test; a test that turns red later counts against the delivery (`README.md:179-180`).
- `make test` must pass, including the existing tests; breaking existing behavior to fit new code is a regression (`README.md:395-396`).

The base must be extended, not rewritten: "do not rewrite the base; the delivery is its extension" (`README.md:81`). The repository map allows extending `internal/partner/client.go`, `internal/quotation/service.go`, `internal/platform/config.go` and, for wiring, `cmd/quotation-api/main.go`, as well as creating new packages under `internal/` (`README.md:24-29`). New tests go next to the code they test (`README.md:37-38`), and resilient behavior should be tested deterministically (`README.md:397-398`).

**Design decisions** (not dictated by the assignment). Resilience is added as opt-in options, disabled by default and enabled only in `cmd/quotation-api/main.go` (currently `cmd/quotation-api/main.go:32-35`):

| Piece | Decision | Effect on existing tests |
|---|---|---|
| Service constructor | `NewService(partners, quoter, opts ...Option)` keeps the behavior of the current two-argument call (`internal/quotation/service.go:21-23`). | Existing callers compile and keep the serial, all-or-nothing behavior. |
| Fallback | `WithFallback` on `quotation.Service`. When enabled, a partner failure yields a partial HTTP 200 response with a `degraded` block listing the missing partners; if no partner responds, the API returns 503. Expired quotes are never served. | Without `WithFallback`, the existing tests still get the error and the 502. HTTP 200 means the load generator counts the degraded response as successful. |
| Cache and circuit breaker | A per-partner resilience decorator implements `quotation.Quoter`. The cache is enabled by an explicit `WithCache` option on that decorator and is consulted before the circuit breaker. There is one circuit breaker per partner. | The direct client used by existing tests remains unchanged. |
| Parallelization bonus | `WithParallel`, disabled by default, to be done after the mandatory scope and its evidence, as the assignment asks (`README.md:406-412`). | Without `WithParallel`, calls remain serial and `TestQuoteCallsThePartnersSerially` stays green. |

Each enabled option gets its own new tests. Because the cache runs before the circuit breaker, a cache hit does not reach the partner or the breaker; this has to be considered when showing that the breaker opens under the standard load.
