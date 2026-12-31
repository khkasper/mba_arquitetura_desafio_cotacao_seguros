package quotation_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/cache"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/partner"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/platform"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/quotation"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/resilience"
)

type openBreakerClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *openBreakerClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *openBreakerClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

type openBreakerClient struct {
	mu     sync.Mutex
	calls  map[string]int
	failOn map[string]bool
}

func (c *openBreakerClient) Quote(_ context.Context, p platform.Partner, _ any) (partner.Quote, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.calls == nil {
		c.calls = map[string]int{}
	}
	c.calls[p.Name]++
	if c.failOn[p.Name] {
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

func (c *openBreakerClient) callCount(name string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls[name]
}

func openBreakerRequest(plate string) quotation.Request {
	r := quotation.Request{
		Driver:  quotation.Driver{Document: "12345678901", BirthYear: 1988},
		Vehicle: quotation.Vehicle{Plate: plate, Model: "Gol 1.0", Year: 2020, ValueCents: 8500000},
	}
	if err := r.Normalize(); err != nil {
		panic(err)
	}
	return r
}

func openBreakerPartners() []platform.Partner {
	return []platform.Partner{
		{Name: "partner-slow", BaseURL: "http://slow"},
		{Name: "partner-flaky", BaseURL: "http://flaky"},
		{Name: "partner-degrading", BaseURL: "http://degrading"},
	}
}

type countingQuoter struct {
	next  quotation.Quoter
	mu    sync.Mutex
	calls map[string]int
}

func (c *countingQuoter) Quote(ctx context.Context, p platform.Partner, request any) (partner.Quote, error) {
	c.mu.Lock()
	if c.calls == nil {
		c.calls = map[string]int{}
	}
	c.calls[p.Name]++
	c.mu.Unlock()
	return c.next.Quote(ctx, p, request)
}

func (c *countingQuoter) callCount(name string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls[name]
}

type prefixCountingStore struct {
	inner cache.Store
	mu    sync.Mutex
	gets  map[string]int
	sets  map[string]int
}

func (s *prefixCountingStore) Get(ctx context.Context, key string) ([]byte, error) {
	s.mu.Lock()
	if s.gets == nil {
		s.gets = map[string]int{}
	}
	s.gets[key]++
	s.mu.Unlock()
	return s.inner.Get(ctx, key)
}

func (s *prefixCountingStore) Set(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	s.mu.Lock()
	if s.sets == nil {
		s.sets = map[string]int{}
	}
	s.sets[key]++
	s.mu.Unlock()
	return s.inner.Set(ctx, key, value, ttl)
}

func (s *prefixCountingStore) getCount(key string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.gets[key]
}

func (s *prefixCountingStore) setCount(key string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sets[key]
}

func newOpenBreakerService(t *testing.T, partners []platform.Partner, client quotation.Quoter, clock *openBreakerClock, store cache.Store) (*quotation.Service, *resilience.Group) {
	t.Helper()
	service, group, _ := newCountedOpenBreakerService(t, partners, client, clock, store)
	return service, group
}

func newCountedOpenBreakerService(t *testing.T, partners []platform.Partner, client quotation.Quoter, clock *openBreakerClock, store cache.Store) (*quotation.Service, *resilience.Group, *countingQuoter) {
	t.Helper()
	group := resilience.NewGroup(partners, client, resilience.Config{
		FailureThreshold:         3,
		OpenTimeout:              10 * time.Second,
		HalfOpenMaxProbes:        3,
		HalfOpenSuccessThreshold: 1,
		Now:                      clock.Now,
	})
	admissions := &countingQuoter{next: group}
	service := quotation.NewService(partners, admissions, quotation.WithCache(func(q quotation.Quoter) quotation.Quoter {
		cached, err := resilience.NewCachedQuoter(q, store, 300*time.Second)
		if err != nil {
			t.Fatalf("NewCachedQuoter: %v", err)
		}
		return cached
	}), quotation.WithFallback())
	return service, group, admissions
}

func openPartnerBreaker(t *testing.T, service *quotation.Service, client *openBreakerClient, partnerName, plate string) {
	t.Helper()
	client.mu.Lock()
	if client.failOn == nil {
		client.failOn = map[string]bool{}
	}
	client.failOn[partnerName] = true
	client.mu.Unlock()

	other := openBreakerRequest(plate)
	for i := 0; i < 3; i++ {
		_, err := service.Quote(context.Background(), "corretora-a", other)
		if err != nil {
			var unavailable *quotation.UnavailableError
			if !errors.As(err, &unavailable) {
				t.Fatalf("opening %s quote %d: %v", partnerName, i, err)
			}
		}
	}

	client.mu.Lock()
	client.failOn[partnerName] = false
	client.mu.Unlock()
}

func quoteByPartner(quotes []partner.Quote, name string) partner.Quote {
	for _, quote := range quotes {
		if quote.Partner == name {
			return quote
		}
	}
	return partner.Quote{}
}

func TestOpenBreakerServesValidCacheHitWithoutCallingClientOrBreaker(t *testing.T) {
	clock := &openBreakerClock{now: time.Unix(1_700_000_000, 0).UTC()}
	client := &openBreakerClient{}
	partners := openBreakerPartners()
	store := cache.NewMemory(clock.Now)
	service, group, admissions := newCountedOpenBreakerService(t, partners, client, clock, store)

	seed, err := service.Quote(context.Background(), "corretora-a", openBreakerRequest("ABC1D23"))
	if err != nil {
		t.Fatalf("seed: %v", err)
	}
	seeded := quoteByPartner(seed.Quotes, "partner-flaky")

	openPartnerBreaker(t, service, client, "partner-flaky", "XYZ9K88")
	if got := group.Breaker("partner-flaky").State(); got != resilience.StateOpen {
		t.Fatalf("breaker state %s, want open", got)
	}
	callsBefore := client.callCount("partner-flaky")
	admissionsBefore := admissions.callCount("partner-flaky")

	response, err := service.Quote(context.Background(), "corretora-a", openBreakerRequest("ABC1D23"))
	if err != nil {
		t.Fatalf("Quote: %v", err)
	}
	if client.callCount("partner-flaky") != callsBefore {
		t.Fatal("open breaker cache hit still called the client")
	}
	if admissions.callCount("partner-flaky") != admissionsBefore {
		t.Fatal("open breaker cache hit still admitted the breaker")
	}
	if group.Breaker("partner-flaky").State() != resilience.StateOpen {
		t.Fatal("cache hit changed the open breaker state")
	}
	hit := quoteByPartner(response.Quotes, "partner-flaky")
	if hit.Source != "cache" {
		t.Fatalf("source %q, want cache", hit.Source)
	}
	if hit.OriginalQuoteID != seeded.QuoteID || hit.QuoteID != seeded.QuoteID {
		t.Fatalf("quote ids %+v, want original %q", hit, seeded.QuoteID)
	}
	if hit.QueriedAt == "" {
		t.Fatal("cache hit is missing queried_at")
	}
	if hit.PremiumCents != seeded.PremiumCents {
		t.Fatalf("premium %d, want cached %d", hit.PremiumCents, seeded.PremiumCents)
	}
	if response.Degraded != nil {
		t.Fatalf("complete cache hit carried degraded: %+v", response.Degraded)
	}
}

func TestOpenBreakerWithoutCacheEntryMarksCircuitOpen(t *testing.T) {
	clock := &openBreakerClock{now: time.Unix(1_700_000_000, 0).UTC()}
	client := &openBreakerClient{}
	partners := openBreakerPartners()
	inner := cache.NewMemory(clock.Now)
	store := &prefixCountingStore{inner: inner}
	service, group := newOpenBreakerService(t, partners, client, clock, store)

	openPartnerBreaker(t, service, client, "partner-flaky", "XYZ9K88")
	if got := group.Breaker("partner-flaky").State(); got != resilience.StateOpen {
		t.Fatalf("breaker state %s, want open", got)
	}
	callsBefore := client.callCount("partner-flaky")
	flakyKey := quotation.QuoteCacheKey("corretora-a", "partner-flaky", openBreakerRequest("ABC1D23"))
	getsBefore := store.getCount(flakyKey)
	setsBefore := store.setCount(flakyKey)

	response, err := service.Quote(context.Background(), "corretora-a", openBreakerRequest("ABC1D23"))
	if err != nil {
		t.Fatalf("Quote: %v", err)
	}
	if client.callCount("partner-flaky") != callsBefore {
		t.Fatal("open breaker called the client on a cache miss")
	}
	if store.getCount(flakyKey) != getsBefore+1 {
		t.Fatalf("flaky cache reads %d, want one miss read", store.getCount(flakyKey)-getsBefore)
	}
	if store.setCount(flakyKey) != setsBefore {
		t.Fatal("failed open-breaker partner wrote a cache entry")
	}
	if _, err := inner.Get(context.Background(), flakyKey); err != cache.ErrMiss {
		t.Fatalf("failed partner left a cache entry: %v", err)
	}
	if response.Degraded == nil {
		t.Fatal("expected degraded block")
	}
	found := false
	for _, missing := range response.Degraded.MissingPartners {
		if missing.Partner == "partner-flaky" {
			found = true
			if missing.Reason != "circuit_open" {
				t.Fatalf("reason %q, want circuit_open", missing.Reason)
			}
		}
	}
	if !found {
		t.Fatalf("partner-flaky missing from degraded: %+v", response.Degraded)
	}
}

func TestOpenBreakerDoesNotServeExpiredCacheEntry(t *testing.T) {
	clock := &openBreakerClock{now: time.Unix(1_700_000_000, 0).UTC()}
	client := &openBreakerClient{}
	partners := openBreakerPartners()
	store := cache.NewMemory(clock.Now)
	service, group := newOpenBreakerService(t, partners, client, clock, store)

	if _, err := service.Quote(context.Background(), "corretora-a", openBreakerRequest("ABC1D23")); err != nil {
		t.Fatalf("seed: %v", err)
	}
	valid, err := service.Quote(context.Background(), "corretora-a", openBreakerRequest("ABC1D23"))
	if err != nil {
		t.Fatalf("valid cache read: %v", err)
	}
	if quoteByPartner(valid.Quotes, "partner-flaky").Source != "cache" {
		t.Fatal("seeded entry was not a valid cache hit before expiry")
	}
	clock.Advance(300 * time.Second)
	openPartnerBreaker(t, service, client, "partner-flaky", "XYZ9K88")
	if got := group.Breaker("partner-flaky").State(); got != resilience.StateOpen {
		t.Fatalf("breaker state %s, want open", got)
	}

	response, err := service.Quote(context.Background(), "corretora-a", openBreakerRequest("ABC1D23"))
	if err != nil {
		t.Fatalf("Quote: %v", err)
	}
	if quoteByPartner(response.Quotes, "partner-flaky").QuoteID != "" {
		t.Fatalf("expired cache entry was served: %+v", response.Quotes)
	}
	if response.Degraded == nil {
		t.Fatal("expected degraded block after expiry")
	}
	found := false
	for _, missing := range response.Degraded.MissingPartners {
		if missing.Partner == "partner-flaky" && missing.Reason == "circuit_open" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expired open-breaker miss was not circuit_open: %+v", response.Degraded)
	}
}

func TestAllOpenBreakersWithCacheHitsReturnComplete200(t *testing.T) {
	clock := &openBreakerClock{now: time.Unix(1_700_000_000, 0).UTC()}
	client := &openBreakerClient{}
	partners := openBreakerPartners()
	store := cache.NewMemory(clock.Now)
	service, group := newOpenBreakerService(t, partners, client, clock, store)

	if _, err := service.Quote(context.Background(), "corretora-a", openBreakerRequest("ABC1D23")); err != nil {
		t.Fatalf("seed: %v", err)
	}
	plates := map[string]string{
		"partner-slow":      "OPN1A11",
		"partner-flaky":     "OPN2B22",
		"partner-degrading": "OPN3C33",
	}
	for _, name := range []string{"partner-slow", "partner-flaky", "partner-degrading"} {
		openPartnerBreaker(t, service, client, name, plates[name])
		if got := group.Breaker(name).State(); got != resilience.StateOpen {
			t.Fatalf("%s breaker state %s, want open", name, got)
		}
	}

	handler := quotation.NewAPI(service, []string{"corretora-a"}).Routes()
	body := `{
  "driver": {"document": "12345678901", "birth_year": 1988},
  "vehicle": {"plate": "ABC1D23", "model": "Gol 1.0", "year": 2020, "value_cents": 8500000},
  "coverage": "comprehensive"
}`
	req := httptest.NewRequest(http.MethodPost, "/quotes", strings.NewReader(body))
	req.Header.Set(quotation.TenantHeader, "corretora-a")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, req)

	if response.Code != http.StatusOK {
		t.Fatalf("status %d, want 200: %s", response.Code, response.Body)
	}
	if response.Header().Get("X-Tenant-Id") != "corretora-a" {
		t.Fatal("missing X-Tenant-Id")
	}
	var payload quotation.Response
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
		t.Fatalf("unreadable: %v", err)
	}
	if payload.Degraded != nil {
		t.Fatalf("complete cache response carried degraded: %+v", payload.Degraded)
	}
	if len(payload.Quotes) != 3 {
		t.Fatalf("%d quotes, want 3", len(payload.Quotes))
	}
	for _, quote := range payload.Quotes {
		if quote.Source != "cache" || quote.OriginalQuoteID == "" || quote.QueriedAt == "" {
			t.Fatalf("quote %+v, want cache traceability fields", quote)
		}
	}
}

