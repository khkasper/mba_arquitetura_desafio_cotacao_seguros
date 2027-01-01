package resilience

import (
	"context"
	"errors"
	"log/slog"
	"net/http/httptrace"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/cache"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/partner"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/platform"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/quotation"
)

type sendingStub struct {
	mu    sync.Mutex
	err   error
	quote partner.Quote
}

func (s *sendingStub) Quote(ctx context.Context, p platform.Partner, _ any) (partner.Quote, error) {
	if trace := httptrace.ContextClientTrace(ctx); trace != nil && trace.WroteHeaders != nil {
		trace.WroteHeaders()
	}
	s.mu.Lock()
	err := s.err
	quote := s.quote
	s.mu.Unlock()
	if err != nil {
		return partner.Quote{}, err
	}
	if quote.Partner == "" {
		quote.Partner = p.Name
	}
	if quote.QuoteID == "" {
		quote.QuoteID = p.Name + "-quote"
	}
	if quote.ValidForSeconds == 0 {
		quote.ValidForSeconds = 300
	}
	return quote, nil
}

func (s *sendingStub) setErr(err error) {
	s.mu.Lock()
	s.err = err
	s.mu.Unlock()
}

type recordingHandler struct {
	mu      sync.Mutex
	records []map[string]any
}

func (h *recordingHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h *recordingHandler) Handle(_ context.Context, record slog.Record) error {
	fields := map[string]any{"msg": record.Message, "level": record.Level.String()}
	record.Attrs(func(attr slog.Attr) bool {
		fields[attr.Key] = attr.Value.Any()
		return true
	})
	h.mu.Lock()
	h.records = append(h.records, fields)
	h.mu.Unlock()
	return nil
}

func (h *recordingHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *recordingHandler) WithGroup(string) slog.Handler      { return h }

func (h *recordingHandler) snapshot() []map[string]any {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]map[string]any, len(h.records))
	copy(out, h.records)
	return out
}

func installTelemetry(t *testing.T) (*sdkmetric.ManualReader, *recordingHandler) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	prevMeter := otel.GetMeterProvider()
	otel.SetMeterProvider(provider)
	handler := &recordingHandler{}
	prevLogger := slog.Default()
	slog.SetDefault(slog.New(handler))
	t.Cleanup(func() {
		otel.SetMeterProvider(prevMeter)
		slog.SetDefault(prevLogger)
		_ = provider.Shutdown(context.Background())
	})
	return reader, handler
}

func collectMetrics(t *testing.T, reader *sdkmetric.ManualReader) metricdata.ResourceMetrics {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect: %v", err)
	}
	return rm
}

func metricByName(rm metricdata.ResourceMetrics, name string) (metricdata.Metrics, bool) {
	for _, scope := range rm.ScopeMetrics {
		for _, metric := range scope.Metrics {
			if metric.Name == name {
				return metric, true
			}
		}
	}
	return metricdata.Metrics{}, false
}

func gaugeValueFor(t *testing.T, rm metricdata.ResourceMetrics, partner string) int64 {
	t.Helper()
	metric, ok := metricByName(rm, "circuit_breaker.state")
	if !ok {
		t.Fatal("circuit_breaker.state missing")
	}
	gauge, ok := metric.Data.(metricdata.Gauge[int64])
	if !ok {
		t.Fatalf("circuit_breaker.state data %T, want Gauge[int64]", metric.Data)
	}
	for _, point := range gauge.DataPoints {
		if attr, ok := point.Attributes.Value(attribute.Key("partner")); ok && attr.AsString() == partner {
			return point.Value
		}
	}
	t.Fatalf("no circuit_breaker.state point for %s", partner)
	return 0
}

func counterValue(t *testing.T, rm metricdata.ResourceMetrics, name string, want map[string]string) int64 {
	t.Helper()
	metric, ok := metricByName(rm, name)
	if !ok {
		return 0
	}
	sum, ok := metric.Data.(metricdata.Sum[int64])
	if !ok {
		t.Fatalf("%s data %T, want Sum[int64]", name, metric.Data)
	}
	for _, point := range sum.DataPoints {
		match := true
		for key, value := range want {
			attr, ok := point.Attributes.Value(attribute.Key(key))
			if !ok || attr.AsString() != value {
				match = false
				break
			}
		}
		if match {
			return point.Value
		}
	}
	return 0
}

