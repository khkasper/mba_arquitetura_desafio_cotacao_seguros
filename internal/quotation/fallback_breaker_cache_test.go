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

type fallbackClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fallbackClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

type fallbackClient struct {
	mu     sync.Mutex
	calls  map[string]int
	failOn map[string]bool
}

func (c *fallbackClient) Quote(_ context.Context, p platform.Partner, _ any) (partner.Quote, error) {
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

func (c *fallbackClient) callCount(name string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls[name]
}

func fallbackRequest() quotation.Request {
	r := quotation.Request{
		Driver:  quotation.Driver{Document: "12345678901", BirthYear: 1988},
		Vehicle: quotation.Vehicle{Plate: "ABC1D23", Model: "Gol 1.0", Year: 2020, ValueCents: 8500000},
	}
	if err := r.Normalize(); err != nil {
		panic(err)
	}
	return r
}

func TestFallbackOpenBreakerMarksCircuitOpenAndDoesNotCallThePartner(t *testing.T) {
	clock := &fallbackClock{now: time.Unix(1_700_000_000, 0).UTC()}
	client := &fallbackClient{failOn: map[string]bool{"partner-flaky": true}}
	partners := []platform.Partner{
		{Name: "partner-slow", BaseURL: "http://slow"},
		{Name: "partner-flaky", BaseURL: "http://flaky"},
		{Name: "partner-degrading", BaseURL: "http://degrading"},
	}
	group := resilience.NewGroup(partners, client, resilience.Config{
		FailureThreshold:         3,
		OpenTimeout:              10 * time.Second,
		HalfOpenMaxProbes:        3,
		HalfOpenSuccessThreshold: 1,
		Now:                      clock.Now,
	})
	service := quotation.NewService(partners, group, quotation.WithFallback())

	for i := 0; i < 3; i++ {
		if _, err := service.Quote(context.Background(), "corretora-a", fallbackRequest()); err != nil {
			t.Fatalf("opening quote %d: %v", i, err)
		}
	}
	if got := group.Breaker("partner-flaky").State(); got != resilience.StateOpen {
		t.Fatalf("breaker state %s, want open", got)
	}
	callsBefore := client.callCount("partner-flaky")

	response, err := service.Quote(context.Background(), "corretora-a", fallbackRequest())
	if err != nil {
		t.Fatalf("Quote: %v", err)
	}
	if client.callCount("partner-flaky") != callsBefore {
		t.Fatal("open breaker still called partner-flaky")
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

func TestFallbackUsesValidCacheHitForAFailingPartner(t *testing.T) {
	clock := &fallbackClock{now: time.Unix(1_700_000_000, 0).UTC()}
	client := &fallbackClient{}
	partners := []platform.Partner{
		{Name: "partner-slow", BaseURL: "http://slow"},
		{Name: "partner-flaky", BaseURL: "http://flaky"},
	}
	group := resilience.NewGroup(partners, client, resilience.Config{
		FailureThreshold:         3,
		OpenTimeout:              10 * time.Second,
		HalfOpenMaxProbes:        3,
		HalfOpenSuccessThreshold: 1,
		Now:                      clock.Now,
	})
	store := cache.NewMemory(clock.Now)
	service := quotation.NewService(partners, group, quotation.WithCache(func(q quotation.Quoter) quotation.Quoter {
		cached, err := resilience.NewCachedQuoter(q, store, 300*time.Second)
		if err != nil {
			t.Fatalf("NewCachedQuoter: %v", err)
		}
		return cached
	}), quotation.WithFallback())

	if _, err := service.Quote(context.Background(), "corretora-a", fallbackRequest()); err != nil {
		t.Fatalf("seed: %v", err)
	}

	client.failOn = map[string]bool{"partner-flaky": true}
	response, err := service.Quote(context.Background(), "corretora-a", fallbackRequest())
	if err != nil {
		t.Fatalf("Quote: %v", err)
	}
	if len(response.Quotes) != 2 {
		t.Fatalf("%d quotes, want 2 from live plus cache", len(response.Quotes))
	}
	if response.Degraded != nil {
		t.Fatalf("valid cache hit should complete the quote, got degraded %+v", response.Degraded)
	}
	var cached partner.Quote
	for _, quote := range response.Quotes {
		if quote.Partner == "partner-flaky" {
			cached = quote
		}
	}
	if cached.Source != "cache" || cached.QuoteID != "partner-flaky-quote" {
		t.Fatalf("flaky quote %+v, want cache hit", cached)
	}
}

func TestFallbackHandlerOpenBreakerReturns200(t *testing.T) {
	clock := &fallbackClock{now: time.Unix(1_700_000_000, 0).UTC()}
	client := &fallbackClient{failOn: map[string]bool{"partner-flaky": true}}
	partners := []platform.Partner{
		{Name: "partner-slow", BaseURL: "http://slow"},
		{Name: "partner-flaky", BaseURL: "http://flaky"},
		{Name: "partner-degrading", BaseURL: "http://degrading"},
	}
	group := resilience.NewGroup(partners, client, resilience.Config{
		FailureThreshold:         3,
		OpenTimeout:              10 * time.Second,
		HalfOpenMaxProbes:        3,
		HalfOpenSuccessThreshold: 1,
		Now:                      clock.Now,
	})
	handler := quotation.NewAPI(quotation.NewService(partners, group, quotation.WithFallback()), []string{"corretora-a"}).Routes()

	body := `{
  "driver": {"document": "12345678901", "birth_year": 1988},
  "vehicle": {"plate": "ABC1D23", "model": "Gol 1.0", "year": 2020, "value_cents": 8500000},
  "coverage": "comprehensive"
}`
	post := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/quotes", strings.NewReader(body))
		req.Header.Set(quotation.TenantHeader, "corretora-a")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		return response
	}
	for i := 0; i < 3; i++ {
		if got := post(); got.Code != http.StatusOK {
			t.Fatalf("opening request %d status %d: %s", i, got.Code, got.Body)
		}
	}

	response := post()
	if response.Code != http.StatusOK {
		t.Fatalf("status %d, want 200: %s", response.Code, response.Body)
	}
	if response.Header().Get("X-Tenant-Id") != "corretora-a" {
		t.Fatalf("missing X-Tenant-Id")
	}
	var payload quotation.Response
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
		t.Fatalf("unreadable: %v", err)
	}
	if payload.Degraded == nil {
		t.Fatal("expected degraded block")
	}
}

func TestFallbackExpiredCacheIsNotServed(t *testing.T) {
	clock := &fallbackClock{now: time.Unix(1_700_000_000, 0).UTC()}
	client := &fallbackClient{}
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
		cached, err := resilience.NewCachedQuoter(q, store, 300*time.Second)
		if err != nil {
			t.Fatalf("NewCachedQuoter: %v", err)
		}
		return cached
	}), quotation.WithFallback())

	if _, err := service.Quote(context.Background(), "corretora-a", fallbackRequest()); err != nil {
		t.Fatalf("seed: %v", err)
	}
	clock.mu.Lock()
	clock.now = clock.now.Add(300 * time.Second)
	clock.mu.Unlock()
	client.failOn = map[string]bool{"partner-slow": true}

	_, err := service.Quote(context.Background(), "corretora-a", fallbackRequest())
	var unavailable *quotation.UnavailableError
	if !errors.As(err, &unavailable) {
		t.Fatalf("error %v, want UnavailableError after the cache expired", err)
	}
}
