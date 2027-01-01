package quotation_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/cache"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/partner"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/platform"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/quotation"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/resilience"
)

func parallelCacheWrap(t *testing.T, store cache.Store) func(quotation.Quoter) quotation.Quoter {
	t.Helper()
	return func(q quotation.Quoter) quotation.Quoter {
		cached, err := resilience.NewCachedQuoter(q, store, 300*time.Second)
		if err != nil {
			t.Fatalf("NewCachedQuoter: %v", err)
		}
		return cached
	}
}

func TestParallelCacheHitSkipsTheInnerQuoterAndTheBreaker(t *testing.T) {
	clock := &serviceClock{now: time.Unix(1_700_000_000, 0).UTC()}
	client := &stubClient{quote: partner.Quote{
		Partner:         "partner-slow",
		QuoteID:         "partner-slow-abc",
		PremiumCents:    84210,
		Currency:        "BRL",
		ValidForSeconds: 300,
	}}
	partners := []platform.Partner{{Name: "partner-slow", BaseURL: "http://slow"}}
	group := resilience.NewGroup(partners, client, resilience.Config{
		FailureThreshold:         3,
		OpenTimeout:              10 * time.Second,
		HalfOpenMaxProbes:        3,
		HalfOpenSuccessThreshold: 1,
		Now:                      clock.Now,
	})
	store := cache.NewMemory(clock.Now)
	service := quotation.NewService(partners, group, quotation.WithCache(parallelCacheWrap(t, store)), quotation.WithParallel())

	seed, err := service.Quote(context.Background(), "corretora-a", cacheTestRequest())
	if err != nil {
		t.Fatalf("seed Quote: %v", err)
	}

	client.err = &partner.Error{Partner: "partner-slow", Status: 503, Reason: "partner replied 503"}
	for i := 0; i < 3; i++ {
		if _, err := service.Quote(context.Background(), "corretora-b", cacheTestRequest()); err == nil {
			t.Fatal("expected partner failure while opening the breaker")
		}
	}
	if got := group.Breaker("partner-slow").State(); got != resilience.StateOpen {
		t.Fatalf("breaker state %s, want open", got)
	}
	callsAfterOpen := client.callCount()

	hit, err := service.Quote(context.Background(), "corretora-a", cacheTestRequest())
	if err != nil {
		t.Fatalf("cache hit while breaker open: %v", err)
	}
	if hit.Quotes[0].Source != "cache" || hit.Quotes[0].QuoteID != seed.Quotes[0].QuoteID {
		t.Fatalf("open breaker did not serve the valid cache entry: %+v", hit.Quotes[0])
	}
	if client.callCount() != callsAfterOpen {
		t.Fatalf("client calls %d, want %d after a cache hit", client.callCount(), callsAfterOpen)
	}

	_, err = service.Quote(context.Background(), "corretora-b", cacheTestRequest())
	if err == nil {
		t.Fatal("cache miss with an open breaker must fail")
	}
	if !errors.Is(err, resilience.ErrCircuitOpen) {
		t.Fatalf("error %v, want ErrCircuitOpen", err)
	}
	if client.callCount() != callsAfterOpen {
		t.Fatal("open breaker called the client on a cache miss")
	}
}

func TestParallelCacheKeyContainsTheBroker(t *testing.T) {
	clock := time.Unix(1_700_000_000, 0).UTC()
	store := newCountingStore(cache.NewMemory(func() time.Time { return clock }))
	inner := &countingServiceQuoter{premiums: map[string]int64{
		"partner-slow": 180000, "partner-flaky": 90000, "partner-degrading": 120000,
	}}
	service := quotation.NewService(cacheTestPartners, inner, quotation.WithCache(parallelCacheWrap(t, store)), quotation.WithParallel())

	if _, err := service.Quote(context.Background(), "corretora-a", cacheTestRequest()); err != nil {
		t.Fatalf("Quote: %v", err)
	}
	keys := store.uniqueWrittenKeys()
	if len(keys) != len(cacheTestPartners) {
		t.Fatalf("wrote %d keys, want %d: %v", len(keys), len(cacheTestPartners), keys)
	}
	for _, key := range keys {
		assertKeyContainsBroker(t, key, "corretora-a")
	}
}

