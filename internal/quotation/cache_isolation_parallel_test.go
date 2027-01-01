package quotation_test

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/cache"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/partner"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/platform"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/quotation"
)

// parallelIsolationMode reuses the isolation helpers without editing the
// serial-only modes table in cache_isolation_helpers_test.go.
func parallelIsolationMode() isolationServiceMode {
	return isolationServiceMode{
		name: "parallel",
		opts: func(wrap func(quotation.Quoter) quotation.Quoter) []quotation.Option {
			return []quotation.Option{quotation.WithCache(wrap), quotation.WithParallel()}
		},
	}
}

func TestParallelIsolationSameBodyWritesDifferentKeysPerBroker(t *testing.T) {
	mode := parallelIsolationMode()
	clock := newIsolationClock()
	store := newCountingStore(cache.NewMemory(func() time.Time { return clock }))
	quoter := newBrokerPremiumQuoter()
	service := newCachedIsolationService(t, quoter, store, mode)
	risk := isolationRisk()

	if _, err := service.Quote(context.Background(), isolationBrokerA, risk); err != nil {
		t.Fatalf("broker A Quote: %v", err)
	}
	keysA := store.uniqueWrittenKeys()
	assertKeysMatchLiteralFormat(t, keysA, isolationBrokerA, risk)

	if _, err := service.Quote(context.Background(), isolationBrokerB, risk); err != nil {
		t.Fatalf("broker B Quote: %v", err)
	}
	var keysB []string
	for _, key := range store.uniqueWrittenKeys() {
		tenant, _, _ := parseIsolationKey(t, key)
		if tenant == isolationBrokerB {
			keysB = append(keysB, key)
		}
	}
	assertKeysMatchLiteralFormat(t, keysB, isolationBrokerB, risk)

	seen := make(map[string]struct{}, len(keysA))
	for _, key := range keysA {
		seen[key] = struct{}{}
	}
	for _, key := range keysB {
		if _, overlap := seen[key]; overlap {
			t.Fatalf("brokers shared cache key %q", key)
		}
	}
}

func TestParallelIsolationSecondBrokerDoesNotReceiveTheFirstBrokersCachedQuote(t *testing.T) {
	mode := parallelIsolationMode()
	clock := newIsolationClock()
	store := newCountingStore(cache.NewMemory(func() time.Time { return clock }))
	quoter := newBrokerPremiumQuoter()
	service := newCachedIsolationService(t, quoter, store, mode)
	risk := isolationRisk()

	firstA, err := service.Quote(context.Background(), isolationBrokerA, risk)
	if err != nil {
		t.Fatalf("broker A Quote: %v", err)
	}
	assertLivePremiums(t, firstA.Quotes, quoter.premiums[isolationBrokerA], isolationBrokerA)
	if firstA.TenantID != isolationBrokerA {
		t.Fatalf("broker A tenant_id %q", firstA.TenantID)
	}
	if quoter.callsForBroker(isolationBrokerA) != len(isolationPartners) {
		t.Fatalf("broker A partner calls %d, want %d", quoter.callsForBroker(isolationBrokerA), len(isolationPartners))
	}
	if store.setCount() != len(isolationPartners) {
		t.Fatalf("after broker A, cache writes %d, want %d", store.setCount(), len(isolationPartners))
	}

	hitA, err := service.Quote(context.Background(), isolationBrokerA, risk)
	if err != nil {
		t.Fatalf("broker A cache hit: %v", err)
	}
	if quoter.callCount() != len(isolationPartners) {
		t.Fatalf("broker A hit called partners again: %d calls", quoter.callCount())
	}
	for _, quote := range hitA.Quotes {
		if quote.Source != "cache" {
			t.Fatalf("broker A repeat was not served from cache: %+v", quote)
		}
		if quote.PremiumCents != quoter.premiums[isolationBrokerA][quote.Partner] {
			t.Fatalf("broker A cached premium %d, want %d", quote.PremiumCents, quoter.premiums[isolationBrokerA][quote.Partner])
		}
	}

	callsBeforeB := quoter.callCount()
	firstB, err := service.Quote(context.Background(), isolationBrokerB, risk)
	if err != nil {
		t.Fatalf("broker B Quote: %v", err)
	}
	if quoter.callsForBroker(isolationBrokerB) != len(isolationPartners) {
		t.Fatalf("broker B partner calls %d, want %d (partners must be called for B)", quoter.callsForBroker(isolationBrokerB), len(isolationPartners))
	}
	if quoter.callCount() != callsBeforeB+len(isolationPartners) {
		t.Fatalf("partner calls after B %d, want %d", quoter.callCount(), callsBeforeB+len(isolationPartners))
	}
	if firstB.TenantID != isolationBrokerB {
		t.Fatalf("broker B tenant_id %q", firstB.TenantID)
	}
	assertLivePremiums(t, firstB.Quotes, quoter.premiums[isolationBrokerB], isolationBrokerB)

	gotB := premiumsByPartner(firstB.Quotes)
	gotA := premiumsByPartner(firstA.Quotes)
	for _, p := range isolationPartners {
		if gotB[p.Name] == gotA[p.Name] {
			t.Errorf("broker B received broker A's premium %d for %s", gotB[p.Name], p.Name)
		}
		if gotB[p.Name] == quoter.premiums[isolationBrokerA][p.Name] {
			t.Errorf("broker B received broker A's cached premium for %s", p.Name)
		}
	}
}

