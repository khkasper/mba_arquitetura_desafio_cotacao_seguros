# Solution Architecture Document (SAD) — Insurance Quotation Platform

- **Status:** Final (Sections 1–8 complete). Open items: the Brazil Southeast allowlist, the unverified DR partner-egress path, and the WORM immutability and Object Replication test.
- **Date:** 2027-01-01
- **Target repository:** `khkasper/mba_arquitetura_desafio_cotacao_seguros`
- **Baseline reference:** Commit `cbc3c1e` (`docs/evidencias/baseline/README.md`, measured 2026-12-31)
- **Document conventions:**
  - Every factual claim cites a repository file (`path:line`), a public URL with consultation date, or is explicitly tagged as **ASSUMPTION** or **design decision**.
  - Cloud infrastructure, immutable audit storage, and production components not built in the local PoC are explicitly marked as **proposal**.
  - SAD and code values must match (`docs/enunciado.md:296-301`, `docs/enunciado.md:508`). The 2.5 s timeout, the P3 breaker, the 50 ms Redis timeout, the cache TTL `min(ceiling, valid_for_seconds)` with default ceiling 300 s, the `WithCache` / `NewCachedQuoter` wiring, and `WithFallback` are implemented in the current code (`internal/quotation/service.go:63-71`, `internal/quotation/service.go:75-78`, `internal/resilience/cache.go:56`, `cmd/quotation-api/main.go:82`, `cmd/quotation-api/wiring.go:39-48`). The business telemetry names, the recorded-state gauge, `InitSeries`, and the `breaker_transition` log are implemented (`cmd/quotation-api/wiring.go:15-35`, `internal/resilience/metrics.go:102-147`, `internal/resilience/metrics.go:151-190`, `internal/resilience/log.go:13-27`, `internal/quotation/telemetry.go:42-58`). Frozen parameters and telemetry names are in §4.2 and §4.3. Changing a frozen default requires a new recorded decision.

---

## 1. Introduction: Purpose, Scope, Constraints, and Assumptions

### 1.1 Purpose

This Solution Architecture Document (SAD) defines the end-to-end technical architecture for the multi-tenant **Insurance Quotation Platform** (`quotation-api`), addressing both the local Proof of Concept (PoC) resilience slice and the target production architecture (hosting, operations, disaster recovery, and 5-year TCO).

Today, `quotation-api` aggregates quotes from three partner insurers sequentially with no HTTP client timeout, no circuit breaker, no cache, and no fallback (`docs/enunciado.md:184-200`; `internal/partner/client.go`; `docs/evidencias/baseline/README.md`). Under the standard load of 200 requests with 50 in flight, p95 latency reaches **8.01 s**, p99 reaches **8.03 s**, and only **60%** of requests succeed (120 of 200), because every failure from `partner-flaky` aborts the entire quote with HTTP 502 (`docs/evidencias/baseline/README.md`). At 120,000 quotes per business day (360,000 partner calls/day × R$ 0.04 × 22 business days), partner queries cost **R$ 316,800/month** — **48.0%** of the **R$ 660,000/month** gross revenue (`docs/enunciado.md:42-59` for R$ 0.04 and 360,000 queries/day; `docs/enunciado.md:579-591` for the cost table). R$ 316,800 = 360,000 × 0.04 × 22 is the exact product, which the assignment rounds to about R$ 317,000 (`docs/enunciado.md:590`).

This architecture resolves the cascading latency and availability failures through per-partner circuit breaking, client timeouts, tenant-isolated Redis caching, and partial-response fallback, while establishing a compliant 5-year production design under LGPD and SUSEP rules.

### 1.2 Scope

| Category | Included | Explicitly Out of Scope |
|---|---|---|
| **PoC (to be implemented in this repository)** | Per-partner HTTP timeout (2.5 s), per-partner circuit breaker (P3, 10 s open), per-partner Redis cache with broker isolation (TTL `min(ceiling, valid_for_seconds)`; default ceiling 300 s; a value ≤ 0 or absent is not cached), partial-response fallback (HTTP 200 degraded / HTTP 503 all-down), OTel business metrics and trace attributes, automated tests, and optional parallel partner aggregation (`WithParallel`, implemented and off by default). | Modifying `cmd/partner-mock` or existing base tests (`docs/enunciado.md:78-82`), or `cmd/loadgen` (`docs/enunciado.md:33`, `docs/enunciado.md:172`); rewriting the base application; bulkhead / concurrency limiting per partner (`docs/enunciado.md:92`); per-tenant rate limiting; early cache invalidation; synchronous WORM persistence in the local PoC. |
| **Production architecture (design proposal)** | Cloud hosting decision (§5.1), 5-year SUSEP immutable audit trail (WORM), LGPD data residency and disposal model, disaster recovery topology and RTO/RPO (§7), and 5-year TCO and payback analysis (§8). | Provisioning real cloud resources, purchasing infrastructure, or signing vendor contracts. |

### 1.3 Constraints vs. Architectural Decisions

