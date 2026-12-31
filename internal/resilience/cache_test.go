package resilience

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/cache"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/partner"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/platform"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/quotation"
)

type countingQuoter struct {
	mu       sync.Mutex
	calls    int
	quote    partner.Quote
	err      error
	byBroker map[string]partner.Quote
}

func (c *countingQuoter) Quote(_ context.Context, p platform.Partner, request any) (partner.Quote, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls++
	if c.err != nil {
		return partner.Quote{}, c.err
	}
	quote := c.quote
	if tenant, _, ok := quotation.CacheIdentity(request); ok && c.byBroker != nil {
		if specific, found := c.byBroker[tenant]; found {
			quote = specific
		}
	}
	if quote.Partner == "" {
		quote.Partner = p.Name
	}
	return quote, nil
}

func (c *countingQuoter) callCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

type errorStore struct {
	getErr error
	setErr error
	gets   atomic.Int32
	sets   atomic.Int32
}

func (s *errorStore) Get(context.Context, string) ([]byte, error) {
	s.gets.Add(1)
	if s.getErr != nil {
		return nil, s.getErr
	}
	return nil, cache.ErrMiss
}

func (s *errorStore) Set(context.Context, string, []byte, time.Duration) error {
	s.sets.Add(1)
	return s.setErr
}

type blockingStore struct {
	started chan struct{}
}

func (s *blockingStore) Get(ctx context.Context, _ string) ([]byte, error) {
	select {
	case <-s.started:
	default:
		close(s.started)
	}
	<-ctx.Done()
	return nil, ctx.Err()
}

func (s *blockingStore) Set(ctx context.Context, _ string, _ []byte, _ time.Duration) error {
	<-ctx.Done()
	return ctx.Err()
}

func sampleRisk() quotation.Request {
	r := quotation.Request{
		Driver:   quotation.Driver{Document: "12345678901", BirthYear: 1988},
		Vehicle:  quotation.Vehicle{Plate: "ABC1D23", Model: "Gol 1.0", Year: 2020, ValueCents: 8500000},
		Coverage: "comprehensive",
	}
	if err := r.Normalize(); err != nil {
		panic(err)
	}
	return r
}

func partnerReq(tenant string) quotation.PartnerRequest {
	return quotation.PartnerRequest{Broker: tenant, Request: sampleRisk()}
}

func liveQuote() partner.Quote {
	return partner.Quote{
		Partner:         "partner-slow",
		QuoteID:         "partner-slow-abc",
		PremiumCents:    84210,
		Currency:        "BRL",
		CoverageCents:   5000000,
		ValidForSeconds: 300,
	}
}

func cachedGroup(t *testing.T, store cache.Store, next quotation.Quoter, clock *fakeClock, ceiling time.Duration) *Group {
	t.Helper()
	group := NewGroup([]platform.Partner{{Name: "partner-slow"}}, next, testConfig(clock))
	if err := group.WithCache(store, ceiling, 50*time.Millisecond); err != nil {
		t.Fatalf("WithCache: %v", err)
	}
	return group
}

func TestCacheHitDoesNotCallTheQuoterAndMarksTheSource(t *testing.T) {
	clock := &fakeClock{now: time.Unix(1_700_000_000, 0).UTC()}
	store := cache.NewMemory(clock.Now)
	next := &countingQuoter{quote: liveQuote()}
	group := cachedGroup(t, store, next, clock, 300*time.Second)
	p := platform.Partner{Name: "partner-slow"}
	req := partnerReq("corretora-a")

	first, err := group.Quote(context.Background(), p, req)
	if err != nil {
		t.Fatalf("first Quote: %v", err)
	}
	if first.Source != "" || first.OriginalQuoteID != "" || first.QueriedAt != "" {
		t.Fatalf("live quote carried cache fields: %+v", first)
	}

	second, err := group.Quote(context.Background(), p, req)
	if err != nil {
		t.Fatalf("second Quote: %v", err)
	}
	if next.callCount() != 1 {
		t.Fatalf("quoter calls %d, want 1 after a cache hit", next.callCount())
	}
	if second.PremiumCents != first.PremiumCents || second.QuoteID != first.QuoteID {
		t.Fatalf("cached quote %+v differs from live %+v", second, first)
	}
	if second.Source != "cache" {
		t.Errorf("source %q, want cache", second.Source)
	}
	if second.OriginalQuoteID != first.QuoteID {
		t.Errorf("original_quote_id %q, want %q", second.OriginalQuoteID, first.QuoteID)
	}
	if second.QueriedAt != clock.Now().UTC().Format(time.RFC3339) {
		t.Errorf("queried_at %q, want original query timestamp", second.QueriedAt)
	}
}