func wiredGroup(partners []platform.Partner, next quotation.Quoter, cfg Config) *Group {
	prev := cfg.OnTransition
	cfg.OnTransition = func(partner string, from, to State) {
		RecordBreakerTransition(partner, from, to)
		if prev != nil {
			prev(partner, from, to)
		}
	}
	return NewGroup(partners, next, cfg)
}

func TestGaugePublishesRecordedStateAndStaysOpenAfterTimeout(t *testing.T) {
	reader, _ := installTelemetry(t)
	clock := &fakeClock{now: time.Unix(0, 0)}
	stub := &sendingStub{err: failErr("partner-flaky")}
	group := wiredGroup([]platform.Partner{{Name: "partner-flaky"}}, stub, testConfig(clock))
	if err := BindBreakerState(group); err != nil {
		t.Fatalf("BindBreakerState: %v", err)
	}
	p := platform.Partner{Name: "partner-flaky"}

	if got := gaugeValueFor(t, collectMetrics(t, reader), "partner-flaky"); got != 0 {
		t.Fatalf("boot gauge %d, want 0 closed", got)
	}

	for i := 0; i < 3; i++ {
		_, _ = group.Quote(context.Background(), p, nil)
	}
	if got := group.Breaker("partner-flaky").RecordedState(); got != StateOpen {
		t.Fatalf("recorded state %q, want open", got)
	}
	if got := gaugeValueFor(t, collectMetrics(t, reader), "partner-flaky"); got != 2 {
		t.Fatalf("open gauge %d, want 2", got)
	}

	clock.Advance(10 * time.Second)
	if got := group.Breaker("partner-flaky").State(); got != StateHalfOpen {
		t.Fatalf("effective state %q, want half_open", got)
	}
	if got := group.Breaker("partner-flaky").RecordedState(); got != StateOpen {
		t.Fatalf("recorded state after timeout %q, want open", got)
	}
	if got := gaugeValueFor(t, collectMetrics(t, reader), "partner-flaky"); got != 2 {
		t.Fatalf("gauge after timeout %d, want 2 until the next admission", got)
	}

	stub.setErr(nil)
	if _, err := group.Quote(context.Background(), p, nil); err != nil {
		t.Fatalf("probe: %v", err)
	}
	if got := gaugeValueFor(t, collectMetrics(t, reader), "partner-flaky"); got != 0 {
		t.Fatalf("gauge after successful probe %d, want 0", got)
	}
}

func TestTransitionsCounterAndSlogOnCloseCycleAndFailedProbe(t *testing.T) {
	reader, logs := installTelemetry(t)
	clock := &fakeClock{now: time.Unix(0, 0)}
	stub := &sendingStub{err: failErr("partner-flaky")}
	group := wiredGroup([]platform.Partner{{Name: "partner-flaky"}}, stub, testConfig(clock))
	p := platform.Partner{Name: "partner-flaky"}
	req := partnerReq("corretora-a")

	for i := 0; i < 3; i++ {
		_, _ = group.Quote(context.Background(), p, req)
	}
	clock.Advance(10 * time.Second)
	stub.setErr(nil)
	if _, err := group.Quote(context.Background(), p, req); err != nil {
		t.Fatalf("successful probe: %v", err)
	}

	rm := collectMetrics(t, reader)
	if got := counterValue(t, rm, "circuit_breaker.transitions", map[string]string{"partner": "partner-flaky", "from": "closed", "to": "open"}); got != 1 {
		t.Fatalf("closed->open %d, want 1", got)
	}
	if got := counterValue(t, rm, "circuit_breaker.transitions", map[string]string{"partner": "partner-flaky", "from": "open", "to": "half_open"}); got != 1 {
		t.Fatalf("open->half_open %d, want 1", got)
	}
	if got := counterValue(t, rm, "circuit_breaker.transitions", map[string]string{"partner": "partner-flaky", "from": "half_open", "to": "closed"}); got != 1 {
		t.Fatalf("half_open->closed %d, want 1", got)
	}

	records := logs.snapshot()
	if len(records) != 3 {
		t.Fatalf("slog records %d, want 3: %+v", len(records), records)
	}
	assertTransitionLog(t, records[0], "closed", "open", 0, 3)
	assertTransitionLog(t, records[1], "open", "half_open", 0, 3)
	assertTransitionLog(t, records[2], "half_open", "closed", 1, 4)

	stub.setErr(failErr("partner-flaky"))
	for i := 0; i < 3; i++ {
		_, _ = group.Quote(context.Background(), p, req)
	}
	clock.Advance(10 * time.Second)
	if _, err := group.Quote(context.Background(), p, req); err == nil {
		t.Fatal("failed probe succeeded")
	}
	rm = collectMetrics(t, reader)
	if got := counterValue(t, rm, "circuit_breaker.transitions", map[string]string{"partner": "partner-flaky", "from": "half_open", "to": "open"}); got != 1 {
		t.Fatalf("half_open->open %d, want 1", got)
	}
	records = logs.snapshot()
	last := records[len(records)-1]
	assertTransitionLog(t, last, "half_open", "open", 1, 8)
}