func TestParallelConcurrentWritesForTwoBrokersDoNotMix(t *testing.T) {
	clock := newIsolationClock()
	store := newCountingStore(cache.NewMemory(func() time.Time { return clock }))
	quoter := newBrokerPremiumQuoter()
	service := quotation.NewService(isolationPartners, quoter, quotation.WithCache(parallelCacheWrap(t, store)), quotation.WithFallback(), quotation.WithParallel())
	risk := isolationRisk()

	var wg sync.WaitGroup
	errA := make(chan error, 1)
	errB := make(chan error, 1)
	respA := make(chan quotation.Response, 1)
	respB := make(chan quotation.Response, 1)
	start := make(chan struct{})

	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		response, err := service.Quote(context.Background(), isolationBrokerA, risk)
		respA <- response
		errA <- err
	}()
	go func() {
		defer wg.Done()
		<-start
		response, err := service.Quote(context.Background(), isolationBrokerB, risk)
		respB <- response
		errB <- err
	}()
	close(start)
	wg.Wait()

	if err := <-errA; err != nil {
		t.Fatalf("broker A Quote: %v", err)
	}
	if err := <-errB; err != nil {
		t.Fatalf("broker B Quote: %v", err)
	}
	firstA := <-respA
	firstB := <-respB
	assertLivePremiums(t, firstA.Quotes, quoter.premiums[isolationBrokerA], isolationBrokerA)
	assertLivePremiums(t, firstB.Quotes, quoter.premiums[isolationBrokerB], isolationBrokerB)

	gotA := premiumsByPartner(firstA.Quotes)
	gotB := premiumsByPartner(firstB.Quotes)
	for _, p := range isolationPartners {
		if gotA[p.Name] == gotB[p.Name] {
			t.Errorf("brokers shared premium %d for %s", gotA[p.Name], p.Name)
		}
	}

	keys := store.uniqueWrittenKeys()
	if len(keys) != 2*len(isolationPartners) {
		t.Fatalf("wrote %d keys, want %d: %v", len(keys), 2*len(isolationPartners), keys)
	}
	var keysA, keysB []string
	for _, key := range keys {
		tenant, _, _ := parseIsolationKey(t, key)
		switch tenant {
		case isolationBrokerA:
			keysA = append(keysA, key)
		case isolationBrokerB:
			keysB = append(keysB, key)
		default:
			t.Errorf("unexpected tenant in key %q", key)
		}
	}
	assertKeysMatchLiteralFormat(t, keysA, isolationBrokerA, risk)
	assertKeysMatchLiteralFormat(t, keysB, isolationBrokerB, risk)

	hitA, err := service.Quote(context.Background(), isolationBrokerA, risk)
	if err != nil {
		t.Fatalf("broker A cache hit: %v", err)
	}
	for _, quote := range hitA.Quotes {
		if quote.Source != "cache" {
			t.Fatalf("broker A repeat was not served from cache: %+v", quote)
		}
		if quote.PremiumCents != quoter.premiums[isolationBrokerA][quote.Partner] {
			t.Fatalf("broker A cached premium %d, want %d", quote.PremiumCents, quoter.premiums[isolationBrokerA][quote.Partner])
		}
	}
}

func TestParallelFallbackUsesValidCacheHitForAFailingPartner(t *testing.T) {
	clock := &fallbackClock{now: time.Unix(1_700_000_000, 0).UTC()}
	client := &fallbackClient{}
	store := cache.NewMemory(clock.Now)
	group := resilience.NewGroup(isolationPartners, client, resilience.Config{
		FailureThreshold:         3,
		OpenTimeout:              10 * time.Second,
		HalfOpenMaxProbes:        3,
		HalfOpenSuccessThreshold: 1,
		Now:                      clock.Now,
	})
	service := quotation.NewService(isolationPartners, group,
		quotation.WithCache(parallelCacheWrap(t, store)),
		quotation.WithFallback(),
		quotation.WithParallel(),
	)

	if _, err := service.Quote(context.Background(), isolationBrokerA, isolationRisk()); err != nil {
		t.Fatalf("seed Quote: %v", err)
	}

	client.mu.Lock()
	client.failOn = map[string]bool{"partner-flaky": true}
	client.mu.Unlock()

	response, err := service.Quote(context.Background(), isolationBrokerA, isolationRisk())
	if err != nil {
		t.Fatalf("Quote with one failing partner: %v", err)
	}
	if response.Degraded != nil {
		t.Fatalf("valid cache hit should complete the quote, got degraded %+v", response.Degraded)
	}
	var flaky partner.Quote
	for _, quote := range response.Quotes {
		if quote.Partner == "partner-flaky" {
			flaky = quote
		}
	}
	if flaky.Source != "cache" {
		t.Fatalf("failing partner was not served from cache: %+v", flaky)
	}
}

