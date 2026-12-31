package quotation_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/cache"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/partner"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/platform"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/quotation"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/resilience"
)

var cacheTestPartners = []platform.Partner{
	{Name: "partner-slow", BaseURL: "http://slow"},
	{Name: "partner-flaky", BaseURL: "http://flaky"},
	{Name: "partner-degrading", BaseURL: "http://degrading"},
}

func cacheTestRequest() quotation.Request {
	r := quotation.Request{
		Driver:  quotation.Driver{Document: "12345678901", BirthYear: 1988},
		Vehicle: quotation.Vehicle{Plate: "ABC1D23", Model: "Gol 1.0", Year: 2020, ValueCents: 8500000},
	}
	if err := r.Normalize(); err != nil {
		panic(err)
	}
	return r
}

type countingServiceQuoter struct {
	mu       sync.Mutex
	calls    []string
	premiums map[string]int64
}

func (c *countingServiceQuoter) Quote(_ context.Context, p platform.Partner, _ any) (partner.Quote, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, p.Name)
	return partner.Quote{
		Partner:         p.Name,
		QuoteID:         p.Name + "-quote",
		PremiumCents:    c.premiums[p.Name],
		Currency:        "BRL",
		ValidForSeconds: 300,
	}, nil
}

func (c *countingServiceQuoter) callCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.calls)
}

func TestServiceWithoutWithCacheCallsTheQuoterAsBefore(t *testing.T) {
	quoter := &countingServiceQuoter{premiums: map[string]int64{
		"partner-slow": 180000, "partner-flaky": 90000, "partner-degrading": 120000,
	}}
	service := quotation.NewService(cacheTestPartners, quoter)

	if _, err := service.Quote(context.Background(), "corretora-a", cacheTestRequest()); err != nil {
		t.Fatalf("first Quote: %v", err)
	}
	if _, err := service.Quote(context.Background(), "corretora-a", cacheTestRequest()); err != nil {
		t.Fatalf("second Quote: %v", err)
	}
	if quoter.callCount() != 6 {
		t.Fatalf("quoter calls %d, want 6 without WithCache", quoter.callCount())
	}
}

func TestServiceWithCacheAppliesTheWrapOnceAndHitsSkipTheInnerQuoter(t *testing.T) {
	inner := &countingServiceQuoter{premiums: map[string]int64{"partner-slow": 180000}}
	var wraps int
	clock := time.Unix(1_700_000_000, 0).UTC()
	store := cache.NewMemory(func() time.Time { return clock })

	service := quotation.NewService(cacheTestPartners[:1], inner, quotation.WithCache(func(q quotation.Quoter) quotation.Quoter {
		wraps++
		cached, err := resilience.NewCachedQuoter(q, store, 300*time.Second, 50*time.Millisecond)
		if err != nil {
			t.Fatalf("NewCachedQuoter: %v", err)
		}
		return cached
	}))
	if wraps != 1 {
		t.Fatalf("wrap applied %d times, want 1", wraps)
	}

	first, err := service.Quote(context.Background(), "corretora-a", cacheTestRequest())
	if err != nil {
		t.Fatalf("first Quote: %v", err)
	}
	second, err := service.Quote(context.Background(), "corretora-a", cacheTestRequest())
	if err != nil {
		t.Fatalf("second Quote: %v", err)
	}
	if inner.callCount() != 1 {
		t.Fatalf("inner quoter calls %d, want 1 after a cache hit", inner.callCount())
	}
	if second.Quotes[0].PremiumCents != first.Quotes[0].PremiumCents {
		t.Fatalf("cached premium %d, want %d", second.Quotes[0].PremiumCents, first.Quotes[0].PremiumCents)
	}
	if second.Quotes[0].Source != "cache" {
		t.Errorf("source %q, want cache", second.Quotes[0].Source)
	}
}

type stubClient struct {
	mu    sync.Mutex
	calls int
	quote partner.Quote
	err   error
}