func TestBreakerTransitionSlogHasNoPersonalData(t *testing.T) {
	_, logs := installTelemetry(t)
	clock := &fakeClock{now: time.Unix(0, 0)}
	stub := &sendingStub{err: failErr("partner-flaky")}
	group := wiredGroup([]platform.Partner{{Name: "partner-flaky"}}, stub, testConfig(clock))
	req := partnerReq("corretora-a")
	for i := 0; i < 3; i++ {
		_, _ = group.Quote(context.Background(), platform.Partner{Name: "partner-flaky"}, req)
	}

	forbidden := []string{"12345678901", "ABC1D23", "abc1d23", "quote_id", "quote:v1:", "Gol 1.0"}
	for _, record := range logs.snapshot() {
		blob := stringify(record)
		for _, item := range forbidden {
			if strings.Contains(blob, item) {
				t.Fatalf("slog record contains %q: %s", item, blob)
			}
		}
		if record["partner"] != "partner-flaky" {
			t.Fatalf("partner field %v", record["partner"])
		}
	}
}

func TestCanceledCallIsRecordedAsCanceledNotFailure(t *testing.T) {
	reader, _ := installTelemetry(t)
	clock := &fakeClock{now: time.Unix(0, 0)}
	stub := &sendingStub{err: context.Canceled}
	group := wiredGroup([]platform.Partner{{Name: "partner-flaky"}}, stub, testConfig(clock))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	for i := 0; i < 3; i++ {
		_, err := group.Quote(ctx, platform.Partner{Name: "partner-flaky"}, nil)
		if err == nil {
			t.Fatal("expected canceled call to return an error")
		}
	}
	if got := group.Breaker("partner-flaky").RecordedState(); got != StateClosed {
		t.Fatalf("canceled calls opened the breaker: %q", got)
	}
	rm := collectMetrics(t, reader)
	if got := counterValue(t, rm, "partner.requests", map[string]string{"partner": "partner-flaky", "outcome": "canceled"}); got != 3 {
		t.Fatalf("canceled count %d, want 3", got)
	}
	if got := counterValue(t, rm, "partner.requests", map[string]string{"partner": "partner-flaky", "outcome": "error"}); got != 0 {
		t.Fatalf("error count %d, want 0", got)
	}
}

func TestCacheHitMissAndErrorMetrics(t *testing.T) {
	reader, _ := installTelemetry(t)
	clock := &fakeClock{now: time.Unix(1_700_000_000, 0).UTC()}
	store := cache.NewMemory(clock.Now)
	next := &sendingStub{quote: liveQuote()}
	cached := cachedQuoter(t, store, next, clock, 300*time.Second)
	p := platform.Partner{Name: "partner-slow"}
	req := partnerReq("corretora-a")

	if _, err := cached.Quote(context.Background(), p, req); err != nil {
		t.Fatalf("miss Quote: %v", err)
	}
	if _, err := cached.Quote(context.Background(), p, req); err != nil {
		t.Fatalf("hit Quote: %v", err)
	}

	failing := &errorStore{getErr: errors.New("redis down"), setErr: errors.New("redis down")}
	broken, err := NewCachedQuoter(next, failing, 300*time.Second)
	if err != nil {
		t.Fatalf("NewCachedQuoter: %v", err)
	}
	if _, err := broken.Quote(context.Background(), p, partnerReq("corretora-b")); err != nil {
		t.Fatalf("fail-open Quote: %v", err)
	}

	rm := collectMetrics(t, reader)
	if got := counterValue(t, rm, "cache.requests", map[string]string{"partner": "partner-slow", "result": "miss"}); got < 1 {
		t.Fatalf("cache miss %d, want >= 1", got)
	}
	if got := counterValue(t, rm, "cache.requests", map[string]string{"partner": "partner-slow", "result": "hit"}); got != 1 {
		t.Fatalf("cache hit %d, want 1", got)
	}
	if got := counterValue(t, rm, "cache.errors", map[string]string{"operation": "get"}); got != 1 {
		t.Fatalf("cache get errors %d, want 1", got)
	}
	if got := counterValue(t, rm, "cache.errors", map[string]string{"operation": "set"}); got != 1 {
		t.Fatalf("cache set errors %d, want 1", got)
	}
}