The constraint and decision table, with sources, is in the [SAD appendix](sad-appendix.md#constraints-table). Each decision is expanded in §4, §5.1, §7, and §8.


### 1.4 Assumptions

| ID | Assumption | Value | Origin | Consequence if False |
|---|---|---|---|---|
| **A-01** | Production requote rate within the default cache TTL ceiling of 300 s | **30%** of quotes from the same broker repeat the same normalized risk within 300 s (sensitivity analyzed from 5% to 40%) | **ASSUMPTION** (business premise; the ~98% synthetic loadgen hit rate is excluded) | At 5% hit rate, monthly partner savings drop from R$ 95,040 to R$ 15,840 (still above break-even `h* ≈ 0.7%–0.8%`). Below **0.8%**, the cache does not pay for its infrastructure cost and §8 requires re-evaluation. |
| **A-02** | Audit record size | **1 to 2 KB** per presented quote | **ASSUMPTION** (serialized JSON payload with offers, metadata, and timestamps) | Drives storage estimates (31.68–63.36 GB/year; 316.8–633.6 GB over 5 years with DR copy). A 10× larger record increases storage and log ingestion costs proportionally in §8. |
| **A-03** | Data residency in Brazil | All production data and DR copies remain in Brazilian regions | **ASSUMPTION** (commercial/compliance preference; LGPD does not mandate general residency but regulates international transfers under Art. 33) | If relaxed, or if Azure Brazil Southeast cannot be allowlisted via Microsoft support, the defined fallback switches DR to AWS `sa-east-1` + DR outside Brazil under LGPD Art. 33 standard clauses and legal/SUSEP review (§5.1, §7.1). |
| **A-04** | USD/BRL exchange rate | **R$ 5.66 to R$ 5.79 per USD 1.00** | **ASSUMPTION** (Banco Central do Brasil PTAX selling rate Dec 15–31, 2026; excludes IOF and bank spread; §8.1) | Severe BRL depreciation (> 3×) narrows the TCO margin between Azure cloud and on-premise in §8.6. |
| **A-05** | Redis client timeout | **50 ms** for the whole GET or SET, no retry | **Design decision** (§4.2, §4.4). `github.com/redis/go-redis/v9` is pinned at **v9.7.3**. The client uses `MaxRetries: -1`, dial/read/write timeouts equal to `REDIS_TIMEOUT` (default 50 ms), `ContextTimeoutEnabled: true`, and a per-operation `context.WithTimeout` of that same duration. A GET failure or timeout is a miss. A SET failure is counted in `cache_errors_total{operation="set"}` and ignored; the partner quote is still returned. | A timeout below 5 ms would cause false cache misses under load; a timeout above 500 ms would degrade latency when Redis stalls and put RNF-04 (≤ 100 ms) at risk. The frozen default is 50 ms. |

---

## 2. Architecture Overview

### 2.1 Whom This Architecture Serves

This architecture serves three primary stakeholder groups:
1. **Insurance Brokers (Tenants):** Consume `POST /quotes` with `X-Tenant-Id` while assisting customers in real time. They need sub-2.5 s p95 response times, transparent partial quotes when one insurer degrades, and strict isolation so one broker never sees another broker's customer risk data.
2. **Platform Engineering & SRE:** Operate `quotation-api`, Redis, and the OpenTelemetry/Prometheus/Jaeger stack. They need deterministic observability of breaker state transitions, cache effectiveness, and partner latency without PII leakage.
3. **Compliance, Legal & Audit (SUSEP / LGPD):** Require a 5-year immutable audit trail of every quote presented to a customer (production proposal, §5.1 and §7.3) alongside disposal of personal data in the ephemeral cache within the default TTL ceiling of 300 s (§4.4).

### 2.2 C4 Level 1 — System Context

> **Legend:** Person = human/external actor; System = Quotation Platform under design; External System = third-party partner insurers or operational observers. Every arrow is labeled with the data/action and protocol.

```mermaid
C4Context
  title C4 Level 1 — Insurance Quotation Platform (System Context)

  Person(broker, "Insurance Broker (Tenant)", "Requests multi-insurer auto quotes on behalf of customers; identified by X-Tenant-Id")
  Person(sre, "Platform SRE / Engineer", "Monitors latency, circuit breaker states, and distributed traces")

  System(platform, "Insurance Quotation Platform", "Aggregates quotes from partner insurers, applies resilience (timeout, circuit breaker, cache, fallback), and exports OTel telemetry")

  System_Ext(partners, "Partner Insurers (3)", "partner-slow, partner-flaky, partner-degrading — external quote APIs billed at R$ 0.04/call")
  System_Ext(audit, "Immutable Audit Store (WORM) [Proposal]", "5-year non-rewritable quote audit archive for SUSEP compliance (production design)")

  Rel(broker, platform, "Requests quote (risk + plate + CPF)", "HTTPS / JSON · X-Tenant-Id")
  Rel(platform, partners, "Queries individual insurer quote", "HTTP / JSON")
  Rel(platform, audit, "Appends presented quote record synchronously", "HTTPS / Object Storage PUT [Proposal]")
  Rel(sre, platform, "Inspects metrics and distributed traces", "HTTP / Prometheus & Jaeger UI")
```

### 2.3 C4 Level 2 — Containers: Before (Baseline)

Container names match `docker-compose.yml` verbatim: `quotation-api`, `loadgen`, `partner-slow`, `partner-flaky`, `partner-degrading`, `redis`, `otel-collector`, `jaeger`, `prometheus`.

> **Important baseline note:** `redis` is provisioned in `docker-compose.yml` (port `6379`), but `quotation-api` has **no connection** to it in the baseline commit `cbc3c1e` (`docs/enunciado.md:69, 192`). Therefore, `redis` appears below with no incoming arrow from `quotation-api`.

```mermaid
C4Container
  title C4 Level 2 — Containers: Before (Baseline commit cbc3c1e)

  Person(broker, "Insurance Broker / Client", "Sends quote requests with X-Tenant-Id")

  Container_Boundary(compose, "Quotation Platform (docker-compose.yml)") {
    Container(loadgen, "loadgen", "Go CLI", "Reproduces baseline (10 req, 1 in flight) and load (200 req, 50 in flight)")
    Container(api, "quotation-api", "Go HTTP Service :8080", "Sequential all-or-nothing aggregation; zero HTTP timeout; no breaker, cache, or fallback")
    ContainerDb(redis, "redis", "Redis :6379", "Running in compose, UNUSED by quotation-api in baseline (no persistence)")
    Container(otel, "otel-collector", "OpenTelemetry Collector :4317/:4318", "Receives OTLP traces and metrics; exports to Jaeger and Prometheus")
    Container(jaeger, "jaeger", "Jaeger :16686", "Stores distributed traces in memory")
    Container(prom, "prometheus", "Prometheus :9090", "Scrapes metrics every 5 s; 1 h in-memory retention")
  }

  System_Ext(pslow, "partner-slow", "Go Mock :8080 (host :9001) — ~1.5 s latency")
  System_Ext(pflaky, "partner-flaky", "Go Mock :8080 (host :9002) — ~40% HTTP 503 failure rate")
  System_Ext(pdeg, "partner-degrading", "Go Mock :8080 (host :9003) — +300 ms per concurrent call > 5, up to 6 s")

  Rel(broker, api, "POST /quotes", "HTTP/JSON · X-Tenant-Id")
  Rel(loadgen, api, "POST /quotes (reproduce load)", "HTTP/JSON · X-Tenant-Id")
  Rel(api, pslow, "quote", "HTTP/JSON")
  Rel(api, pflaky, "quote", "HTTP/JSON")
  Rel(api, pdeg, "quote", "HTTP/JSON")
  Rel(api, otel, "Exports HTTP spans & default metrics (every 10 s)", "OTLP gRPC :4317")
  Rel(otel, jaeger, "Forwards traces", "OTLP")
  Rel(prom, otel, "Scrapes metrics (every 5 s)", "HTTP /metrics")
```

### 2.4 C4 Level 2 — Containers: After (Target PoC)

No new containers are added to `docker-compose.yml`. All resilience logic runs inside `quotation-api`, connecting to the existing `redis` container and exporting business metrics and span attributes through `otel-collector`.

```mermaid
C4Container
  title C4 Level 2 — Containers: After (Target PoC Architecture)

  Person(broker, "Insurance Broker / Client", "Sends quote requests with X-Tenant-Id")

  Container_Boundary(compose, "Quotation Platform (docker-compose.yml)") {
    Container(loadgen, "loadgen", "Go CLI", "Runs identical standard load (10 baseline + 200 load, 50 in flight)")
    Container(api, "quotation-api", "Go HTTP Service :8080", "Per-partner cache -> circuit breaker (P3, 10 s) -> 2.5 s timeout; partial fallback (200 degraded / 503)")
    ContainerDb(redis, "redis", "Redis :6379", "Per-partner cache: quote:v1:{tenant}:{partner}:{sha256(risk)}, TTL min(ceiling, valid_for_seconds); default ceiling 300 s")
    Container(otel, "otel-collector", "OpenTelemetry Collector :4317/:4318", "Receives OTLP traces (cache/breaker attrs) and business metrics")
    Container(jaeger, "jaeger", "Jaeger :16686", "Stores traces including cache-only and breaker-short-circuited spans")
    Container(prom, "prometheus", "Prometheus :9090", "Scrapes HTTP, circuit_breaker_*, cache_*, partner_requests_total, quotation_responses_total every 5 s")
  }

  System_Ext(pslow, "partner-slow", "Go Mock :8080 (host :9001)")
  System_Ext(pflaky, "partner-flaky", "Go Mock :8080 (host :9002)")
  System_Ext(pdeg, "partner-degrading", "Go Mock :8080 (host :9003)")

  Rel(broker, api, "POST /quotes", "HTTP/JSON · X-Tenant-Id")
  Rel(loadgen, api, "POST /quotes (reproduce load)", "HTTP/JSON · X-Tenant-Id")
  Rel(api, redis, "1. GET/SET cached offer, TTL min(ceiling, valid_for_seconds); default ceiling 300 s", "Redis TCP :6379")
  Rel(api, pslow, "quote", "HTTP/JSON")
  Rel(api, pflaky, "quote", "HTTP/JSON")
  Rel(api, pdeg, "quote", "HTTP/JSON")
  Rel(api, otel, "Exports spans (cache/breaker attrs) & business metrics (10 s)", "OTLP gRPC :4317")
  Rel(otel, jaeger, "Forwards traces", "OTLP")
  Rel(prom, otel, "Scrapes metrics (every 5 s)", "HTTP /metrics")
```

### 2.5 Architectural Delta (Before → After)

1. **Redis activated (`quotation-api` → `redis`):** Per-partner cache-aside consulted *before* the circuit breaker using key `quote:v1:{tenant}:{partner}:{sha256(normalized_risk)}` and TTL `min(ceiling, valid_for_seconds)` with default ceiling 300 s; a value ≤ 0 or absent is not cached (§4.4).
2. **Partner HTTP timeout enforced:** The wait changes from unbounded (the baseline `http.Client` had `Timeout` zero, `docs/enunciado.md:188-189`) to a **2.5 s** `http.Client.Timeout` in `internal/partner/client.go`, with the value taken from `platform.Config`. Timeouts count as breaker failures (§4.3). The resilience decorator does not add its own `context.WithTimeout`.
3. **Per-partner circuit breaker introduced:** Minimal in-house breaker per partner (P3: 3 consecutive failures → 10 s open → up to 3 half-open probes → closes on 1st success) prevents calling degraded/failing partners when open (§4.3).
4. **Partial fallback replaces all-or-nothing HTTP 502:** When `WithFallback` is enabled in `cmd/quotation-api/main.go`, responses with ≥ 1 healthy/cached partner return **HTTP 200** with an optional `degraded` block listing missing partners; **HTTP 503** is returned only when all partners fail (§4.5).
5. **Business telemetry added:** Exports `circuit_breaker_state`, `circuit_breaker_transitions_total`, `cache_requests_total`, `cache_errors_total`, `partner_requests_total`, and `quotation_responses_total`, plus the frozen trace attributes, via the existing `otel-collector` → Prometheus/Jaeger pipeline (§4.3, §3.2).
6. **Optional parallelization (`WithParallel`):** Implemented on `Service`, off by default, and enabled only when `PARALLEL_AGGREGATION` is true (§4.6).
7. **Production topology, DR, and TCO defined:** Azure Brazil South (active) + Brazil Southeast (pilot light) with 5-year WORM audit trail (§5.1, §7, §8).

---

## 3. Functional and Non-Functional Requirements

### 3.1 Functional Requirements (RFs)

At least 6 RFs are required, including ≥ 2 created by the architecture. Below are **8 RFs** (**RF-06**, **RF-07**, and **RF-08** are created by the architecture):

| ID | Requirement (Testable Statement) | Origin | Verification |
|---|---|---|---|
| **RF-01** | The API must require the `X-Tenant-Id` header on `POST /quotes`, validate it against the configured `TENANTS` allowlist, and reject missing or unknown tenants with HTTP 400/403 (`internal/quotation/handler.go:12-68`). | Base domain (`docs/enunciado.md:53`) | Unit/handler tests (`internal/quotation/handler_test.go`) |
| **RF-02** | The API must normalize vehicle plate (uppercase, trimmed) and apply default coverage `comprehensive` when omitted (`internal/quotation/request.go:30-45`), and return offers sorted in ascending order of premium. | Base domain (`internal/quotation/request.go`) | Unit tests (`internal/quotation/service_test.go`) |
| **RF-03** | In production (**proposal**), every quote presented to a broker (complete or degraded, live or cached) must be recorded synchronously in a 5-year non-rewritable (WORM) audit store for SUSEP compliance (§5.1, §7.3). | Regulatory (SUSEP, `docs/enunciado.md:605-608`) | Production design review (§7.3); out of local PoC scope |
| **RF-04** | Any offer served from cache or returned in a degraded response must preserve traceability: the original quote identifier, original query timestamp, and origin indicator (`cache` vs. live; `degraded` block for unavailable partners) (§4.4, §4.5). The cached-response example in §4.5 shows `original_quote_id`, `queried_at`, and `source`. | Regulatory & domain (SUSEP / `docs/enunciado.md:353-366`) | Integration & contract tests on `Response` JSON |
| **RF-05** | The platform must export distributed traces to Jaeger and metrics to Prometheus via `otel-collector`, exposing circuit breaker state/transitions, cache hits/misses, and per-partner outcomes without `driver.document`, `vehicle.plate`, `quote_id`, or the cache key in labels/attributes. | Observability & LGPD (`docs/enunciado.md:71, 366-392`) | Prometheus query verification + Jaeger JSON inspection |
| **RF-06** *(architecture)* | **Degraded response reporting:** When `WithFallback` is enabled and at least one partner returns an offer (live or valid cache), `POST /quotes` must return HTTP 200 with the available offers sorted by premium plus an optional `degraded` block naming each unavailable partner and reason; when all partners fail, it must return HTTP 503 (§4.5). | Created by architecture (fallback decision) | Deterministic fallback unit tests + `make reproduce` |
| **RF-07** *(architecture)* | **Per-broker cache isolation:** Cached offers must be keyed by `quote:v1:{tenant}:{partner}:{sha256(normalized_risk)}` with TTL `min(ceiling, valid_for_seconds)` and default ceiling 300 s so Broker B never receives an entry cached for Broker A; if `tenant` is empty, the cache must fail closed (skip cache lookup and write) (§4.4). | Created by architecture (cache isolation & LGPD) | Multi-tenant isolation test + empty-tenant fail-closed test |
| **RF-08** *(architecture)* | **Circuit-breaker short-circuiting:** When a partner's circuit breaker is in the `open` state, `quotation-api` must not open an HTTP connection or send a request to that partner, returning an immediate short-circuit error to the aggregator and recording the outcome (§4.3). | Created by architecture (circuit breaker decision) | Breaker unit tests with injectable clock + Jaeger trace without outgoing span to short-circuited partner |

### 3.2 Non-Functional Requirements (RNFs)

All "Today" values for **RNF-01**, **RNF-02**, and **RNF-03** come directly from the official baseline measurement in `docs/evidencias/baseline/README.md` (commit `cbc3c1e`, standard load phase: 200 requests, 50 in flight, 2026-12-31 12:15–12:17 BRT).

| ID | Attribute | Metric | Today ([baseline evidence](evidencias/baseline/README.md)) | Target (Proposal, Pre-Parallel) | Measurement Method | Origin of Target & Evidence |
|---|---|---|---|---|---|---|
| **RNF-01** | Performance | p95 latency of `POST /quotes` under standard load (200 req, 50 in flight) | **8.01 s** (loadgen client-side, official; Jaeger root span control: **8,009.149 ms**; Prometheus `[5m]` visual: ~9.70 s) | **≤ 2.5 s** | Official value: `loadgen` output, **load phase only** (`cmd/loadgen/report.go:121-136`), identical in "before" and "after" (client-side). Prometheus `histogram_quantile(0.95, ...[5m])` is server-side visual evidence only (`docs/enunciado.md:442`; `docs/evidencias/baseline/README.md:86-88`) because it includes the 10 baseline requests and linearly interpolates inside the 7.5–10 s bucket. | Single-partner timeout ceiling (2.5 s) plus cache-served fast path; broker waits with customer present. Evidence: `docs/evidencias/baseline/README.md` + post-PoC run. |
| **RNF-02** | Performance | p99 latency of `POST /quotes` under standard load (200 req, 50 in flight) | **8.03 s** (loadgen client-side, official; Jaeger root span control: **8,031.675 ms**) | **≤ 5.0 s** | Official value: `loadgen` output, **load phase only**, p99. Note: the 10 cold requests (4.8% of 210 total) can shift p99. Justified vs. sequential worst case (3 × 2.5 s = 7.5 s): under steady load, cache hits and open-breaker short-circuits prevent hitting all 3 timeouts on the same tail request. | Bounds tail latency to at most one slow partner plus one partial timeout. Evidence: `docs/evidencias/baseline/README.md` + post-PoC run. |
| **RNF-03** | Reliability | Rate of useful HTTP 200 responses under standard load (200 req, 50 in flight), separating complete from degraded | **60%** (**120 of 200** HTTP 200; 80 HTTP 502 from `partner-flaky`; Prometheus total over 210 req: 125 HTTP 200, 85 HTTP 502) | **≥ 95% HTTP 200**, with complete vs. degraded reported separately | `loadgen` load phase counts all HTTP 200 (`cmd/loadgen/run.go:26`); to avoid masking degraded responses as full successes, complete vs. degraded counts are also measured via response `degraded` inspection and the dedicated counter `quotation_responses_total` (`outcome` in `{complete, partial, refused}`; `partial` is the degraded response). There is no `stale` outcome, because expired quotes are never served. | With fallback, a single partner outage stops failing the entire quote; only simultaneous failure of all 3 partners yields HTTP 503. |
| **RNF-04** | Performance | p95 latency of responses served **entirely from cache** | **Does not exist (N/A)** — baseline has no cache | **≤ 100 ms** | Jaeger traces exported via `curl` before `make down` (`limit > 210`), saving JSON, command, and count. Nearest-rank p95 (`cmd/loadgen/report.go:86`) computed by a versioned `jq` script over load-phase root spans (`POST /quotes`, sub-second timestamp filter) with root `cache.result=all_hit` **and** no CLIENT span whose `server.address` is a partner host. That definition stays valid if Redis spans are added later. A partly short-circuited request is `partial`, never `all_hit`. Sample size `n` is declared, with a low-robustness warning if `n < 20`. No cache histogram exists. | Local network round-trip to Redis (3 GETs) plus JSON serialization. Evidence: post-PoC Jaeger export + `jq` output. |
| **RNF-05** | Security & Privacy | Cross-tenant cached responses; `driver.document`, `vehicle.plate`, `quote_id`, or the cache key in telemetry | **Not verified** (no cache in baseline; the published `quote_id` masking evidence is `docs/evidencias/baseline/post-quotes-check.txt:5`, not the Jaeger export) | **0** cross-tenant responses; **0** PII / `quote_id` in metric labels or trace attributes | Automated multi-tenant isolation test (Broker A vs. Broker B, same risk) + automated grep/inspection of Prometheus metric series and Jaeger exported JSON before publication (synthetic data only). | LGPD compliance and non-negotiable tenant isolation (`docs/enunciado.md:53, 327-348`). |
| **RNF-06** | Availability | Quote availability (complete or degraded) when one partner is unavailable | **0% degraded availability** — effective availability is the product of all 3 partners (80/200 load requests failed at `partner-flaky`, and `partner-degrading` received only 125/210 calls) | **100%** of requests with ≥ 1 healthy/cached partner return HTTP 200 (complete or degraded); **HTTP 503** only when all 3 fail. A canceled client response is HTTP 502 and is excluded from this availability measure, because `Service.Quote` returns before `RecordQuotationResponse` (`internal/quotation/service.go:185-187`, `internal/quotation/telemetry.go:42-48`; `internal/quotation/telemetry.go:42-48`). | Deterministic fallback unit/integration tests simulating 1, 2, and 3 partner failures + load run verification. | Commercial availability promise: a single unstable insurer must not halt brokerage operations. |

The baseline control comparison, the Prometheus visual-evidence declaration, and the exclusion of the synthetic hit rate are in the [SAD appendix](sad-appendix.md#measurement-declarations). Official RNF values remain the loadgen load phase in the table above.


---

## 4. Architecture Details

### 4.1 Overview of the Protected Slice

In the baseline, `quotation-api` called the three partners sequentially inside `Service.Quote` (`docs/evidencias/baseline/README.md`), using an `http.Client` with `Timeout: 0`, no circuit breaker, no cache, and no fallback (`docs/enunciado.md:184-200`). Any partner failure aborts the entire quote and causes the HTTP handler to return **HTTP 502** (`internal/quotation/handler.go:82-90`).

The circuit breaker lives in `internal/resilience` and implements `Quoter` (`internal/quotation/service.go:20-22`). `internal/resilience` imports `internal/quotation` (`internal/resilience/quoter.go:12`); `internal/quotation` does not import `internal/resilience`, so the packages cannot form an import cycle. The breaker group is built by `wireResilienceTelemetry` (`cmd/quotation-api/main.go:76`, `cmd/quotation-api/wiring.go:15-35`). The 2.5 s timeout is `http.Client.Timeout` on the partner client (`docs/enunciado.md:322`, `internal/partner/client.go:55-63`). **Implemented:** `quotation.WithCache(wrap func(Quoter) Quoter)` is a functional option of `Service` (`internal/quotation/service.go:63-71`), off by default. `cmd/quotation-api/wiring.go:52-59` injects the wrapper `resilience.NewCachedQuoter(...)` (`internal/resilience/cache.go:56`) over the breaker `Group`, which holds one breaker per partner (`internal/resilience/quoter.go:21-26`). The cache wraps that one `Group`, so the per-partner order stays cache → circuit breaker → partner HTTP client. The decorator is injected from `main.go`; `internal/quotation` does not construct it and does not import `internal/resilience`. The challenge file tree places cache and fallback in `internal/quotation/service.go` (`docs/enunciado.md:27`). **Implemented:** `quotation.WithFallback()` (`internal/quotation/service.go:75-78`) is off by default in the constructor and enabled in `cmd/quotation-api/wiring.go:42`. `NewService` is variadic for these options, existing two-argument callers still compile (`internal/quotation/handler_test.go:20`, `internal/quotation/service_test.go:64`, `internal/quotation/service.go:50-58`), and the default path keeps all-or-nothing HTTP 502 behavior (`docs/enunciado.md:78-82`, `docs/enunciado.md:353-354`). The one deliberate behavior change on that base path is the client timeout required by `docs/enunciado.md:322` (§4.3).

> **Scope note:** The circuit breaker wrapper lives in `internal/resilience` (`internal/resilience/quoter.go`, `internal/resilience/breaker.go`). The cache decorator `resilience.NewCachedQuoter` (`internal/resilience/cache.go:56`) and the `Service` option `WithCache` (`internal/quotation/service.go:63-71`) are implemented, and `cmd/quotation-api/wiring.go:52-59` wires them. `WithFallback` is implemented (`internal/quotation/service.go:75-78`, `cmd/quotation-api/wiring.go:42`). Business telemetry in §4.3 is implemented, including the `breaker_transition` slog log written from `internal/resilience` when a transition occurs (`internal/resilience/log.go:13-27`, `internal/resilience/breaker.go:128-132`, `internal/resilience/breaker.go:179-183`). Cloud infrastructure and the immutable audit store described in §5.1, §7, and §8 are **production proposals** and are not provisioned locally.

**Design decision — span ownership (implemented).** The partner HTTP client span ends inside the client, so the decorator cannot annotate it afterwards. The resilience decorator therefore opens its own internal span per partner call, named `resilience.quote`, with attribute `partner`. The client span is a child of that span. The `resilience.quote` span carries `circuit_breaker.state`, `circuit_breaker.short_circuited`, `cache.result=hit|miss|skipped`, and `partner.outcome`. `circuit_breaker.state` is the string `closed|open|half_open`. **Design decision:** on the request whose admission ends the open period (`open`→`half_open` at admission), the recorded state is `half_open`, the state after the admission transition. `circuit_breaker.short_circuited` is a boolean. `partner.outcome` uses the same set as `partner_requests_total`: `success`, `error`, `timeout`, `rejected`, `canceled`. On a cache hit the partner is not called, `partner.outcome` is absent, and `cache.result=hit`. Trace attributes use the `circuit_breaker.` prefix, consistent with the metrics.

**Design decision — Redis and partner HTTP spans.** The Redis client is not traced: there is no redisotel tracing hook. Cache activity appears only as attributes on `resilience.quote` and on the root span, plus `cache_requests_total` and `cache_errors_total`. Partner HTTP spans come from the base otelhttp client instrumentation: `internal/partner/client.go:58` sets the transport with `platform.InstrumentTransport`, and `internal/platform/telemetry.go:94-95` returns `otelhttp.NewTransport`. The baseline export shows those spans as span kind `client`, operation name `HTTP POST`, with `server.address` and `server.port` of the partner (`docs/evidencias/baseline/jaeger-trace-longest.json:9`, `:51-63`; `docs/evidencias/baseline/README.md:126-128`).


### 4.2 Decided parameters (frozen for the PoC)

These values are frozen for the PoC. A later change requires a new recorded decision and a matching code change (`docs/enunciado.md:296-301`, `docs/enunciado.md:508`). The 2.5 s timeout, the P3 breaker, the 50 ms Redis timeout, the cache TTL `min(ceiling, valid_for_seconds)` with default ceiling 300 s, the `WithCache` / `NewCachedQuoter` wiring, and `WithFallback` are implemented in the current code. The defaults below are the frozen values. Changing a default requires a new recorded decision so the SAD and the code stay equal. Official evidence runs use these default values, except the required Compose value `REDIS_ADDR: "redis:6379"` (`docker-compose.yml:49`). Each evidence run records the effective configuration values in its evidence README. The source to copy is the startup log line printed by `cmd/quotation-api/main.go:67-69`: `quotation-api: partner_timeout=%s breaker_failure_threshold=%d breaker_open_duration=%s breaker_half_open_probes=%d cache_ttl_ceiling=%s redis_timeout=%s redis_addr=%s parallel_aggregation=%t`. With the default, the line ends in `parallel_aggregation=false`. `partner_timeout`, `breaker_open_duration`, and `redis_timeout` use Go duration text; `cache_ttl_ceiling` is printed in seconds by `formatBootSeconds` (`cmd/quotation-api/main.go:32-34`).

| Parameter | Value | Where it applies | Source or rationale |
|---|---|---|---|
| Breaker policy | **P3**: open after **3 consecutive failures** | One state machine per partner, inside `quotation-api` | Trips on the `partner-flaky` burst at sequences 49–57 without opening on a single isolated error (§4.3). |
| Open duration | **10 s** | Each partner breaker, while `open` | Matches the 10 s metric export interval (`internal/platform/telemetry.go:23`), so the open state can appear in the exported gauge. |
| Half-open | Up to **3 probes**; closes on the **first success**; **any failure reopens** for another 10 s | Each partner breaker | Limits recovery traffic. Closing on the first success deliberately departs from the common rule of requiring N successes: with N successes in a row, the breaker rarely closes under the default load (§4.3). |
| Breaker scope | **One breaker per partner** | `partner-slow`, `partner-flaky`, `partner-degrading` | A failure in one partner must not open the breakers of the other two. |
| Partner call timeout | **2.5 s** as `http.Client.Timeout` in `internal/partner/client.go`, counted as a **failure** | Each outbound partner HTTP call | **Design decision.** Value from `platform.Config` (`PARTNER_TIMEOUT`, default 2.5 s). The decorator does not add `context.WithTimeout`. Above `partner-slow` (~1.5 s); cuts `partner-degrading` before the 6 s cap (`docs/enunciado.md:322`). |
| Client cancellation | **Does not count** as a success or a failure | Parent context canceled or deadline exceeded, and the call returned an error | **Design decision.** The `canceled` rule applies only when the call returned an error. A successful call stays `success` even if the parent context is done at the same moment. A call is sent only when request headers are written to the connection. A dial failure, or a cancel or deadline before that write, is not sent and does not increment `calls_sent`. When the client cancels or disconnects, the API keeps the base behavior and returns HTTP 502 via `respondPartnerFailure` (`internal/quotation/handler.go:72-91`, `internal/quotation/service.go:185-187`). That is intentional in the PoC, because the client never reads the response. Cancellation is not part of the `degraded` block and is not a breaker failure (`partner_requests_total{outcome="canceled"}`). Responses to canceled clients are excluded from the availability SLI. A canceled request returns before `RecordQuotationResponse`, so it is not counted in `quotation_responses_total` (`internal/quotation/service.go:185-187`, `internal/quotation/telemetry.go:42-48`; `internal/quotation/telemetry.go:42-48`; `internal/quotation/telemetry_test.go:90-112`). |
| Cache scope | **Per partner**, **read before the breaker** | `quotation-api` → `redis` | A valid cached offer can still be served while that partner's breaker is open. |
| Cache key | `quote:v1:{tenant}:{partner}:{sha256(normalized_risk)}` | Redis | Tenant isolation; `v1` is bumped to `v2` when the key format or pricing-rule inputs change (§4.4). |
| Cache TTL | **`min(ceiling, valid_for_seconds)`**, ceiling default **300 s** | Redis TTL | **Design decision.** The ceiling `CACHE_TTL_CEILING` (default 300 s) is loaded and validated by `LoadConfig` and passed from `cmd/quotation-api/main.go` to `resilience.NewCachedQuoter(...)`. The constructor also returns an error if the ceiling is ≤ 0 or > 300 s. `quotation.WithCache` only receives the wrapper function. The partner response field is `valid_for_seconds` (`internal/partner/client.go:25`). A value ≤ 0 or absent (JSON decode yields 0) is not cached: no SET. The Redis TTL clock starts at the write and does not subtract time since the partner responded. That gap is bounded by the partner timeout plus the Redis timeout. The bound holds for the defaults, 2.5 s + 50 ms, and the validation maxima keep it true for every accepted configuration: `PARTNER_TIMEOUT` ≤ 5 s and `REDIS_TIMEOUT` ≤ 500 ms. 300 s is the default ceiling, not a fixed TTL. |
| Redis client timeout | **50 ms** for the whole operation, **no retry** | Each Redis GET/SET | **Design decision.** `github.com/redis/go-redis/v9` **v9.7.3**: `MaxRetries: -1` (in v9, `0` still means 3 retries), `DialTimeout`, `ReadTimeout`, and `WriteTimeout` = `REDIS_TIMEOUT` (default 50 ms), `ContextTimeoutEnabled: true`, plus a per-operation `context.WithTimeout` of that duration. GET failure or timeout is a miss (fail-open). SET is best-effort. |
| Redis address | **`localhost:6379`** | Redis client | **Design decision.** `REDIS_ADDR`, default `localhost:6379`. Inside the Compose network, `localhost:6379` does not reach the `redis` service (`docker-compose.yml:138-145`). `quotation-api` sets `REDIS_ADDR: "redis:6379"` (`docker-compose.yml:49`). |
| Empty broker | **Skip the cache** (fail-closed): no GET and no SET | Cache lookup and write | **Implemented.** `quotation.CacheKeyAllowed` skips the cache when the tenant is empty, the partner name is empty, or either value contains `:` (`internal/quotation/cachekey.go:37-42`). |
| `WithCache` and `WithFallback` | Both are **implemented**. Each is **off by default** in the constructor (`internal/quotation/service.go:47-49`) and enabled in `cmd/quotation-api/main.go:82`, `cmd/quotation-api/wiring.go:39-48` | `Service` options | `WithCache` receives a wrapper injected from `main.go` (`internal/quotation/service.go:63-71`). `WithFallback` is `internal/quotation/service.go:75-78`. `internal/quotation` does not import `internal/resilience`. Omitting the options keeps `NewService` and the existing tests on the base HTTP 502 path. |
| `WithParallel` | **Off** unless `PARALLEL_AGGREGATION` is true | `Service` aggregation | Implemented. `LoadConfig` defaults `PARALLEL_AGGREGATION` to false (`internal/platform/config.go:99`). The boot passes `WithParallel` only when that value is true (`cmd/quotation-api/wiring.go:39-48`). |
| Metric export interval | **10 s** | OpenTelemetry periodic reader | `internal/platform/telemetry.go:23`. |
| Response status | **HTTP 200**, complete | `WithFallback` on; every partner answers live or from a valid cache | §4.5 |
| Response status | **HTTP 200** with `degraded` | `WithFallback` on, and 1 or 2 of the 3 partners answer live or from a valid cache. Offers are sorted by premium, and the `degraded` block names each missing partner and the reason. | §4.5 |
| Response status | **HTTP 503** | `WithFallback` on; no partner answers | §4.5 |
| Response status | **HTTP 502** | Base path, `WithFallback` off, and a canceled client (`internal/quotation/handler.go:82-90`) | §4.5 |

**Design decision — single configuration source.** New resilience parameters are fields of `platform.Config`, loaded by `LoadConfig(env)` in `internal/platform/config.go` (`docs/enunciado.md:30`). Each field has an environment variable and a default equal to the frozen value. An empty or unset environment variable uses that default, the same rule as `text(env, key, default)` in the existing loader (`internal/platform/config.go:271-276`). A non-empty invalid value, including a value outside the validation range, is a startup error. Official evidence runs use the default values, except the required Compose value `REDIS_ADDR: "redis:6379"` (`docker-compose.yml:49`), and each evidence run records the effective configuration values in its evidence README. The source to copy is the startup log line printed by `cmd/quotation-api/main.go:67-69`: `quotation-api: partner_timeout=%s breaker_failure_threshold=%d breaker_open_duration=%s breaker_half_open_probes=%d cache_ttl_ceiling=%s redis_timeout=%s redis_addr=%s parallel_aggregation=%t`. With the default, the line ends in `parallel_aggregation=false`. `partner_timeout`, `breaker_open_duration`, and `redis_timeout` use Go duration text; `cache_ttl_ceiling` is printed in seconds by `formatBootSeconds` (`cmd/quotation-api/main.go:32-34`). `cmd/quotation-api/main.go` reads `Config` and passes the values to the client. The ceiling `CACHE_TTL_CEILING` is loaded and validated by `LoadConfig` and passed from `main.go` to `resilience.NewCachedQuoter(...)`. The constructor also returns an error if the ceiling is ≤ 0 or > 300 s. `quotation.WithCache` only receives the wrapper function.

| Config field | Environment variable | Default | Validation |
|---|---|---|---|
| `PartnerTimeout` | `PARTNER_TIMEOUT` | `2.5s` | Duration > 0 and ≤ 5 s |
| `BreakerFailureThreshold` | `BREAKER_FAILURE_THRESHOLD` | `3` | Integer > 0 |
| `BreakerOpenDuration` | `BREAKER_OPEN_DURATION` | `10s` | Duration > 0 |
| `BreakerHalfOpenProbes` | `BREAKER_HALF_OPEN_PROBES` | `3` | Integer > 0 |
| `CacheTTLCeiling` | `CACHE_TTL_CEILING` | `300s` | Duration > 0 and ≤ 300 s |
| `RedisTimeout` | `REDIS_TIMEOUT` | `50ms` | Duration > 0 and ≤ 500 ms |
| `RedisAddr` | `REDIS_ADDR` | `localhost:6379` | Non-empty `host:port` |

Durations use Go duration syntax. These environment variable names are the names chosen in this SAD.

### 4.3 Circuit Breaker

#### Context and Decision

- **Context:** Under the default profiles, `partner-flaky` fails intermittently (including a consecutive burst at sequences 49–57 in `cmd/partner-mock`), and `partner-degrading` adds 300 ms per concurrent call above 5, up to 6,000 ms (`docs/enunciado.md:319`). Without a timeout and breaker, `quotation-api` piles up goroutines and waits up to 8.06 s per request (`docs/evidencias/baseline/README.md`).
- **Chosen policy (design decision):** **One circuit breaker per partner**, policy **P3** — opens after **3 consecutive failures**, stays open for **10 s**, allows **up to 3 probes** in half-open, closes on the **1st probe success** (and reopens immediately on probe failure), with a **2.5 s client timeout** counting as a failure.
- **Cache and breaker evidence:** The cache reduces the calls that reach `partner-flaky`. That is why the evidence procedure uses a cold start (`make down && make reproduce`). If that run does not show the full open → half-open → closed cycle, the fallback is a second declared `make load` round with only Redis flushed.
- **Close rule:** Closing on the first success deliberately departs from the common rule of requiring N successes. With N successes in a row, the breaker rarely closes under the default load.

| Parameter | Value | Justification / Mapping |
|---|---|---|
| **Scope** | 1 breaker per partner (`partner-slow`, `partner-flaky`, `partner-degrading`) | Isolates failures so `partner-flaky` never trips `partner-slow` or `partner-degrading`. |
| **Open threshold** | **3 consecutive failures (P3)** | Reliably trips on the failure burst (sequences 49–57) without false trips on single isolated errors in `make smoke`. |
| **Open duration** | **10 s** | Matches the 10 s OTel periodic metric export interval (`internal/platform/telemetry.go:23`; Prometheus scrapes every 5 s in `deploy/prometheus/prometheus.yml`), ensuring the `open` state is captured in the gauge graph (`docs/enunciado.md:303-327`). |
| **Half-open probes** | Up to **3 concurrent probes** | Further calls are short-circuited. The breaker closes on the first successful probe. Any probe failure reopens it. A failed probe is not tolerated. |
| **Close criterion** | **1st successful probe closes**; probe failure reopens for another 10 s | Restores traffic promptly once the partner responds normally. This deliberately departs from the common rule of requiring N successes: with N successes in a row, the breaker rarely closes under the default load. |
| **Execution order** | **Cache consulted before breaker** | A valid non-expired cache entry still serves the broker even while the partner's breaker is open (§4.4). |
| **Client timeout** | **2.5 s** as `http.Client.Timeout` in `internal/partner/client.go` | **Design decision.** `docs/enunciado.md:322` requires the client `Timeout` in `internal/partner/client.go`. The value comes from `platform.Config.PartnerTimeout`. The decorator does not add `context.WithTimeout`. This `http.Client.Timeout` design in `internal/partner/client.go` supersedes the earlier design that held the timeout in a decorator `context.WithTimeout`. Above `partner-slow` (~1.5 s); cuts `partner-degrading` before 6 s. The implemented client sets that timeout in `NewClient` (`internal/partner/client.go:55-63`). |
| **Library** | **Minimal in-house implementation** in `internal/resilience` (`internal/resilience/breaker.go`) with injectable clock | Zero external dependency, deterministic unit tests without `time.Sleep`, exact control over gauge + transition counter emission and 3-probe half-open semantics. |

Code mapping, the three breaker states, discarded alternatives, and the frozen telemetry names are in the [SAD appendix](sad-appendix.md#breaker-code-and-telemetry). The frozen parameters remain in the table above and in §4.2.

### 4.4 Cache

#### Context and Decision

- **Context:** Partner queries represent 48.0% of gross revenue (R$ 316,800/month, §8.1), and repeated risk queries within the insurer's price validity window (`valid_for_seconds = 300`) can be served from Redis in milliseconds instead of waiting seconds and paying R$ 0.04 per call.
- **Redis client (design decision):** `github.com/redis/go-redis/v9` pinned at **v9.7.3**. Required client config: `MaxRetries: -1` (in v9, `0` still means 3 retries), `DialTimeout`, `ReadTimeout`, and `WriteTimeout` = `REDIS_TIMEOUT` (default 50 ms), `ContextTimeoutEnabled: true`, plus a per-operation `context.WithTimeout` of that duration. The address is `REDIS_ADDR`. The 50 ms default covers the whole operation, with no retry.
- **Wiring (implemented):** `quotation.WithCache(wrap func(Quoter) Quoter)` is a functional option of `Service` (`internal/quotation/service.go:63-71`), off by default. `cmd/quotation-api/wiring.go:52-59` injects `resilience.NewCachedQuoter(...)` (`internal/resilience/cache.go:56`) over one breaker `Group` that holds one breaker per partner (`internal/resilience/quoter.go:21-26`). The cache wraps that one `Group`. The per-partner order stays cache → circuit breaker → partner HTTP client. When the cache is off, `Service` calls the breaker `Group` directly. `internal/quotation` does not import `internal/resilience`; the decorator is injected from `main.go`. The challenge file tree places cache and fallback in `internal/quotation/service.go` (`docs/enunciado.md:27`).
- **Granularity (design decision):** **Cache per partner** (not aggregated whole-quote cache). Per-partner caching allows partial reuse when one partner is down or its breaker is open, and matches the per-partner `valid_for_seconds` semantics.
- **Key format (written out in full):**
  ```
  quote:v1:{tenant}:{partner}:{sha256(normalized_risk)}
  ```
  - `{tenant}`: broker identifier from `X-Tenant-Id`, validated against the `TENANTS` allowlist **without normalization** (exact match). **Implemented:** the cache key is built in package `quotation` by `quotation.QuoteCacheKey` (`internal/quotation/cachekey.go:51`) and used by `internal/resilience` (`internal/resilience/cache.go:115`, `internal/resilience/cache.go:162`). `PartnerRequest` is exported (`internal/quotation/cachekey.go:13-16`), and `quotation.CacheIdentity` reads the broker and risk (`internal/quotation/cachekey.go:20-31`). The handler normalizes the body first (`internal/quotation/handler.go:57-59`), and `Service.Quote` builds `PartnerRequest{Broker: tenant, Request: request}` (`internal/quotation/service.go:102`). The key hashes a canonical JSON of the normalized risk fields. **Fail-closed rule:** `quotation.CacheKeyAllowed` skips the cache completely (no GET, no SET) when the tenant is empty, the partner name is empty, or either value contains `:` (`internal/quotation/cachekey.go:37-42`; checked in `internal/resilience/cache.go:111` and `internal/resilience/cache.go:142`). An empty broker must not create a shared `quote:v1::{partner}:...` key across tenants.
  - `{partner}`: partner identifier (`partner-slow`, `partner-flaky`, `partner-degrading`).
  - `{sha256(normalized_risk)}`: SHA-256 hex digest (**design decision**, not required by the assignment, used to keep keys fixed-length and avoid storing raw PII such as CPF or plate in Redis key names) computed over all risk fields that affect the premium after normalization:
    - `vehicle.plate`: uppercased and trimmed (`internal/quotation/request.go:39`);
    - `coverage`: trimmed, defaulting to `"comprehensive"` when empty (`internal/quotation/request.go:30-35`);
    - all risk fields as defined in `internal/quotation/request.go`: `coverage` (`:13`), `driver.document` (`:17`), `driver.birth_year` (`:18`), `vehicle.plate` (`:22`), `vehicle.model` (`:23`), `vehicle.year` (`:24`), and `vehicle.value_cents` (`:25`), in canonical JSON/field order.

TTL, invalidation, LGPD disposal, failure policies, and discarded cache alternatives are in the [SAD appendix](sad-appendix.md#cache-policies). The key format and the cache decision remain above.


### 4.5 Fallback and Degraded Response Contract

#### Context and Decision

- **Context:** In the baseline, `Service.Quote` returns an error as soon as any single partner fails, and `internal/quotation/handler.go:82-90` responds with **HTTP 502**, discarding valid offers already obtained from other partners (`docs/enunciado.md:353-366`).
- **Chosen strategy (implemented):** **Single partial-response fallback**, `quotation.WithFallback()` (`internal/quotation/service.go:75-78`), off by default in the constructor and enabled in `cmd/quotation-api/wiring.go:42`:
  - **All 3 partners succeed (live or valid cache):** HTTP **200**, offers sorted by ascending premium, `degraded` omitted.
  - **1 or 2 partners succeed, remaining fail/open/timeout:** HTTP **200**, available offers sorted by ascending premium, plus an optional `degraded` block in `Response` (`internal/quotation/request.go:59-64`) naming each unavailable partner and reason (`circuit_open`, `timeout`, `upstream_error`).
  - **0 partners succeed (all 3 fail/open/timeout with no valid cache):** HTTP **503 Service Unavailable** with structured error body.
  - **Base path preserved:** When `WithFallback` is **not** passed (default `NewService`), the original HTTP **502** behavior remains untouched so `TestQuotesResponds502WithTheNameOfThePartnerThatWentDown` (`internal/quotation/handler_test.go:95`) stays green.
  - **Backward compatibility:** Only new optional JSON fields (`omitempty`) are added: on each quote, `source`, `original_quote_id`, and `queried_at`; on `Response` (`internal/quotation/request.go:59-64`), the `degraded` block (`internal/quotation/request.go:63`). No existing field is renamed or removed.
  - **Client cancellation:** When the client cancels or disconnects, `Service.Quote` returns the error (`internal/quotation/service.go:185-187`) and the handler keeps the base HTTP 502 via `respondPartnerFailure` (`internal/quotation/handler.go:72-91`). That is intentional in the PoC, because the client never reads the response. Cancellation is not part of the `degraded` block and is not a breaker failure (`partner_requests_total{outcome="canceled"}`). Responses to canceled clients are excluded from the availability SLI. A canceled request returns before `RecordQuotationResponse`, so it is not counted in `quotation_responses_total` (`internal/quotation/service.go:185-187`, `internal/quotation/telemetry.go:42-48`; `internal/quotation/telemetry.go:42-48`; `internal/quotation/telemetry_test.go:90-112`).


Response examples for the degraded contract are in the [SAD appendix](sad-appendix.md#fallback-examples). The contract itself remains above.

#### Traceability, Multi-Tenancy, and SUSEP Alignment

- Every offer served from cache in a complete or degraded response preserves its original query identifier, original timestamp, and origin indicator. The base `Response` fields are `internal/quotation/request.go:59-64`. Optional quote origin fields are on `partner.Quote` (`internal/partner/client.go:26-30`). **Design decision:** each quote carries the new optional fields `source` (`"partner"` or `"cache"`), `original_quote_id`, and `queried_at`. Expired quotes are **never** served when the breaker is open, preserving alignment with the LGPD disposal rule at the default ceiling of 300 s (§4.4).
- In production (**proposal**), the presented response — including whether it was degraded and which offers came from cache — is written synchronously to the 5-year WORM audit store keyed by tenant (`X-Tenant-Id`), ensuring SUSEP auditability without cross-tenant exposure (§5.1, §7.3).

#### Alternatives Discarded and Negative Consequences

- **Discarded — Stale cache fallback (e.g., 30 min TTL):** Rejected because serving expired offers conflicts with `valid_for_seconds` (partner default 300 s) and complicates LGPD disposal.
- **Discarded — Automatic retries with backoff:** Rejected because retrying `partner-degrading` amplifies concurrency saturation and pushes latency past the 2.5 s/5.0 s RNF budgets.
- **Discarded — Static/estimated price fallback:** Rejected because presenting non-binding estimated premiums violates insurance quotation compliance.
- **Negative consequences accepted:** Brokers receive fewer than 3 offers during a partner outage (degraded commercial experience, though strictly superior to HTTP 502); HTTP 200 alone no longer distinguishes complete from degraded responses, requiring explicit inspection of `degraded` and `quotation_responses_total` (RNF-03).

### 4.6 Optional Parallel Aggregation (`WithParallel`, Bonus)

**Decision record — parallel partner aggregation**

- **Context:** Sequential aggregation sums the latencies of all three partners (~1.5 s + ~0.2 s + ~0.2 s ≈ 1.90 s even with 1 request in flight, `docs/evidencias/baseline/README.md`). The assignment treats parallel aggregation as an optional bonus, after the mandatory sequential evidence (`docs/enunciado.md:406-414`). `partner-degrading` adds latency from its in-flight count, and there is no per-partner concurrency cap (L1, §4.8).
- **Options:**
  1. **Sequential default.** One partner call at a time. Quote latency is the sum of the partner latencies. `partner-degrading` sees one call from that request.
  2. **Parallel fan-out.** Query every partner at once. Quote latency approaches the slowest partner. One request can put three calls in flight together.
  3. **Hybrid or bounded fan-out.** Parallel calls with a concurrency cap per partner. A bulkhead is out of scope (`docs/enunciado.md:92`).
- **Choice (design decision):** Parallel fan-out as `WithParallel`, **off by default**. The official before/after report stays stage 1 against stage 2, with resilience on and parallelization off. Parallelization stays optional so the mandatory sequential evidence is not mixed with the bonus. The boot enables it only when `PARALLEL_AGGREGATION` is true (`internal/platform/config.go:99`, `cmd/quotation-api/wiring.go:39-48`, `docker-compose.yml:50`). `quotePartnersParallel` starts one goroutine per partner and waits for every call (`internal/quotation/service.go:133-157`). Aggregation, sort, fallback, cache, breaker, and the 2.5 s timeout stay the same as the serial path (`internal/quotation/service.go:100-112`, `internal/quotation/service.go:174-221`).
- **Consequences:**
  - Positive: miss latency is bounded by the slowest partner rather than the sum of the three. The aggregated quotes stay in ascending `premium_cents` order. With fallback on and a cache miss, both modes send one call to each partner, so the partner call count and the partner cost stay the same. A cache hit sends no partner call in either mode (`internal/resilience/cache.go:86-90`).
  - Negative: each quote still sends at most one call to each partner. Parallel fan-out does not add calls per quote. Under concurrent requests, every in-flight quote with a cache miss for `partner-degrading` that the breaker admits calls that partner at the same time, instead of only the fraction of quotes that are currently on that partner in the serial path, so that partner's in-flight count, and the degradation above 5, rises with the number of those admitted misses in flight (§6.1, L1). With fallback off, the serial path stops at the first partner failure (`internal/quotation/service.go:123-125`), while the parallel path has already started every partner call (`internal/quotation/service.go:138-148`). There is no concurrency cap. Each call still has the 2.5 s timeout (`internal/partner/client.go:37-38`, `internal/partner/client.go:55-63`), breaker admission (`internal/resilience/breaker.go:100-122`, `internal/resilience/quoter.go:83-92`), a half-open limit of 3 probes (`internal/resilience/breaker.go:114-119`), and the cache before the breaker. There is no transactional guarantee between the cache and the partner calls: concurrent misses may both call the partner and both SET, and last write wins (`internal/resilience/cache.go:93-99`, `internal/resilience/cache.go:163-166`). A cache write failure does not fail the quote; `storeQuote` records the SET error and still returns the partner quote (`internal/resilience/cache.go:96-99`, `internal/resilience/cache.go:163-166`). Parallel fan-out can raise simultaneous calls to `partner-degrading`. That partner adds 300 ms per in-flight call above 5, up to 6000 ms (`docs/enunciado.md:319-320`, `cmd/partner-mock/behavior.go:54-62`). Each call is still bounded by the 2.5 s client timeout (`internal/partner/client.go:37-38`). Stage 3 recorded 0 partner timeouts (`docs/evidencias/stage3-parallel-report.md:35-37`). Enabling parallelization from the start was discarded because it would change the p95 baseline before the mandatory mechanisms were measured.
- **Fan-out details:** `quotePartnersParallel` starts one goroutine per partner (`internal/quotation/service.go:138-148`). When that partner's `Quote` returns, the goroutine snapshots `ctx.Err()` and the missing reason (`internal/quotation/service.go:147`, `internal/quotation/service.go:159-170`). After `wg.Wait()` (`internal/quotation/service.go:150`), any panic recovered in a worker goroutine is raised again on the caller goroutine (`internal/quotation/service.go:141-145`, `internal/quotation/service.go:151-155`). The recovered value is re-raised; the worker goroutine stack trace is not preserved.

Stage 3 was measured in three runs on the target workstation at `0c0fd7c` with `export PARALLEL_AGGREGATION=true; make down && make reproduce`. The boot log showed `parallel_aggregation=true` in every run (`docs/evidencias/stage3-parallel-report.md:15-26`). Load-phase p95 was 205/199/200 ms, load-phase p99 was 213/216/219 ms, and load-phase throughput was 815.8/794.7/773.6 req/s. Each load phase returned 200/200 HTTP 200 (100%). Whole-run Prometheus counters, over all 210 requests of each run (10 baseline + 200 load), recorded 192 complete, 18 partial, and 0 refused, with 0 partner timeouts and one `partner-flaky` closed→open transition that was still open at the end of the run (`docs/evidencias/stage3-parallel-report.md:31-41`, `docs/evidencias/stage3-parallel-r1/prom-instant-quotation_responses_total.json:20`, `docs/evidencias/stage3-parallel-r1/prom-instant-quotation_responses_total.json:37`, `docs/evidencias/stage3-parallel-r1/prom-instant-quotation_responses_total.json:54`). Stage 2 R1 has the same whole-run counts, 192 complete / 18 partial / 0 refused over 210 requests (`docs/evidencias/after-r1/prom-instant-quotation_responses_total.json:20`, `docs/evidencias/after-r1/prom-instant-quotation_responses_total.json:37`, `docs/evidencias/after-r1/prom-instant-quotation_responses_total.json:54`, `docs/evidencias/before-after-report.md:61-73`). The official report's 185 complete and 15 partial are the stage 2 load phase only, 200 requests (`docs/evidencias/before-after-report.md:69-79`). The baseline phase is 10 requests with 5 distinct quotes, so 5 of those requests are cold (`docs/evidencias/before-after-report.md:3-4`, `cmd/loadgen/run.go:58`). With 10 samples, the loadgen nearest-rank p95 is the maximum (`cmd/loadgen/report.go:86-94`). That baseline-phase p95 was 1.69/1.68/1.68 s, versus 2.05 s in stage 2, about 18% lower, and baseline-phase throughput was 1.2 req/s versus 1.0 req/s (`docs/evidencias/stage3-parallel-report.md:39`, `docs/evidencias/stage3-parallel-report.md:47-48`, `docs/evidencias/stage3-parallel-r1/make-down-and-reproduce.txt:475`). Parallelism helps where partners are actually called, on the cold path. Under the standard load the cache dominates: load-phase throughput stays within run-to-run variation of stage 2, and load-phase p95 and p99 were 1 to 7 ms above stage 2 in all three runs. Three runs are not enough to claim a gain or a loss under load. Whole-run outcomes are identical to stage 2, and there were no extra timeouts or breaker transitions, so the §6 alert thresholds stay unchanged (`docs/evidencias/stage3-parallel-report.md:51`, `docs/evidencias/stage3-parallel-report.md:56-59`). The official report remains stage 1 × stage 2 (`docs/evidencias/before-after-report.md`). Stage 3 is complementary bonus evidence (`docs/evidencias/stage3-parallel-report.md:3`). Those stage 3 runs did not exercise a concurrent cold start on `partner-degrading`: the cold baseline phase is serial, and each run recorded only 5 `partner-degrading` calls (`docs/evidencias/stage3-parallel-report.md:25`, `docs/evidencias/stage3-parallel-report.md:41`).

| Metric | Stage 3, r1 / r2 / r3 |
|---|---|
| Load-phase p95 (200 requests) | 205 / 199 / 200 ms |
| Load-phase p99 (200 requests) | 213 / 216 / 219 ms |
| Load-phase throughput (200 requests) | 815.8 / 794.7 / 773.6 req/s |
| Load-phase HTTP 200; whole-run outcomes | Load phase: 200/200 (100%). Whole run, 210 requests: 192 complete / 18 partial / 0 refused |

### 4.7 C4 Level 3 — `quotation-api`: Protected Slice

C4 auto-layout routed edges through unrelated nodes. The same Level 3 components and relationships are drawn as a flowchart so each arrow stays on its own path.

```mermaid
flowchart LR
  subgraph api["quotation-api"]
    handler["HTTP Handler<br/>Tenant check; 200 / 502 / 503"]
    service["Quotation Service<br/>WithCache and WithFallback"]
    cache["Redis Cache<br/>Wraps one breaker Group"]
    breaker["Circuit Breaker<br/>One breaker per partner"]
    client["Partner Client<br/>Timeout 2.5 s"]
    metrics["Telemetry<br/>Business metrics, spans, breaker_transition"]
  end
  redis[("redis<br/>Quote cache")]
  partners["partners<br/>Partner HTTP APIs"]
  otel["otel-collector<br/>OTLP"]

  handler -->|Quote| service
  service -->|cache on| cache
  service -->|cache off| breaker
  cache -->|GET/SET| redis
  cache -->|miss| breaker
  breaker -->|admitted| client
  client -->|POST| partners
  metrics -->|OTLP| otel
```

### 4.8 Known Limits (Declared, Not Implemented in PoC)

| ID | Known Limit | Trigger That Exposes It | Effect on the Broker |
|---|---|---|---|
| **L1** | **No concurrency limit per partner** (bulkhead is out of scope, `docs/enunciado.md:92`) | Simultaneous cache-miss burst, full Redis outage (§7.4), or enabling `WithParallel` bonus (§4.6) | `partner-degrading` exceeds 5 concurrent calls and adds 300 ms per extra call (up to 6,000 ms, `docs/enunciado.md:319`); quotes stall until the 2.5 s timeout cuts the call and return degraded partial responses. |
| **L2** | **In-process circuit breaker state** (not shared across replicas) | Production deployment with 2 replicas (§4.9, §7.1) | Each replica discovers a partner outage independently; the same broker may receive a complete response from replica 1 and a partial response from replica 2; the failing partner receives up to 2× the half-open probes. |
| **L3** | **TTL is the time-based cache invalidation mechanism**; a format or pricing-rule change is invalidated by bumping the key prefix from `v1` to `v2` | An insurer changes its pricing table before the default ceiling of 300 s elapses, without a prefix bump | The broker receives the previous premium for up to the default ceiling of 300 s, still legally within `valid_for_seconds` (partner default 300 s). |
| **L4** | **No per-tenant rate limiting / quota** (rate limiting is out of scope) | One broker triggers a sudden spike of quote requests or cold cache misses | Other brokers experience higher latency and more partial responses due to shared partner and API capacity. |

### 4.9 Per-Replica Circuit Breaker Limit

Because breaker state lives in process memory (zero external coordination dependency), a 2-replica production deployment (§7.1) has two independent state machines per partner:
- Opening requires up to 3 consecutive failures **per replica** (up to 6 failures across the cluster before both replicas open).
- Half-open probing can send up to 3 probes **per replica** (up to 6 probes total).
- This trade-off is accepted to avoid turning Redis into a hard synchronous dependency for every partner call; if replica count scales beyond ~5–10 in future growth, shared or adaptive concurrency limiting becomes a future architectural evolution.

---

## 5. Implementation

### 5.1 Hosting Decision (Early Architectural Decision — Proposal)

The hosting options, residency rationale, and decision record are in the [SAD appendix](sad-appendix.md#hosting-options). The proposal remains Azure Brazil South active and Brazil Southeast pilot light (§7, §8).

---

## 6. Operations and Change Management

Business metrics named in §4.3 are implemented and exported by the current code (`cmd/quotation-api/wiring.go:15-35`, `internal/resilience/metrics.go:55-89`, `internal/resilience/metrics.go:102-147`, `internal/quotation/telemetry.go:42-58`). The Prometheus names are listed in §4.3 and in the process README. `http_client_request_duration_seconds` is exported by the base client instrumentation. Labels on `partner_requests_total` use `outcome`, not `result`.

### 6.1 Alerts

Exactly three alerts are defined. Each has a metric expression, a numeric threshold, a range window, a `for` duration, a severity, a linked SLO, and an action. The `job="quotation-api"` matcher is the scrape job in `deploy/prometheus/prometheus.yml:16`. **Design decision:** a ratio alert also requires a minimum volume of `0.1` requests per second, so a handful of calls cannot page. Each partner-alert volume guard uses the same outcome set as that alert's denominator, so canceled calls do not satisfy the guard. With no traffic the ratio is absent or NaN and the alert does not fire. Each expression below is in its own fenced block so it can be copied as one query.

| Alert | Metric expression | Threshold | Window | Severity | Linked SLO | Action |
|---|---|---|---|---|---|---|
| **PartnerBreakerOpen** | Rejection ratio of non-canceled partner calls, with the volume guard below. The counter is implemented (`internal/resilience/metrics.go:55-62`). `for: 5m`. **Design decision:** threshold `0.5` and `for: 5m`. | Rejection ratio `> 0.5`, held for 5 min | 5 min rate, `for: 5m` | warning | Breaker recovery in §4.3: a normal open period is 10 s | Run the runbook in §6.2 |
| **QuoteAvailabilityBurn** | Refused-response ratio, with the volume guard below. The counter is implemented (`internal/quotation/telemetry.go:42-58`). `for: 5m`. **Design decision:** `for: 5m` and the `0.1` volume guard. `partial` is an HTTP 200 degraded response and stays inside the useful responses. Client cancellations are excluded from the availability SLI (§4.2, §4.5) and are not `outcome="refused"`: a canceled request returns before `RecordQuotationResponse` (`internal/quotation/service.go:185-187`; `internal/quotation/telemetry.go:42-48`). | Refused ratio `> 0.05`, held for 5 min | 5 min rate, `for: 5m` | page | RNF-03: at least 95% HTTP 200 under the standard load | Check whether all three partners are failing. If a breaker is open, follow §6.2. If refusals rise and no breaker is open, check partner timeouts and Redis, then escalate to the operations owner. |
| **PartnerTimeoutRatioHigh** | Timeout ratio of completed partner calls, with the volume guard below. The counter is implemented (`internal/resilience/metrics.go:55-62`). `for: 10m`. **Design decision:** threshold `0.05` and `for: 10m`. | Timeout ratio `> 0.05`, held for 10 min | 5 min rate, `for: 10m` | warning | Partner calls stay inside the 2.5 s client timeout (§4.2) | Identify the partner from the `partner` label. If the timeout ratio stays above `0.05`, treat it as partner degradation and watch the breaker |

The PromQL expressions, the alert behavior notes, and the parallelization rollback are in the [SAD appendix](sad-appendix.md#alert-queries). The three thresholds stay as in the table above. Parallelization behavior is in §4.6. To turn parallel aggregation off, run `PARALLEL_AGGREGATION=false docker compose up -d --no-deps --force-recreate quotation-api` and confirm `parallel_aggregation=false` on the startup line.


The breaker evidence order and the official R2 declaration are in the [SAD appendix](sad-appendix.md#breaker-evidence). The mandatory panels remain in §6.1.


The runbook steps are in the [SAD appendix](sad-appendix.md#runbook). On this alert, check the named partner, the breaker panels, and Redis, and do not flush the cache or disable the breaker.

### 6.3 TTL change management

The TTL rollout, rollback, key-prefix invalidation, and verification steps are in the [SAD appendix](sad-appendix.md#ttl-change-detail). A ceiling change needs the architecture owner and the operations owner. A value above 300 s is rejected at startup. The default ceiling remains 300 s (§4.2).


---

## 7. Disaster Recovery

This section is a production proposal. The local PoC implements the behaviors that recovery depends on, and those behaviors are cited below. Cloud resources stay proposals.

- **Redis is a cache only.** A successful quote is stored with TTL `min(ceiling, valid_for_seconds)` (`internal/resilience/cache.go:145-147`, `internal/resilience/cache.go:169-178`). A GET failure is a miss, and a SET failure does not change the response (`internal/resilience/cache.go:119`, `internal/resilience/cache.go:164-165`). The local Redis runs with persistence off (`docker-compose.yml:143`). There is no quote state to restore after Redis loss or failover. The cache warms from new partner responses.
- **Cold cache after failover.** Until the cache refills, partner load returns toward the uncached rate. The production hit rate is the requote assumption **A-01**: 30% of quotes from the same broker repeat the same normalized risk within the default 300 s ceiling (§1.4). The ~98% synthetic load hit rate is excluded (§3.2). The cache refills on demand as quotes miss. The hit rate is expected to approach A-01 as the same risks repeat. An entry remains for at most `min(ceiling, valid_for_seconds)` and then has to be fetched again.
- **Breakers start closed.** Each replica holds one in-memory breaker per partner (§4.9). `NewBreaker` starts in `closed` (`internal/resilience/breaker.go:52-59`). A restarted or failed-over `quotation-api` process therefore starts with closed breakers. The first calls reach the partners until three consecutive failures open that replica's breaker (§4.3).
- **Configuration comes from the environment.** `main.go` loads `platform.Config` from the process environment (`cmd/quotation-api/main.go:37`, `internal/platform/config.go:65-102`). The frozen resilience variables are `PARTNER_TIMEOUT`, `BREAKER_FAILURE_THRESHOLD`, `BREAKER_OPEN_DURATION`, `BREAKER_HALF_OPEN_PROBES`, `CACHE_TTL_CEILING`, and `REDIS_TIMEOUT` (§4.2). A DR replica must receive those same values, and `TENANTS` must match the active region so the same brokers are accepted (`internal/platform/config.go:72`). `REDIS_ADDR` and `OTEL_EXPORTER_OTLP_ENDPOINT` are environment-specific: the Brazil Southeast replica uses that region's Redis and collector (`docker-compose.yml:48-49`, `internal/platform/config.go:148-149`). The startup line prints the effective configuration (`cmd/quotation-api/main.go:67-69`).
- **Consistency with §3 and §6.** RF-03 and §7.3 keep the 5-year WORM audit. RF-06 and §7.5 keep HTTP 200 with a `degraded` block when one partner is unavailable. The default cache ceiling remains 300 s, the partner timeout remains 2.5 s, and the Redis timeout remains 50 ms (§4.2, §6.3). Section 6 already treats a process recreate as resetting in-memory breakers to closed.

The DR topology, RTO and RPO table, WORM reconciliation, the three recovery scenarios, the production diagram, and the test cadence are in the [SAD appendix](sad-appendix.md#dr-detail). Open checks remain: the Brazil Southeast allowlist, the DR partner-egress path, and the WORM plus Object Replication test.


---

## 8. Technologies, Costs, and Personnel (TCO)

### 8.0 Measured after results (stage 2, R1)

These figures are the same load-phase numbers as §5. They come from R1, `make down && make reproduce`, on commit `c881f64`, with defaults, 200 requests and 50 in flight (`docs/evidencias/before-after-report.md:12-21`, `docs/evidencias/after-commit.txt:1`, `docs/evidencias/after-r1/effective-config.txt:2`). Stage 2 is this delivery with cache, breaker and fallback on, and parallelization off. The official before/after report is stage 1 × stage 2. Stage 3, the optional parallelization bonus, is complementary evidence in §4.6: three runs on the target workstation at `0c0fd7c` recorded load-phase p95 205/199/200 ms, load-phase p99 213/216/219 ms, load-phase throughput 815.8/794.7/773.6 req/s, and load-phase HTTP 200 200/200. Whole-run outcomes, over all 210 requests of each run (10 baseline + 200 load), were 192 complete, 18 partial, and 0 refused, the same whole-run counts as stage 2 R1 (`docs/evidencias/after-r1/prom-instant-quotation_responses_total.json:20`, `docs/evidencias/before-after-report.md:69-73`). The 185 complete and 15 partial in the table below are the stage 2 load phase only, 200 requests. The baseline phase is 10 requests, 5 of them cold, and with 10 samples the loadgen p95 equals the maximum (`cmd/loadgen/report.go:86-94`). That baseline-phase p95 was 1.69/1.68/1.68 s versus 2.05 s in stage 2, about 18% lower. Under the standard load, load-phase throughput stays within run-to-run variation of stage 2, and load-phase p95 and p99 were 1 to 7 ms above stage 2 in all three runs; three runs are not enough to claim a gain or a loss under load (`docs/evidencias/stage3-parallel-report.md:33-39`, `docs/evidencias/stage3-parallel-report.md:47-57`, `docs/evidencias/before-after-report.md:8-10`).

| Metric | Before (stage 1) | After (stage 2, R1) | Source |
|---|---|---|---|
| p95 | 8.01 s | 198 ms | `docs/evidencias/before-after-report.md:36`, `docs/evidencias/baseline/make-down-and-reproduce-before.txt:480`, `docs/evidencias/after-r1/make-down-and-reproduce-after.txt:514` |
| p99 | 8.03 s | 212 ms | `docs/evidencias/before-after-report.md:37`, `docs/evidencias/baseline/make-down-and-reproduce-before.txt:480`, `docs/evidencias/after-r1/make-down-and-reproduce-after.txt:514` |
| HTTP 200 | 120/200 (60%) | 200/200 successful (100%), of which 185 complete (92.5%) and 15 partial (7.5%) | `docs/evidencias/before-after-report.md:38`, `docs/evidencias/before-after-report.md:71-79`, `docs/evidencias/baseline/make-down-and-reproduce-before.txt:479`, `docs/evidencias/after-r1/make-down-and-reproduce-after.txt:513` |
| Throughput | 8.0 req/s | 799.3 req/s | `docs/evidencias/before-after-report.md:39`, `docs/evidencias/baseline/make-down-and-reproduce-before.txt:481`, `docs/evidencias/after-r1/make-down-and-reproduce-after.txt:515` |
| RNF-04 all-hit p95 | no cache | 18.967 ms (n=160), against the 100 ms target | `docs/evidencias/before-after-report.md:115-118` |

**RNF verdicts for the R1 load phase.** Targets are the section 3 proposals. Measured values are the evidence cited in the table above.
- **RNF-01: met.** Target p95 ≤ 2.5 s (`docs/sad.md:183`). Measured p95 198 ms (`docs/evidencias/before-after-report.md:36`, `docs/evidencias/after-r1/make-down-and-reproduce-after.txt:514`).
- **RNF-02: met.** Target p99 ≤ 5.0 s (`docs/sad.md:184`). Measured p99 212 ms (`docs/evidencias/before-after-report.md:37`, `docs/evidencias/after-r1/make-down-and-reproduce-after.txt:514`).
- **RNF-03: met.** The target is ≥ 95% HTTP 200, with complete and degraded reported separately (`docs/sad.md:185`). The run measured 200/200 successful (100%), of which 185 complete (92.5%) and 15 partial (7.5%) (`docs/evidencias/before-after-report.md:38`, `docs/evidencias/before-after-report.md:77-79`, `docs/evidencias/after-r1/make-down-and-reproduce-after.txt:513`). Under RNF-03 a partial HTTP 200 counts as a success (`docs/sad.md:185`, `docs/sad.md:411`).

The production cost basis below keeps the A-01 30% requote premise. The load test repeats five identical risks, so its near-total hit rate is a lab artifact and is not used for cost (`docs/evidencias/README.md:29`, `docs/evidencias/before-after-report.md:4`).

### 8.1 Volume, Partner Pricing, and Exchange Rate Assumptions

| Assumption | Value | Source |
|---|---|---|
| Cost per partner query | R$ 0.04 | Assignment domain (`docs/enunciado.md:42-59`, `docs/enunciado.md:584`) |
| Partner queries per quote | 3 | Assignment domain (`docs/enunciado.md:585`) |
| Quotes per business day | 120,000 | Assignment domain (`docs/enunciado.md:586`) |
| Partner queries per business day | 360,000 | 120,000 × 3 (`docs/enunciado.md:42-59`, `docs/enunciado.md:590`) |
| Business days per month | 22 | Assignment domain (`docs/enunciado.md:588`) |
| Monthly partner cost without cache | 360,000 × R$ 0.04 × 22 = **R$ 316,800** | Exact product; `docs/enunciado.md:590` rounds this to about R$ 317,000 |
| Monthly gross revenue | 120,000 × R$ 0.25 × 22 = **R$ 660,000** | Assignment domain (`docs/enunciado.md:587`, `docs/enunciado.md:591`) |
| Requote rate within the default cache TTL ceiling of 300 s (same broker & risk) | **30%** | **ASSUMPTION A-01** |
| Effective cache hit rate | Equal to requote rate | **ASSUMPTION** (upper bound; actual hit rate can be slightly lower because errors are not cached) |
| Audit record size | **1 to 2 KB** | **ASSUMPTION A-02** |
| USD → BRL exchange rate | **R$ 5.66 to R$ 5.79 per USD 1.00** | **ASSUMPTION A-04**: Banco Central do Brasil PTAX selling rate Dec 15–31, 2026 (min R$ 5.6568 on Dec 23; max R$ 5.7868 on Dec 15; R$ 5.6768 on Dec 31, 2026 10:03 BRT), consulted 2026-12-31 at `https://olinda.bcb.gov.br/olinda/servico/PTAX/versao/v1/odata/CotacaoDolarPeriodo`. Excludes IOF and bank spread. |

### 8.2 Monthly Partner Cost by Hit Rate Scenario

Formula: `Monthly partner cost = R$ 316,800 × (1 − h)`.

| Scenario | Assumed Hit Rate (`h`) | Partner Queries / Month | Monthly Partner Cost | Monthly Savings vs. Today | Savings (% of Revenue) | Partner Cost (% of Revenue) |
|---|---|---:|---:|---:|---:|---:|
| Today (no cache) | 0% | 7,920,000 | R$ 316,800 | R$ 0 | 0.0% | 48.0% |
| Low sensitivity | 5% | 7,524,000 | R$ 300,960 | R$ 15,840 | 2.4% | 45.6% |
| Moderate sensitivity | 20% | 6,336,000 | R$ 253,440 | R$ 63,360 | 9.6% | 38.4% |
| **Base assumption (A-01)** | **30%** | **5,544,000** | **R$ 221,760** | **R$ 95,040** | **14.4%** | **33.6%** |
| High sensitivity | 40% | 4,752,000 | R$ 190,080 | R$ 126,720 | 19.2% | 28.8% |

The R1 lab hit rate of 573/630 = 90.95% is a lab artifact and is not used for cost. It stays in the evidence, not in this cost table (`docs/evidencias/README.md:29`).

The Azure line-item prices, the Brazil Southeast pilot-light lines, and the Redis memory estimate are in the [SAD appendix](sad-appendix.md#cloud-price-lines). The monthly totals used by the verdict remain in §8.3 and §8.6.

The audit-volume derivation and the on-premise estimate are in the [SAD appendix](sad-appendix.md#audit-and-onprem). The verdict in §8.6 uses those results.

The break-even and payback derivation and table are in the [SAD appendix](sad-appendix.md#payback-table). Break-even stays about 0.7% to 0.8%. The hosting verdict remains Azure, because the partner-cost reduction at the A-01 30% premise exceeds the added cloud cost.

### 8.7 Cost Limits and Open Items

- On-premise hardware/colocation/operations and cloud operations labor are unquoted **ASSUMPTIONS**; real procurement requires formal quotes.
- **DR partner egress premise.** The cold-cache failover egress derivation is in the [SAD appendix](sad-appendix.md#dr-egress). The premise range is USD 0.00–0.0039 per failover. Verification of the DR egress path remains open.
- **Failover cost bound:** the cold-cache partner cost during failover, including the R$ 2,400 region-recovery figure, is an upper bound. It charges the uncached rate for the whole recovery window and is not a measurement of the warm-up alone (§7.6).
- Exchange rate (**A-04**) excludes Brazilian IOF and banking spread.