func TestParallelIsolationEmptyOrColonTenantSkipsCacheReadsAndWrites(t *testing.T) {
	tenants := []struct {
		name   string
		tenant string
	}{
		{name: "empty", tenant: ""},
		{name: "colon", tenant: "corretora:a"},
	}

	for _, tc := range tenants {
		t.Run(tc.name+"/service", func(t *testing.T) {
			mode := parallelIsolationMode()
			clock := newIsolationClock()
			store := newCountingStore(cache.NewMemory(func() time.Time { return clock }))
			quoter := newBrokerPremiumQuoter()
			service := newCachedIsolationService(t, quoter, store, mode)
			risk := isolationRisk()

			if _, err := service.Quote(context.Background(), tc.tenant, risk); err != nil {
				t.Fatalf("first Quote: %v", err)
			}
			if _, err := service.Quote(context.Background(), tc.tenant, risk); err != nil {
				t.Fatalf("second Quote: %v", err)
			}
			assertCacheUntouchedAndPartnersCalled(t, store, quoter, 2*len(isolationPartners))
		})
	}
}

func TestParallelIsolationHandlerUsesTenantFromHeaderInTheLiteralKey(t *testing.T) {
	mode := parallelIsolationMode()
	clock := newIsolationClock()
	store := newCountingStore(cache.NewMemory(func() time.Time { return clock }))
	quoter := newBrokerPremiumQuoter()
	api := isolationAPI(t, quoter, store, mode)
	body := isolationBody("comprehensive")
	risk := isolationRisk()

	responseA := postIsolationQuotes(api, isolationBrokerA, body)
	if responseA.Code != http.StatusOK {
		t.Fatalf("broker A status %d: %s", responseA.Code, responseA.Body)
	}
	if got := responseA.Header().Get(quotation.TenantHeader); got != isolationBrokerA {
		t.Fatalf("response X-Tenant-Id %q, want %q", got, isolationBrokerA)
	}
	decodedA := decodeIsolationResponse(t, responseA)
	if decodedA.TenantID != isolationBrokerA {
		t.Fatalf("broker A tenant_id %q", decodedA.TenantID)
	}
	assertKeysMatchLiteralFormat(t, store.uniqueWrittenKeys(), isolationBrokerA, risk)

	responseB := postIsolationQuotes(api, isolationBrokerB, body)
	if responseB.Code != http.StatusOK {
		t.Fatalf("broker B status %d: %s", responseB.Code, responseB.Body)
	}
	if got := responseB.Header().Get(quotation.TenantHeader); got != isolationBrokerB {
		t.Fatalf("response X-Tenant-Id %q, want %q", got, isolationBrokerB)
	}

	var keysB []string
	for _, key := range store.uniqueWrittenKeys() {
		tenant, _, _ := parseIsolationKey(t, key)
		if tenant == isolationBrokerB {
			keysB = append(keysB, key)
		}
		if tenant != isolationBrokerA && tenant != isolationBrokerB {
			t.Errorf("cache key %q used a tenant that did not come from X-Tenant-Id", key)
		}
	}
	assertKeysMatchLiteralFormat(t, keysB, isolationBrokerB, risk)
}