func installParallelSpanRecorder(t *testing.T) *tracetest.SpanRecorder {
	t.Helper()
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	prev := otel.GetTracerProvider()
	otel.SetTracerProvider(provider)
	t.Cleanup(func() {
		otel.SetTracerProvider(prev)
		_ = provider.Shutdown(context.Background())
	})
	return recorder
}

type decoratorBarrierClient struct {
	entered chan struct{}
	release chan struct{}
}

func (c *decoratorBarrierClient) Quote(ctx context.Context, p platform.Partner, _ any) (partner.Quote, error) {
	select {
	case c.entered <- struct{}{}:
	case <-ctx.Done():
		return partner.Quote{}, ctx.Err()
	}
	select {
	case <-c.release:
	case <-ctx.Done():
		return partner.Quote{}, ctx.Err()
	}
	premium := map[string]int64{"partner-slow": 180000, "partner-flaky": 90000, "partner-degrading": 120000}
	return partner.Quote{
		Partner:         p.Name,
		QuoteID:         p.Name + "-quote",
		PremiumCents:    premium[p.Name],
		Currency:        "BRL",
		ValidForSeconds: 300,
	}, nil
}

func TestParallelPartnerSpansOverlapUnderTheRootSpan(t *testing.T) {
	recorder := installParallelSpanRecorder(t)
	client := &decoratorBarrierClient{
		entered: make(chan struct{}, 3),
		release: make(chan struct{}),
	}
	group := resilience.NewGroup(cacheTestPartners, client, resilience.Config{
		FailureThreshold:         3,
		OpenTimeout:              10 * time.Second,
		HalfOpenMaxProbes:        3,
		HalfOpenSuccessThreshold: 1,
	})
	store := cache.NewMemory(time.Now)
	service := quotation.NewService(cacheTestPartners, group,
		quotation.WithCache(parallelCacheWrap(t, store)),
		quotation.WithFallback(),
		quotation.WithParallel(),
	)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ctx, root := otel.Tracer("test").Start(ctx, "POST /quotes")

	done := make(chan error, 1)
	go func() {
		_, err := service.Quote(ctx, "corretora-a", cacheTestRequest())
		done <- err
	}()

	for i := 0; i < 3; i++ {
		select {
		case <-client.entered:
		case <-ctx.Done():
			t.Fatal("deadline hit before all three partner calls entered the decorator chain")
		}
	}
	close(client.release)

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Quote: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("deadline hit waiting for the parallel quote to finish")
	}
	root.End()
	if ctx.Err() != nil {
		t.Fatal("the safety-net deadline fired")
	}

	var partnerSpans []sdktrace.ReadOnlySpan
	var rootSpan sdktrace.ReadOnlySpan
	for _, span := range recorder.Ended() {
		switch span.Name() {
		case "POST /quotes":
			rootSpan = span
		case "resilience.quote":
			partnerSpans = append(partnerSpans, span)
		}
	}
	if rootSpan == nil {
		t.Fatal("root span missing")
	}
	if len(partnerSpans) != 3 {
		t.Fatalf("%d resilience.quote spans, want 3", len(partnerSpans))
	}
	for _, span := range partnerSpans {
		if span.Parent().SpanID() != rootSpan.SpanContext().SpanID() {
			t.Fatalf("partner span parent %s, want root %s", span.Parent().SpanID(), rootSpan.SpanContext().SpanID())
		}
	}
	if !parallelSpansOverlap(partnerSpans[0], partnerSpans[1]) || !parallelSpansOverlap(partnerSpans[0], partnerSpans[2]) || !parallelSpansOverlap(partnerSpans[1], partnerSpans[2]) {
		t.Fatal("partner spans did not overlap in the trace")
	}
}

func parallelSpansOverlap(a, b sdktrace.ReadOnlySpan) bool {
	return a.StartTime().Before(b.EndTime()) && b.StartTime().Before(a.EndTime())
}

type hitAndShortCircuitClient struct {
	mu     sync.Mutex
	failOn map[string]bool
}

func (c *hitAndShortCircuitClient) Quote(_ context.Context, p platform.Partner, _ any) (partner.Quote, error) {
	c.mu.Lock()
	fail := c.failOn[p.Name]
	c.mu.Unlock()
	if fail {
		return partner.Quote{}, &partner.Error{Partner: p.Name, Status: 503, Reason: "partner replied 503"}
	}
	premium := map[string]int64{"partner-slow": 180000, "partner-flaky": 90000, "partner-degrading": 120000}
	return partner.Quote{
		Partner:         p.Name,
		QuoteID:         p.Name + "-quote",
		PremiumCents:    premium[p.Name],
		Currency:        "BRL",
		ValidForSeconds: 300,
	}, nil
}