func TestCacheHitDoesNotRenewTTL(t *testing.T) {
	clock := &fakeClock{now: time.Unix(1_700_000_000, 0).UTC()}
	store := cache.NewMemory(clock.Now)
	next := &countingQuoter{quote: liveQuote()}
	group := cachedGroup(t, store, next, clock, 300*time.Second)
	p := platform.Partner{Name: "partner-slow"}
	req := partnerReq("corretora-a")

	if _, err := group.Quote(context.Background(), p, req); err != nil {
		t.Fatalf("Quote: %v", err)
	}
	key := quotation.QuoteCacheKey("corretora-a", "partner-slow", sampleRisk())
	clock.Advance(10 * time.Second)
	if _, err := group.Quote(context.Background(), p, req); err != nil {
		t.Fatalf("hit Quote: %v", err)
	}
	if got := store.TTL(key); got != 290*time.Second {
		t.Fatalf("TTL after hit %s, want 290s", got)
	}
}

func TestDifferentBrokersNeverShareACacheEntry(t *testing.T) {
	clock := &fakeClock{now: time.Unix(1_700_000_000, 0).UTC()}
	store := cache.NewMemory(clock.Now)
	next := &countingQuoter{byBroker: map[string]partner.Quote{
		"corretora-a": {QuoteID: "qa", PremiumCents: 100, Currency: "BRL", ValidForSeconds: 300},
		"corretora-b": {QuoteID: "qb", PremiumCents: 200, Currency: "BRL", ValidForSeconds: 300},
	}}
	group := cachedGroup(t, store, next, clock, 300*time.Second)
	p := platform.Partner{Name: "partner-slow"}

	a, err := group.Quote(context.Background(), p, partnerReq("corretora-a"))
	if err != nil {
		t.Fatalf("broker A: %v", err)
	}
	b, err := group.Quote(context.Background(), p, partnerReq("corretora-b"))
	if err != nil {
		t.Fatalf("broker B: %v", err)
	}
	if a.QuoteID == b.QuoteID || a.PremiumCents == b.PremiumCents {
		t.Fatalf("brokers shared a quote: A=%+v B=%+v", a, b)
	}

	aHit, err := group.Quote(context.Background(), p, partnerReq("corretora-a"))
	if err != nil {
		t.Fatalf("broker A hit: %v", err)
	}
	if aHit.QuoteID != "qa" || aHit.PremiumCents != 100 {
		t.Fatalf("broker A received %+v", aHit)
	}
	if next.callCount() != 2 {
		t.Fatalf("quoter calls %d, want 2", next.callCount())
	}
}

func TestNormalizedPlateHitsTheSameEntry(t *testing.T) {
	clock := &fakeClock{now: time.Unix(1_700_000_000, 0).UTC()}
	store := cache.NewMemory(clock.Now)
	next := &countingQuoter{quote: liveQuote()}
	group := cachedGroup(t, store, next, clock, 300*time.Second)
	p := platform.Partner{Name: "partner-slow"}

	messy := sampleRisk()
	messy.Vehicle.Plate = "abc1d23"
	if _, err := group.Quote(context.Background(), p, quotation.PartnerRequest{Broker: "corretora-a", Request: messy}); err != nil {
		t.Fatalf("first Quote: %v", err)
	}
	spaced := sampleRisk()
	spaced.Vehicle.Plate = "ABC1D23 "
	hit, err := group.Quote(context.Background(), p, quotation.PartnerRequest{Broker: "corretora-a", Request: spaced})
	if err != nil {
		t.Fatalf("second Quote: %v", err)
	}
	if next.callCount() != 1 {
		t.Fatalf("quoter calls %d, want 1", next.callCount())
	}
	if hit.Source != "cache" {
		t.Errorf("source %q, want cache", hit.Source)
	}
}