func TestParallelIsolationInvalidTenantNeitherReadsNorWritesTheCache(t *testing.T) {
	mode := parallelIsolationMode()
	clock := newIsolationClock()
	store := newCountingStore(cache.NewMemory(func() time.Time { return clock }))
	quoter := newBrokerPremiumQuoter()
	api := isolationAPI(t, quoter, store, mode)
	body := isolationBody("comprehensive")

	missing := postIsolationQuotes(api, "", body)
	if missing.Code != http.StatusBadRequest {
		t.Fatalf("missing tenant status %d, want 400: %s", missing.Code, missing.Body)
	}
	unknown := postIsolationQuotes(api, "corretora-pirata", body)
	if unknown.Code != http.StatusForbidden {
		t.Fatalf("unknown broker status %d, want 403: %s", unknown.Code, unknown.Body)
	}

	if store.getCount() != 0 {
		t.Fatalf("invalid tenant read the cache %d times: %v", store.getCount(), store.readKeys())
	}
	if store.setCount() != 0 {
		t.Fatalf("invalid tenant wrote the cache %d times: %v", store.setCount(), store.writtenKeys())
	}
	if quoter.callCount() != 0 {
		t.Fatalf("invalid tenant called the partners %d times", quoter.callCount())
	}

	ok := postIsolationQuotes(api, isolationBrokerA, body)
	if ok.Code != http.StatusOK {
		t.Fatalf("enabled broker status %d: %s", ok.Code, ok.Body)
	}
	if store.getCount() == 0 || store.setCount() == 0 {
		t.Fatalf("enabled broker did not use the cache (gets=%d sets=%d); the counting store would not catch a leak", store.getCount(), store.setCount())
	}
}

func TestParallelIsolationHandlerCacheKeyHidesDocumentAndPlate(t *testing.T) {
	mode := parallelIsolationMode()
	clock := newIsolationClock()
	store := newCountingStore(cache.NewMemory(func() time.Time { return clock }))
	api := isolationAPI(t, newBrokerPremiumQuoter(), store, mode)

	response := postIsolationQuotes(api, isolationBrokerA, isolationBody("comprehensive"))
	if response.Code != http.StatusOK {
		t.Fatalf("status %d: %s", response.Code, response.Body)
	}
	keys := store.uniqueWrittenKeys()
	if len(keys) == 0 {
		t.Fatal("enabled broker wrote no cache keys")
	}
	for _, key := range keys {
		assertKeyHidesPII(t, key, "12345678901", "ABC1D23")
		assertKeyHidesPII(t, key, "12345678901", "abc1d23")
	}
	for _, key := range store.readKeys() {
		assertKeyHidesPII(t, key, "12345678901", "ABC1D23")
		assertKeyHidesPII(t, key, "12345678901", "abc1d23")
	}
}

type caseSensitivePremiumQuoter struct {
	mu       sync.Mutex
	calls    int
	premiums map[string]int64
}

func (q *caseSensitivePremiumQuoter) Quote(_ context.Context, p platform.Partner, request any) (partner.Quote, error) {
	broker, _, ok := quotation.CacheIdentity(request)
	if !ok {
		return partner.Quote{}, fmt.Errorf("partner request is not a quotation.PartnerRequest")
	}
	premium, found := q.premiums[broker]
	if !found {
		return partner.Quote{}, fmt.Errorf("no premium for broker %q", broker)
	}

	q.mu.Lock()
	q.calls++
	q.mu.Unlock()
	return partner.Quote{
		Partner:         p.Name,
		QuoteID:         p.Name + "-" + broker,
		PremiumCents:    premium,
		Currency:        "BRL",
		ValidForSeconds: 300,
	}, nil
}

func (q *caseSensitivePremiumQuoter) callCount() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.calls
}