func TestResilienceQuoteSpanMarksShortCircuitAndCacheHit(t *testing.T) {
	_, _ = installTelemetry(t)
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	prev := otel.GetTracerProvider()
	otel.SetTracerProvider(provider)
	t.Cleanup(func() {
		otel.SetTracerProvider(prev)
		_ = provider.Shutdown(context.Background())
	})

	clock := &fakeClock{now: time.Unix(0, 0)}
	stub := &sendingStub{err: failErr("partner-flaky")}
	group := wiredGroup([]platform.Partner{{Name: "partner-flaky"}}, stub, testConfig(clock))
	p := platform.Partner{Name: "partner-flaky"}
	for i := 0; i < 3; i++ {
		_, _ = group.Quote(context.Background(), p, nil)
	}
	_, err := group.Quote(context.Background(), p, nil)
	if !errors.Is(err, ErrCircuitOpen) {
		t.Fatalf("short-circuit error %v", err)
	}

	found := false
	for _, span := range recorder.Ended() {
		if span.Name() != "resilience.quote" {
			continue
		}
		attrs := map[string]string{}
		var short bool
		for _, attr := range span.Attributes() {
			switch string(attr.Key) {
			case "partner.outcome":
				attrs["partner.outcome"] = attr.Value.AsString()
			case "circuit_breaker.short_circuited":
				short = attr.Value.AsBool()
			}
		}
		if attrs["partner.outcome"] == "rejected" && short {
			found = true
		}
		for _, attr := range span.Attributes() {
			key := string(attr.Key)
			if key == "driver.document" || key == "vehicle.plate" || key == "quote_id" {
				t.Fatalf("forbidden span attribute %s", key)
			}
		}
	}
	if !found {
		t.Fatal("short-circuit resilience.quote span missing")
	}

	clock = &fakeClock{now: time.Unix(1_700_000_000, 0).UTC()}
	store := cache.NewMemory(clock.Now)
	hitStub := &sendingStub{quote: liveQuote()}
	hitGroup := wiredGroup([]platform.Partner{{Name: "partner-slow"}}, hitStub, testConfig(clock))
	cached := cachedQuoter(t, store, hitGroup, clock, 300*time.Second)
	pSlow := platform.Partner{Name: "partner-slow"}
	req := partnerReq("corretora-a")
	if _, err := cached.Quote(context.Background(), pSlow, req); err != nil {
		t.Fatalf("cache miss Quote: %v", err)
	}
	if _, err := cached.Quote(context.Background(), pSlow, req); err != nil {
		t.Fatalf("cache hit Quote: %v", err)
	}

	hitFound := false
	for _, span := range recorder.Ended() {
		if span.Name() != "resilience.quote" {
			continue
		}
		attrs := spanAttrMap(span.Attributes())
		if attrs["partner"] == "partner-slow" && attrs["cache.result"] == "hit" {
			hitFound = true
			if _, ok := attrs["partner.outcome"]; ok {
				t.Fatal("cache-hit span must omit partner.outcome")
			}
			if attrs["circuit_breaker.short_circuited"] != "false" {
				t.Fatalf("cache-hit short_circuited %q, want false", attrs["circuit_breaker.short_circuited"])
			}
		}
	}
	if !hitFound {
		t.Fatal("cache-hit resilience.quote span missing")
	}

	rootRecorder := tracetest.NewSpanRecorder()
	rootProvider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rootRecorder))
	otel.SetTracerProvider(rootProvider)
	t.Cleanup(func() { _ = rootProvider.Shutdown(context.Background()) })

	svc := quotation.NewService([]platform.Partner{pSlow}, hitGroup, quotation.WithCache(func(q quotation.Quoter) quotation.Quoter {
		wrapped, wrapErr := NewCachedQuoter(q, store, 300*time.Second)
		if wrapErr != nil {
			t.Fatalf("NewCachedQuoter: %v", wrapErr)
		}
		wrapped.(*CachedQuoter).now = clock.Now
		return wrapped
	}), quotation.WithFallback())

	ctx, root := otel.Tracer("test").Start(context.Background(), "POST /quotes")
	if _, err := svc.Quote(ctx, "corretora-a", sampleRisk()); err != nil {
		t.Fatalf("root Quote: %v", err)
	}
	root.End()

	var rootSpan sdktrace.ReadOnlySpan
	for _, span := range rootRecorder.Ended() {
		if span.Name() == "POST /quotes" {
			rootSpan = span
		}
	}
	if rootSpan == nil {
		t.Fatal("root span missing")
	}
	rootAttrs := spanAttrMap(rootSpan.Attributes())
	if rootAttrs["cache.result"] != "all_hit" {
		t.Fatalf("root cache.result %q, want all_hit", rootAttrs["cache.result"])
	}
	if rootAttrs["cache.hits"] != "1" {
		t.Fatalf("root cache.hits %q, want 1", rootAttrs["cache.hits"])
	}
	if rootAttrs["cache.skipped"] != "false" {
		t.Fatalf("root cache.skipped %q, want false", rootAttrs["cache.skipped"])
	}
	if rootAttrs["circuit_breaker.short_circuited_count"] != "0" {
		t.Fatalf("root short_circuited_count %q, want 0", rootAttrs["circuit_breaker.short_circuited_count"])
	}
	if rootAttrs["quotation.outcome"] != "complete" {
		t.Fatalf("root quotation.outcome %q, want complete", rootAttrs["quotation.outcome"])
	}
}

