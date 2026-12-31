package quotation_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/cache"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/quotation"
)

func isolationAPI(t *testing.T, quoter quotation.Quoter, store cache.Store, mode isolationServiceMode) http.Handler {
	t.Helper()
	service := newCachedIsolationService(t, quoter, store, mode)
	return quotation.NewAPI(service, isolationEnabledTenants).Routes()
}

func postIsolationQuotes(h http.Handler, tenant, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/quotes", strings.NewReader(body))
	if tenant != "" {
		req.Header.Set(quotation.TenantHeader, tenant)
	}
	response := httptest.NewRecorder()
	h.ServeHTTP(response, req)
	return response
}

func decodeIsolationResponse(t *testing.T, response *httptest.ResponseRecorder) quotation.Response {
	t.Helper()
	var body quotation.Response
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("unreadable response: %v (%s)", err, response.Body)
	}
	return body
}

func TestIsolationHandlerUsesTenantFromHeaderInTheLiteralKey(t *testing.T) {
	forEachIsolationMode(t, func(t *testing.T, mode isolationServiceMode) {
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
	})
}

func TestIsolationHandlerCoverageEmptyAndComprehensiveShareAKey(t *testing.T) {
	forEachIsolationMode(t, func(t *testing.T, mode isolationServiceMode) {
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
	})
}

func TestIsolationInvalidTenantNeitherReadsNorWritesTheCache(t *testing.T) {
	forEachIsolationMode(t, func(t *testing.T, mode isolationServiceMode) {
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
	})
}

func TestIsolationHandlerCacheKeyHidesDocumentAndPlate(t *testing.T) {
	forEachIsolationMode(t, func(t *testing.T, mode isolationServiceMode) {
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
	})
}

func sameKeySet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	seen := make(map[string]int, len(a))
	for _, key := range a {
		seen[key]++
	}
	for _, key := range b {
		if seen[key] == 0 {
			return false
		}
		seen[key]--
	}
	return true
}