func (s *stubClient) Quote(_ context.Context, p platform.Partner, _ any) (partner.Quote, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if s.err != nil {
		return partner.Quote{}, s.err
	}
	quote := s.quote
	if quote.Partner == "" {
		quote.Partner = p.Name
	}
	return quote, nil
}

func (s *stubClient) callCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

type serviceClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *serviceClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func TestServiceCacheHitIsServedWhenTheBreakerIsOpen(t *testing.T) {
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
	service := quotation.NewService(partners, group, quotation.WithCache(func(q quotation.Quoter) quotation.Quoter {
		cached, err := resilience.NewCachedQuoter(q, store, 300*time.Second, 50*time.Millisecond)
		if err != nil {
			t.Fatalf("NewCachedQuoter: %v", err)
		}
		return cached
	}))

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
		t.Fatalf("open breaker called the client on a cache miss")
	}
}

type selectiveQuoter struct {
	mu     sync.Mutex
	calls  []string
	failOn string
}

func (s *selectiveQuoter) Quote(_ context.Context, p platform.Partner, _ any) (partner.Quote, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, p.Name)
	if p.Name == s.failOn {
		return partner.Quote{}, &partner.Error{Partner: p.Name, Status: 503, Reason: "partner replied 503"}
	}
	return partner.Quote{
		Partner:         p.Name,
		QuoteID:         p.Name + "-quote",
		PremiumCents:    100,
		Currency:        "BRL",
		ValidForSeconds: 300,
	}, nil
}

func (s *selectiveQuoter) callsFor(name string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, call := range s.calls {
		if call == name {
			n++
		}
	}
	return n
}

func TestServiceCachesSuccessfulPartnerWhenAnotherFailsWithoutFallback(t *testing.T) {
	partners := cacheTestPartners[:2]
	clock := time.Unix(1_700_000_000, 0).UTC()
	store := cache.NewMemory(func() time.Time { return clock })
	inner := &selectiveQuoter{failOn: "partner-flaky"}

	cachedService := quotation.NewService(partners, inner, quotation.WithCache(func(q quotation.Quoter) quotation.Quoter {
		cached, err := resilience.NewCachedQuoter(q, store, 300*time.Second, 50*time.Millisecond)
		if err != nil {
			t.Fatalf("NewCachedQuoter: %v", err)
		}
		return cached
	}))

	_, cachedErr := cachedService.Quote(context.Background(), "corretora-a", cacheTestRequest())
	if cachedErr == nil {
		t.Fatal("one partner down must keep the base all-or-nothing error")
	}

	plain := &selectiveQuoter{failOn: "partner-flaky"}
	_, plainErr := quotation.NewService(partners, plain).Quote(context.Background(), "corretora-a", cacheTestRequest())
	if plainErr == nil {
		t.Fatal("uncached service must also fail")
	}
	if cachedErr.Error() != plainErr.Error() {
		t.Fatalf("cached error %q, want the same base error %q", cachedErr, plainErr)
	}

	risk := cacheTestRequest()
	keyA := quotation.QuoteCacheKey("corretora-a", "partner-slow", risk)
	keyB := quotation.QuoteCacheKey("corretora-a", "partner-flaky", risk)
	if _, err := store.Get(context.Background(), keyA); err != nil {
		t.Fatalf("partner A quote was not cached: %v", err)
	}
	if _, err := store.Get(context.Background(), keyB); !errors.Is(err, cache.ErrMiss) {
		t.Fatalf("partner B failure was cached: %v", err)
	}

	_, againErr := cachedService.Quote(context.Background(), "corretora-a", cacheTestRequest())
	if againErr == nil {
		t.Fatal("repeated request must still fail while partner B is down")
	}
	if inner.callsFor("partner-slow") != 1 {
		t.Fatalf("partner A calls %d, want 1 after a cache hit", inner.callsFor("partner-slow"))
	}
	if inner.callsFor("partner-flaky") != 2 {
		t.Fatalf("partner B calls %d, want 2", inner.callsFor("partner-flaky"))
	}
}
