package quotation_test

import (
	"context"
	"testing"
	"time"

	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/cache"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/platform"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/quotation"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/resilience"
)

func TestIsolationSameBodyWritesDifferentKeysPerBroker(t *testing.T) {
	forEachIsolationMode(t, func(t *testing.T, mode isolationServiceMode) {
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
	})
}

func TestIsolationSecondBrokerDoesNotReceiveTheFirstBrokersCachedQuote(t *testing.T) {
	forEachIsolationMode(t, func(t *testing.T, mode isolationServiceMode) {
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
	})
}

func TestIsolationEmptyOrColonTenantSkipsCacheReadsAndWrites(t *testing.T) {
	tenants := []struct {
		name   string
		tenant string
	}{
		{name: "empty", tenant: ""},
		{name: "colon", tenant: "corretora:a"},
	}

	for _, tc := range tenants {
		t.Run(tc.name+"/service", func(t *testing.T) {
			forEachIsolationMode(t, func(t *testing.T, mode isolationServiceMode) {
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
		})

		t.Run(tc.name+"/decorator", func(t *testing.T) {
			clock := newIsolationClock()
			store := newCountingStore(cache.NewMemory(func() time.Time { return clock }))
			quoter := newBrokerPremiumQuoter()
			cached, err := resilience.NewCachedQuoter(quoter, store, isolationTTL)
			if err != nil {
				t.Fatalf("NewCachedQuoter: %v", err)
			}
			req := quotation.PartnerRequest{Broker: tc.tenant, Request: isolationRisk()}
			partner := platform.Partner{Name: "partner-slow", BaseURL: "http://slow"}

			if _, err := cached.Quote(context.Background(), partner, req); err != nil {
				t.Fatalf("first Quote: %v", err)
			}
			if _, err := cached.Quote(context.Background(), partner, req); err != nil {
				t.Fatalf("second Quote: %v", err)
			}
			assertCacheUntouchedAndPartnersCalled(t, store, quoter, 2)
		})
	}
}

func TestIsolationDecoratorKeepsTenantCaseInDistinctKeys(t *testing.T) {
	clock := newIsolationClock()
	store := newCountingStore(cache.NewMemory(func() time.Time { return clock }))
	quoter := newBrokerPremiumQuoter()
	cached, err := resilience.NewCachedQuoter(quoter, store, isolationTTL)
	if err != nil {
		t.Fatalf("NewCachedQuoter: %v", err)
	}
	partner := platform.Partner{Name: "partner-slow", BaseURL: "http://slow"}
	risk := isolationRisk()

	if _, err := cached.Quote(context.Background(), partner, quotation.PartnerRequest{Broker: "Corretora-A", Request: risk}); err != nil {
		t.Fatalf("Corretora-A Quote: %v", err)
	}
	if _, err := cached.Quote(context.Background(), partner, quotation.PartnerRequest{Broker: "corretora-a", Request: risk}); err != nil {
		t.Fatalf("corretora-a Quote: %v", err)
	}

	keys := store.uniqueWrittenKeys()
	if len(keys) != 2 {
		t.Fatalf("wrote %d keys, want 2 distinct tenant-case keys: %v", len(keys), keys)
	}
	got := map[string]string{}
	for _, key := range keys {
		tenant, partnerName, _ := parseIsolationKey(t, key)
		got[tenant] = key
		if partnerName != "partner-slow" {
			t.Errorf("key %q partner %q, want partner-slow", key, partnerName)
		}
	}
	if _, ok := got["Corretora-A"]; !ok {
		t.Fatalf("missing verbatim tenant Corretora-A in keys %v", keys)
	}
	if _, ok := got["corretora-a"]; !ok {
		t.Fatalf("missing verbatim tenant corretora-a in keys %v", keys)
	}
	if got["Corretora-A"] == got["corretora-a"] {
		t.Fatalf("tenant case collapsed into one key %q", got["Corretora-A"])
	}
	if quoter.callCount() != 2 {
		t.Fatalf("partner calls %d, want 2 because the tenants must not share a cache entry", quoter.callCount())
	}
}

func assertCacheUntouchedAndPartnersCalled(t *testing.T, store *countingStore, quoter *brokerPremiumQuoter, wantCalls int) {
	t.Helper()
	if store.getCount() != 0 {
		t.Fatalf("cache reads %d, want 0: %v", store.getCount(), store.readKeys())
	}
	if store.setCount() != 0 {
		t.Fatalf("cache writes %d, want 0: %v", store.setCount(), store.writtenKeys())
	}
	if quoter.callCount() != wantCalls {
		t.Fatalf("partner calls %d, want %d", quoter.callCount(), wantCalls)
	}
}
