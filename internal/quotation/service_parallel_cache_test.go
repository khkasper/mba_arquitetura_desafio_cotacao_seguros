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