func TestExpiredEntryRequeriesAndRewrites(t *testing.T) {
	clock := &fakeClock{now: time.Unix(1_700_000_000, 0).UTC()}
	store := cache.NewMemory(clock.Now)
	next := &countingQuoter{quote: liveQuote()}
	group := cachedGroup(t, store, next, clock, 300*time.Second)
	p := platform.Partner{Name: "partner-slow"}
	req := partnerReq("corretora-a")

	if _, err := group.Quote(context.Background(), p, req); err != nil {
		t.Fatalf("first Quote: %v", err)
	}
	clock.Advance(300 * time.Second)
	next.quote.QuoteID = "partner-slow-new"
	next.quote.PremiumCents = 90000

	fresh, err := group.Quote(context.Background(), p, req)
	if err != nil {
		t.Fatalf("after expiry: %v", err)
	}
	if next.callCount() != 2 {
		t.Fatalf("quoter calls %d, want 2 after expiry", next.callCount())
	}
	if fresh.QuoteID != "partner-slow-new" || fresh.Source != "" {
		t.Fatalf("expired entry was served: %+v", fresh)
	}

	hit, err := group.Quote(context.Background(), p, req)
	if err != nil {
		t.Fatalf("rewritten hit: %v", err)
	}
	if hit.QuoteID != "partner-slow-new" || hit.Source != "cache" {
		t.Fatalf("rewrite missing: %+v", hit)
	}
}

func TestCacheTTLIsMinOfCeilingAndValidForSeconds(t *testing.T) {
	clock := &fakeClock{now: time.Unix(1_700_000_000, 0).UTC()}
	store := cache.NewMemory(clock.Now)
	quote := liveQuote()
	quote.ValidForSeconds = 120
	next := &countingQuoter{quote: quote}
	group := cachedGroup(t, store, next, clock, 300*time.Second)
	p := platform.Partner{Name: "partner-slow"}

	if _, err := group.Quote(context.Background(), p, partnerReq("corretora-a")); err != nil {
		t.Fatalf("Quote: %v", err)
	}
	key := quotation.QuoteCacheKey("corretora-a", "partner-slow", sampleRisk())
	if got := store.TTL(key); got != 120*time.Second {
		t.Fatalf("TTL %s, want 120s", got)
	}

	quote.ValidForSeconds = 400
	next.quote = quote
	store2 := cache.NewMemory(clock.Now)
	group2 := cachedGroup(t, store2, next, clock, 300*time.Second)
	if _, err := group2.Quote(context.Background(), p, partnerReq("corretora-a")); err != nil {
		t.Fatalf("Quote: %v", err)
	}
	if got := store2.TTL(key); got != 300*time.Second {
		t.Fatalf("TTL %s, want ceiling 300s", got)
	}
}

func TestCacheTTLCeilingRules(t *testing.T) {
	store := cache.NewMemory(time.Now)
	group := NewGroup([]platform.Partner{{Name: "partner-slow"}}, &countingQuoter{quote: liveQuote()}, testConfig(&fakeClock{now: time.Unix(0, 0)}))

	if err := group.WithCache(store, 0, 50*time.Millisecond); err == nil {
		t.Fatal("ceiling 0 was accepted")
	}
	if err := group.WithCache(store, 301*time.Second, 50*time.Millisecond); err == nil {
		t.Fatal("ceiling 301s was accepted")
	}
	if err := group.WithCache(store, 300*time.Second, 50*time.Millisecond); err != nil {
		t.Fatalf("ceiling 300s: %v", err)
	}
}

func TestNonPositiveValidForSecondsIsNotCached(t *testing.T) {
	clock := &fakeClock{now: time.Unix(1_700_000_000, 0).UTC()}
	store := cache.NewMemory(clock.Now)
	quote := liveQuote()
	quote.ValidForSeconds = 0
	next := &countingQuoter{quote: quote}
	group := cachedGroup(t, store, next, clock, 300*time.Second)
	p := platform.Partner{Name: "partner-slow"}

	if _, err := group.Quote(context.Background(), p, partnerReq("corretora-a")); err != nil {
		t.Fatalf("Quote: %v", err)
	}
	if store.Len() != 0 {
		t.Fatalf("stored %d entries for valid_for_seconds=0", store.Len())
	}

	quote.ValidForSeconds = -5
	next.quote = quote
	if _, err := group.Quote(context.Background(), p, partnerReq("corretora-a")); err != nil {
		t.Fatalf("Quote: %v", err)
	}
	if store.Len() != 0 {
		t.Fatalf("stored %d entries for valid_for_seconds<0", store.Len())
	}
	if next.callCount() != 2 {
		t.Fatalf("quoter calls %d, want 2", next.callCount())
	}
}

