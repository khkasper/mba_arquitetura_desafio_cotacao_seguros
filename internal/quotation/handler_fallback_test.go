package quotation

import (
	"encoding/json"
	"net/http"
	"reflect"
	"testing"

	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/partner"
)

func fallbackAPI(quoter Quoter) http.Handler {
	return NewAPI(NewService(threePartners, quoter, WithFallback()), []string{"corretora-a", "corretora-b"}).Routes()
}

func TestFallbackHandlerOnePartnerDownReturns200WithDegraded(t *testing.T) {
	quoter := &selectiveFallbackQuoter{
		failOn:  map[string]error{"partner-flaky": &partner.Error{Partner: "partner-flaky", Status: 503, Reason: "partner replied 503"}},
		premium: map[string]int64{"partner-slow": 180000, "partner-degrading": 120000},
	}
	response := postQuotes(fallbackAPI(quoter), "corretora-a", validBody)
	if response.Code != http.StatusOK {
		t.Fatalf("status %d, want 200: %s", response.Code, response.Body)
	}
	if got := response.Header().Get("X-Tenant-Id"); got != "corretora-a" {
		t.Fatalf("X-Tenant-Id %q, want corretora-a", got)
	}

	var body Response
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("unreadable response: %v", err)
	}
	if len(body.Quotes) != 2 {
		t.Fatalf("%d quotes, want 2", len(body.Quotes))
	}
	if body.Quotes[0].PremiumCents > body.Quotes[1].PremiumCents {
		t.Fatalf("quotes not sorted: %+v", body.Quotes)
	}
	if body.Degraded == nil || len(body.Degraded.MissingPartners) != 1 || body.Degraded.MissingPartners[0].Partner != "partner-flaky" {
		t.Fatalf("degraded %+v", body.Degraded)
	}
}

func TestFallbackHandlerAllPartnersDownReturns503(t *testing.T) {
	quoter := &selectiveFallbackQuoter{
		failOn: map[string]error{
			"partner-slow":      &partner.Error{Partner: "partner-slow", Reason: "timeout", Err: timeoutError{}},
			"partner-flaky":     &partner.Error{Partner: "partner-flaky", Reason: "circuit open", Err: partner.ErrCircuitOpen},
			"partner-degrading": &partner.Error{Partner: "partner-degrading", Status: 503, Reason: "partner replied 503"},
		},
	}
	response := postQuotes(fallbackAPI(quoter), "corretora-a", validBody)
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("status %d, want 503: %s", response.Code, response.Body)
	}
	if got := response.Header().Get("Content-Type"); got != "application/json; charset=utf-8" {
		t.Fatalf("Content-Type %q, want application/json", got)
	}
	if got := response.Header().Get("X-Tenant-Id"); got != "" {
		t.Fatalf("X-Tenant-Id %q, want it absent on 503", got)
	}

	var got map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &got); err != nil {
		t.Fatalf("unreadable body: %v", err)
	}
	want := map[string]any{
		"error": "no partner insurer available",
		"degraded": map[string]any{
			"missing_partners": []any{
				map[string]any{"partner": "partner-slow", "reason": "timeout"},
				map[string]any{"partner": "partner-flaky", "reason": "circuit_open"},
				map[string]any{"partner": "partner-degrading", "reason": "upstream_error"},
			},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("body %#v, want %#v", got, want)
	}
}

func TestFallbackOffHandlerStillReturns502(t *testing.T) {
	quoter := &fakeQuoter{premiums: defaultPremiums(), failOn: "partner-flaky"}
	response := postQuotes(testAPI(quoter), "corretora-a", validBody)
	if response.Code != http.StatusBadGateway {
		t.Fatalf("status %d, want 502", response.Code)
	}
}

func TestFallbackHandlerCompleteResponseOmitsDegraded(t *testing.T) {
	response := postQuotes(fallbackAPI(&fakeQuoter{premiums: defaultPremiums()}), "corretora-a", validBody)
	if response.Code != http.StatusOK {
		t.Fatalf("status %d, want 200: %s", response.Code, response.Body)
	}
	var raw map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &raw); err != nil {
		t.Fatalf("unreadable response: %v", err)
	}
	if _, ok := raw["degraded"]; ok {
		t.Fatalf("complete response included degraded: %s", response.Body)
	}
}