func TestParallelRootSpanAttributesMatchTheSerialRun(t *testing.T) {
	serial := rootAttrsForHitAndShortCircuit(t, false)
	parallel := rootAttrsForHitAndShortCircuit(t, true)

	for _, key := range []string{
		"cache.result",
		"cache.hits",
		"cache.skipped",
		"circuit_breaker.short_circuited_count",
		"quotation.outcome",
		"tenant_id",
	} {
		gotSerial, okSerial := serial[key]
		gotParallel, okParallel := parallel[key]
		if !okSerial || !okParallel {
			t.Fatalf("attribute %s missing: serial=%v parallel=%v", key, okSerial, okParallel)
		}
		if gotSerial.Emit() != gotParallel.Emit() {
			t.Fatalf("attribute %s serial %s parallel %s", key, gotSerial.Emit(), gotParallel.Emit())
		}
	}
	if serial["cache.result"].AsString() != "partial" {
		t.Fatalf("cache.result %q, want partial", serial["cache.result"].AsString())
	}
	if serial["cache.hits"].AsInt64() != 1 {
		t.Fatalf("cache.hits %d, want 1", serial["cache.hits"].AsInt64())
	}
	if serial["cache.skipped"].AsBool() {
		t.Fatal("cache.skipped=true, want false")
	}
	if serial["circuit_breaker.short_circuited_count"].AsInt64() != 1 {
		t.Fatalf("short_circuited_count %d, want 1", serial["circuit_breaker.short_circuited_count"].AsInt64())
	}
	if serial["quotation.outcome"].AsString() != "partial" {
		t.Fatalf("quotation.outcome %q, want partial", serial["quotation.outcome"].AsString())
	}
	if serial["tenant_id"].AsString() != "corretora-a" {
		t.Fatalf("tenant_id %q, want corretora-a", serial["tenant_id"].AsString())
	}
}

func rootAttrsForHitAndShortCircuit(t *testing.T, parallel bool) map[string]attribute.Value {
	t.Helper()
	recorder := installParallelSpanRecorder(t)
	clock := time.Unix(1_700_000_000, 0).UTC()
	client := &hitAndShortCircuitClient{}
	group := resilience.NewGroup(cacheTestPartners, client, resilience.Config{
		FailureThreshold:         3,
		OpenTimeout:              10 * time.Second,
		HalfOpenMaxProbes:        3,
		HalfOpenSuccessThreshold: 1,
		Now:                      func() time.Time { return clock },
	})
	store := cache.NewMemory(func() time.Time { return clock })
	opts := []quotation.Option{quotation.WithCache(parallelCacheWrap(t, store)), quotation.WithFallback()}
	if parallel {
		opts = append(opts, quotation.WithParallel())
	}

	seed := quotation.NewService(cacheTestPartners[:1], group, opts...)
	if _, err := seed.Quote(context.Background(), "corretora-a", cacheTestRequest()); err != nil {
		t.Fatalf("seed slow cache: %v", err)
	}

	client.mu.Lock()
	client.failOn = map[string]bool{"partner-flaky": true}
	client.mu.Unlock()
	opener := quotation.NewService(cacheTestPartners, group, opts...)
	for i := 0; i < 3; i++ {
		if _, err := opener.Quote(context.Background(), "corretora-b", cacheTestRequest()); err != nil {
			t.Fatalf("open flaky breaker: %v", err)
		}
	}
	if got := group.Breaker("partner-flaky").State(); got != resilience.StateOpen {
		t.Fatalf("flaky breaker %s, want open", got)
	}

	service := quotation.NewService(cacheTestPartners, group, opts...)
	ctx, root := otel.Tracer("test").Start(context.Background(), "POST /quotes")
	response, err := service.Quote(ctx, "corretora-a", cacheTestRequest())
	root.End()
	if err != nil {
		t.Fatalf("scenario Quote: %v", err)
	}
	if response.Degraded == nil {
		t.Fatal("scenario response was not degraded")
	}

	var rootSpan sdktrace.ReadOnlySpan
	for _, span := range recorder.Ended() {
		if span.Name() == "POST /quotes" {
			rootSpan = span
		}
	}
	if rootSpan == nil {
		t.Fatal("root span missing")
	}
	attrs := make(map[string]attribute.Value, len(rootSpan.Attributes()))
	for _, attr := range rootSpan.Attributes() {
		attrs[string(attr.Key)] = attr.Value
	}
	return attrs
}