func TestParallelIsolationKeepsTenantCaseInDistinctKeys(t *testing.T) {
	clock := newIsolationClock()
	store := newCountingStore(cache.NewMemory(func() time.Time { return clock }))
	quoter := &caseSensitivePremiumQuoter{premiums: map[string]int64{
		"Corretora-A": 111000,
		"corretora-a": 222000,
	}}
	service := quotation.NewService(isolationPartners, quoter, quotation.WithCache(parallelCacheWrap(t, store)), quotation.WithParallel())
	risk := isolationRisk()

	var wg sync.WaitGroup
	start := make(chan struct{})
	errUpper := make(chan error, 1)
	errLower := make(chan error, 1)
	respUpper := make(chan quotation.Response, 1)
	respLower := make(chan quotation.Response, 1)

	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		response, err := service.Quote(context.Background(), "Corretora-A", risk)
		respUpper <- response
		errUpper <- err
	}()
	go func() {
		defer wg.Done()
		<-start
		response, err := service.Quote(context.Background(), "corretora-a", risk)
		respLower <- response
		errLower <- err
	}()
	close(start)
	wg.Wait()

	if err := <-errUpper; err != nil {
		t.Fatalf("Corretora-A Quote: %v", err)
	}
	if err := <-errLower; err != nil {
		t.Fatalf("corretora-a Quote: %v", err)
	}
	upper := <-respUpper
	lower := <-respLower
	assertTenantCasePremiums(t, upper, "Corretora-A", 111000)
	assertTenantCasePremiums(t, lower, "corretora-a", 222000)

	keys := store.uniqueWrittenKeys()
	if len(keys) != 2*len(isolationPartners) {
		t.Fatalf("wrote %d keys, want %d distinct tenant-case keys: %v", len(keys), 2*len(isolationPartners), keys)
	}
	seen := map[string]int{}
	for _, key := range keys {
		tenant, _, _ := parseIsolationKey(t, key)
		if tenant != "Corretora-A" && tenant != "corretora-a" {
			t.Errorf("key %q used tenant %q, want a verbatim case form", key, tenant)
		}
		seen[tenant]++
	}
	if seen["Corretora-A"] != len(isolationPartners) || seen["corretora-a"] != len(isolationPartners) {
		t.Fatalf("tenant-case key counts %v, want %d keys per verbatim tenant", seen, len(isolationPartners))
	}

	hitUpper, err := service.Quote(context.Background(), "Corretora-A", risk)
	if err != nil {
		t.Fatalf("Corretora-A cache hit: %v", err)
	}
	hitLower, err := service.Quote(context.Background(), "corretora-a", risk)
	if err != nil {
		t.Fatalf("corretora-a cache hit: %v", err)
	}
	assertTenantCasePremiums(t, hitUpper, "Corretora-A", 111000)
	assertTenantCasePremiums(t, hitLower, "corretora-a", 222000)
	for _, quote := range append(hitUpper.Quotes, hitLower.Quotes...) {
		if quote.Source != "cache" {
			t.Fatalf("repeat quote was not served from cache: %+v", quote)
		}
	}
	if quoter.callCount() != 2*len(isolationPartners) {
		t.Fatalf("partner calls %d, want %d after cache hits", quoter.callCount(), 2*len(isolationPartners))
	}
}

func TestParallelIsolationHandlerCoverageEmptyAndComprehensiveShareAKey(t *testing.T) {
	mode := parallelIsolationMode()
	risk := isolationRisk()

	quoteWith := func(body string) []string {
		clock := newIsolationClock()
		store := newCountingStore(cache.NewMemory(func() time.Time { return clock }))
		api := isolationAPI(t, newBrokerPremiumQuoter(), store, mode)
		response := postIsolationQuotes(api, isolationBrokerA, body)
		if response.Code != http.StatusOK {
			t.Fatalf("status %d: %s", response.Code, response.Body)
		}
		return store.uniqueWrittenKeys()
	}

	omitted := quoteWith(isolationBodyWithoutCoverage())
	empty := quoteWith(isolationBody(""))
	comprehensive := quoteWith(isolationBody("comprehensive"))
	thirdParty := quoteWith(isolationBody("third_party"))

	assertKeysMatchLiteralFormat(t, omitted, isolationBrokerA, risk)
	assertKeysMatchLiteralFormat(t, empty, isolationBrokerA, risk)
	assertKeysMatchLiteralFormat(t, comprehensive, isolationBrokerA, risk)

	if !sameKeySet(omitted, comprehensive) {
		t.Fatalf("omitted coverage keys %v, want the same keys as comprehensive %v", omitted, comprehensive)
	}
	if !sameKeySet(empty, comprehensive) {
		t.Fatalf("empty coverage keys %v, want the same keys as comprehensive %v", empty, comprehensive)
	}
	if sameKeySet(thirdParty, comprehensive) {
		t.Fatalf("third_party keys %v matched comprehensive", thirdParty)
	}

	thirdPartyRisk := risk
	thirdPartyRisk.Coverage = "third_party"
	assertKeysMatchLiteralFormat(t, thirdParty, isolationBrokerA, thirdPartyRisk)
}

func assertTenantCasePremiums(t *testing.T, response quotation.Response, tenant string, premium int64) {
	t.Helper()
	if response.TenantID != tenant {
		t.Fatalf("tenant_id %q, want %q", response.TenantID, tenant)
	}
	if len(response.Quotes) != len(isolationPartners) {
		t.Fatalf("%s: %d quotes, want %d", tenant, len(response.Quotes), len(isolationPartners))
	}
	for _, quote := range response.Quotes {
		if quote.PremiumCents != premium {
			t.Errorf("%s partner %s premium %d, want %d", tenant, quote.Partner, quote.PremiumCents, premium)
		}
		if quote.QuoteID != quote.Partner+"-"+tenant {
			t.Errorf("%s partner %s quote_id %q, want live id for that tenant case", tenant, quote.Partner, quote.QuoteID)
		}
	}
}