func TestCacheKeyPrefixChangeMissesOldEntries(t *testing.T) {
	risk := openBreakerRequest("ABC1D23")
	key := quotation.QuoteCacheKey("corretora-a", "partner-slow", risk)
	if !strings.HasPrefix(key, "quote:v1:") {
		t.Fatalf("key %q, want quote:v1 prefix", key)
	}
	clock := &openBreakerClock{now: time.Unix(1_700_000_000, 0).UTC()}
	store := cache.NewMemory(clock.Now)
	oldKey := "quote:v0:" + strings.TrimPrefix(key, "quote:v1:")
	stale := []byte(`{"quote":{"partner":"partner-slow","quote_id":"stale-v0","premium_cents":1,"currency":"BRL","valid_for_seconds":300},"queried_at":"2026-12-31T00:00:00Z"}`)
	if err := store.Set(context.Background(), oldKey, stale, 300*time.Second); err != nil {
		t.Fatalf("Set: %v", err)
	}

	client := &openBreakerClient{}
	partners := []platform.Partner{{Name: "partner-slow", BaseURL: "http://slow"}}
	service, _ := newOpenBreakerService(t, partners, client, clock, store)
	response, err := service.Quote(context.Background(), "corretora-a", risk)
	if err != nil {
		t.Fatalf("Quote: %v", err)
	}
	if client.callCount("partner-slow") != 1 {
		t.Fatalf("partner calls %d, want 1 after a prefix miss", client.callCount("partner-slow"))
	}
	if response.Quotes[0].Source == "cache" || response.Quotes[0].QuoteID == "stale-v0" {
		t.Fatalf("v0 entry was served: %+v", response.Quotes[0])
	}
	if _, err := store.Get(context.Background(), key); err != nil {
		t.Fatalf("v1 key was not written after the miss: %v", err)
	}
}