func TestFailedPartnerResponseIsNotWritten(t *testing.T) {
	clock := &fakeClock{now: time.Unix(1_700_000_000, 0).UTC()}
	store := cache.NewMemory(clock.Now)
	next := &countingQuoter{err: failErr("partner-slow")}
	group := cachedGroup(t, store, next, clock, 300*time.Second)
	p := platform.Partner{Name: "partner-slow"}

	if _, err := group.Quote(context.Background(), p, partnerReq("corretora-a")); err == nil {
		t.Fatal("expected partner failure")
	}
	if store.Len() != 0 {
		t.Fatalf("failure was cached (%d entries)", store.Len())
	}
}

func TestEmptyBrokerSkipsTheCache(t *testing.T) {
	clock := &fakeClock{now: time.Unix(1_700_000_000, 0).UTC()}
	store := cache.NewMemory(clock.Now)
	next := &countingQuoter{quote: liveQuote()}
	group := cachedGroup(t, store, next, clock, 300*time.Second)
	p := platform.Partner{Name: "partner-slow"}
	req := partnerReq("")

	if _, err := group.Quote(context.Background(), p, req); err != nil {
		t.Fatalf("first Quote: %v", err)
	}
	if _, err := group.Quote(context.Background(), p, req); err != nil {
		t.Fatalf("second Quote: %v", err)
	}
	if store.Len() != 0 {
		t.Fatalf("empty broker wrote %d cache entries", store.Len())
	}
	if next.callCount() != 2 {
		t.Fatalf("quoter calls %d, want 2 (cache skipped)", next.callCount())
	}
}

func TestStoreErrorFallsThroughToTheQuoter(t *testing.T) {
	clock := &fakeClock{now: time.Unix(1_700_000_000, 0).UTC()}
	store := &errorStore{getErr: errors.New("redis down"), setErr: errors.New("redis down")}
	next := &countingQuoter{quote: liveQuote()}
	group := cachedGroup(t, store, next, clock, 300*time.Second)
	p := platform.Partner{Name: "partner-slow"}

	got, err := group.Quote(context.Background(), p, partnerReq("corretora-a"))
	if err != nil {
		t.Fatalf("store error became a broker error: %v", err)
	}
	if got.PremiumCents != liveQuote().PremiumCents {
		t.Fatalf("quote %+v", got)
	}
	if next.callCount() != 1 {
		t.Fatalf("quoter calls %d, want 1", next.callCount())
	}
}

func TestStoreTimeoutFallsThroughToTheQuoter(t *testing.T) {
	clock := &fakeClock{now: time.Unix(1_700_000_000, 0).UTC()}
	store := &blockingStore{started: make(chan struct{})}
	next := &countingQuoter{quote: liveQuote()}
	group := NewGroup([]platform.Partner{{Name: "partner-slow"}}, next, testConfig(clock))
	if err := group.WithCache(store, 300*time.Second, 20*time.Millisecond); err != nil {
		t.Fatalf("WithCache: %v", err)
	}

	got, err := group.Quote(context.Background(), platform.Partner{Name: "partner-slow"}, partnerReq("corretora-a"))
	if err != nil {
		t.Fatalf("store timeout became a broker error: %v", err)
	}
	if got.QuoteID != liveQuote().QuoteID {
		t.Fatalf("quote %+v", got)
	}
	if next.callCount() != 1 {
		t.Fatalf("quoter calls %d, want 1", next.callCount())
	}
}