func spanAttrMap(attrs []attribute.KeyValue) map[string]string {
	out := make(map[string]string, len(attrs))
	for _, attr := range attrs {
		switch attr.Value.Type() {
		case attribute.BOOL:
			if attr.Value.AsBool() {
				out[string(attr.Key)] = "true"
			} else {
				out[string(attr.Key)] = "false"
			}
		case attribute.INT64:
			out[string(attr.Key)] = strconv.FormatInt(attr.Value.AsInt64(), 10)
		default:
			out[string(attr.Key)] = attr.Value.AsString()
		}
	}
	return out
}

func assertTransitionLog(t *testing.T, record map[string]any, from, to string, halfOpenProbes, callsSent int64) {
	t.Helper()
	if record["msg"] != "breaker_transition" {
		t.Fatalf("msg %v, want breaker_transition", record["msg"])
	}
	if record["level"] != "INFO" {
		t.Fatalf("level %v, want INFO", record["level"])
	}
	if record["from"] != from || record["to"] != to {
		t.Fatalf("transition %v -> %v, want %s -> %s", record["from"], record["to"], from, to)
	}
	if record["partner"] != "partner-flaky" {
		t.Fatalf("partner %v", record["partner"])
	}
	if got := asInt64(record["half_open_probes"]); got != halfOpenProbes {
		t.Fatalf("half_open_probes %v, want %d", record["half_open_probes"], halfOpenProbes)
	}
	if got := asInt64(record["calls_sent"]); got != callsSent {
		t.Fatalf("calls_sent %v, want %d", record["calls_sent"], callsSent)
	}
}

func asInt64(v any) int64 {
	switch n := v.(type) {
	case int64:
		return n
	case int:
		return int64(n)
	default:
		return -1
	}
}

func stringify(record map[string]any) string {
	var b strings.Builder
	for key, value := range record {
		b.WriteString(key)
		b.WriteByte('=')
		b.WriteString(strings.TrimSpace(strings.ReplaceAll(toString(value), "\n", " ")))
		b.WriteByte(' ')
	}
	return b.String()
}

func toString(v any) string {
	switch typed := v.(type) {
	case string:
		return typed
	default:
		return ""
	}
}