func TestCacheHitServesWhileTheBreakerIsOpen(t *testing.T) {
	clock := &fakeClock{now: time.Unix(1_700_000_000, 0).UTC()}
	store := cache.NewMemory(clock.Now)
	next := &countingQuoter{quote: liveQuote()}
	group := cachedGroup(t, store, next, clock, 300*time.Second)
	p := platform.Partner{Name: "partner-slow"}
	req := partnerReq("corretora-a")

	if _, err := group.Quote(context.Background(), p, req); err != nil {
		t.Fatalf("seed cache: %v", err)
	}

	next.err = failErr("partner-slow")
	for i := 0; i < 3; i++ {
		if _, err := group.Quote(context.Background(), p, partnerReq("corretora-b")); err == nil {
			t.Fatal("expected partner failure while opening the breaker")
		}
	}
	if got := group.Breaker("partner-slow").State(); got != StateOpen {
		t.Fatalf("breaker state %s, want open", got)
	}

	hit, err := group.Quote(context.Background(), p, req)
	if err != nil {
		t.Fatalf("cache hit while breaker open: %v", err)
	}
	if hit.Source != "cache" || hit.QuoteID != liveQuote().QuoteID {
		t.Fatalf("open breaker did not serve the valid cache entry: %+v", hit)
	}
}

func TestWithoutCacheTheQuoterIsAlwaysCalled(t *testing.T) {
	clock := &fakeClock{now: time.Unix(1_700_000_000, 0).UTC()}
	next := &countingQuoter{quote: liveQuote()}
	group := NewGroup([]platform.Partner{{Name: "partner-slow"}}, next, testConfig(clock))
	p := platform.Partner{Name: "partner-slow"}
	req := partnerReq("corretora-a")

	if _, err := group.Quote(context.Background(), p, req); err != nil {
		t.Fatalf("first Quote: %v", err)
	}
	if _, err := group.Quote(context.Background(), p, req); err != nil {
		t.Fatalf("second Quote: %v", err)
	}
	if next.callCount() != 2 {
		t.Fatalf("quoter calls %d, want 2 without WithCache", next.callCount())
	}
}

func TestParallelRequestsForDifferentBrokersDoNotMixEntries(t *testing.T) {
	clock := &fakeClock{now: time.Unix(1_700_000_000, 0).UTC()}
	store := cache.NewMemory(clock.Now)
	next := &countingQuoter{byBroker: map[string]partner.Quote{
		"corretora-a": {QuoteID: "qa", PremiumCents: 111, Currency: "BRL", ValidForSeconds: 300},
		"corretora-b": {QuoteID: "qb", PremiumCents: 222, Currency: "BRL", ValidForSeconds: 300},
	}}
	group := cachedGroup(t, store, next, clock, 300*time.Second)
	p := platform.Partner{Name: "partner-slow"}

	var wg sync.WaitGroup
	errCh := make(chan error, 40)
	for i := 0; i < 20; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			got, err := group.Quote(context.Background(), p, partnerReq("corretora-a"))
			if err != nil {
				errCh <- err
				return
			}
			if got.QuoteID != "qa" || got.PremiumCents != 111 {
				errCh <- errors.New("broker A received another broker's quote")
			}
		}()
		go func() {
			defer wg.Done()
			got, err := group.Quote(context.Background(), p, partnerReq("corretora-b"))
			if err != nil {
				errCh <- err
				return
			}
			if got.QuoteID != "qb" || got.PremiumCents != 222 {
				errCh <- errors.New("broker B received another broker's quote")
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}
}

func TestCachedPayloadKeepsOriginalQuoteFields(t *testing.T) {
	clock := &fakeClock{now: time.Unix(1_700_000_000, 0).UTC()}
	store := cache.NewMemory(clock.Now)
	next := &countingQuoter{quote: liveQuote()}
	group := cachedGroup(t, store, next, clock, 300*time.Second)

	if _, err := group.Quote(context.Background(), platform.Partner{Name: "partner-slow"}, partnerReq("corretora-a")); err != nil {
		t.Fatalf("Quote: %v", err)
	}
	key := quotation.QuoteCacheKey("corretora-a", "partner-slow", sampleRisk())
	raw, err := store.Get(context.Background(), key)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	var entry cacheEntry
	if err := json.Unmarshal(raw, &entry); err != nil {
		t.Fatalf("payload: %v", err)
	}
	if entry.Quote.PremiumCents != 84210 || entry.Quote.QuoteID != "partner-slow-abc" {
		t.Fatalf("stored quote %+v", entry.Quote)
	}
	if entry.QueriedAt == "" {
		t.Fatal("stored entry is missing queried_at")
	}
}
