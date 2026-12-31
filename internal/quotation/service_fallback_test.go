package quotation

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/partner"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/platform"
)

type timeoutError struct{}

func (timeoutError) Error() string   { return "partner timed out" }
func (timeoutError) Timeout() bool   { return true }
func (timeoutError) Temporary() bool { return true }

var _ net.Error = timeoutError{}

type selectiveFallbackQuoter struct {
	failOn  map[string]error
	premium map[string]int64
	calls   []string
}

func (s *selectiveFallbackQuoter) Quote(_ context.Context, p platform.Partner, _ any) (partner.Quote, error) {
	s.calls = append(s.calls, p.Name)
	if err, ok := s.failOn[p.Name]; ok {
		return partner.Quote{}, err
	}
	return partner.Quote{
		Partner:         p.Name,
		QuoteID:         p.Name + "-quote",
		PremiumCents:    s.premium[p.Name],
		Currency:        "BRL",
		ValidForSeconds: 300,
	}, nil
}

func TestFallbackOnePartnerFailureReturnsTheOthersSorted(t *testing.T) {
	quoter := &selectiveFallbackQuoter{
		failOn:  map[string]error{"partner-flaky": &partner.Error{Partner: "partner-flaky", Status: 503, Reason: "partner replied 503"}},
		premium: map[string]int64{"partner-slow": 180000, "partner-degrading": 120000},
	}
	response, err := NewService(threePartners, quoter, WithFallback()).Quote(context.Background(), "corretora-a", validRequest())
	if err != nil {
		t.Fatalf("Quote: %v", err)
	}
	if len(response.Quotes) != 2 {
		t.Fatalf("%d quotes, want 2", len(response.Quotes))
	}
	if response.Quotes[0].Partner != "partner-degrading" || response.Quotes[1].Partner != "partner-slow" {
		t.Fatalf("quotes not sorted by premium: %+v", response.Quotes)
	}
	if response.Degraded == nil || len(response.Degraded.MissingPartners) != 1 {
		t.Fatalf("degraded block missing: %+v", response.Degraded)
	}
	missing := response.Degraded.MissingPartners[0]
	if missing.Partner != "partner-flaky" || missing.Reason != reasonUpstreamError {
		t.Fatalf("missing %+v, want partner-flaky/upstream_error", missing)
	}
}

func TestFallbackTimeoutAndCircuitOpenReasons(t *testing.T) {
	quoter := &selectiveFallbackQuoter{
		failOn: map[string]error{
			"partner-flaky":     &partner.Error{Partner: "partner-flaky", Reason: "timeout", Err: timeoutError{}},
			"partner-degrading": &partner.Error{Partner: "partner-degrading", Reason: "circuit open", Err: partner.ErrCircuitOpen},
		},
		premium: map[string]int64{"partner-slow": 180000},
	}
	response, err := NewService(threePartners, quoter, WithFallback()).Quote(context.Background(), "corretora-a", validRequest())
	if err != nil {
		t.Fatalf("Quote: %v", err)
	}
	if response.Degraded == nil || len(response.Degraded.MissingPartners) != 2 {
		t.Fatalf("degraded %+v", response.Degraded)
	}
	got := map[string]string{}
	for _, missing := range response.Degraded.MissingPartners {
		got[missing.Partner] = missing.Reason
	}
	if got["partner-flaky"] != reasonTimeout {
		t.Errorf("flaky reason %q, want timeout", got["partner-flaky"])
	}
	if got["partner-degrading"] != reasonCircuitOpen {
		t.Errorf("degrading reason %q, want circuit_open", got["partner-degrading"])
	}
}

func TestFallbackAllPartnersFailReturnsUnavailable(t *testing.T) {
	quoter := &selectiveFallbackQuoter{
		failOn: map[string]error{
			"partner-slow":      &partner.Error{Partner: "partner-slow", Status: 503, Reason: "partner replied 503"},
			"partner-flaky":     &partner.Error{Partner: "partner-flaky", Status: 503, Reason: "partner replied 503"},
			"partner-degrading": &partner.Error{Partner: "partner-degrading", Status: 503, Reason: "partner replied 503"},
		},
	}
	_, err := NewService(threePartners, quoter, WithFallback()).Quote(context.Background(), "corretora-a", validRequest())
	var unavailable *UnavailableError
	if !errors.As(err, &unavailable) {
		t.Fatalf("error %v, want UnavailableError", err)
	}
	if len(unavailable.Missing) != 3 {
		t.Fatalf("missing %d partners, want 3", len(unavailable.Missing))
	}
}

func TestFallbackOffKeepsAllOrNothing(t *testing.T) {
	quoter := &fakeQuoter{premiums: defaultPremiums(), failOn: "partner-flaky"}
	_, err := NewService(threePartners, quoter).Quote(context.Background(), "corretora-a", validRequest())
	if err == nil {
		t.Fatal("fallback off must keep the base error")
	}
	var unavailable *UnavailableError
	if errors.As(err, &unavailable) {
		t.Fatal("fallback off must not return UnavailableError")
	}
}

func TestFallbackCompleteResponseOmitsDegraded(t *testing.T) {
	quoter := &fakeQuoter{premiums: defaultPremiums()}
	response, err := NewService(threePartners, quoter, WithFallback()).Quote(context.Background(), "corretora-a", validRequest())
	if err != nil {
		t.Fatalf("Quote: %v", err)
	}
	if response.Degraded != nil {
		t.Fatalf("complete response carried degraded: %+v", response.Degraded)
	}
	if len(response.Quotes) != 3 {
		t.Fatalf("%d quotes, want 3", len(response.Quotes))
	}
}

func TestMissingReasonUsesCircuitOpenSentinel(t *testing.T) {
	wrapped := &partner.Error{Partner: "partner-flaky", Reason: "circuit open", Err: partner.ErrCircuitOpen}
	if got := missingReason(context.Background(), wrapped); got != reasonCircuitOpen {
		t.Fatalf("wrapped sentinel mapped to %q, want circuit_open", got)
	}

	sameText := &partner.Error{Partner: "partner-flaky", Reason: "circuit open", Err: errors.New("circuit open")}
	if got := missingReason(context.Background(), sameText); got != reasonUpstreamError {
		t.Fatalf("same Reason text with a different Err mapped to %q, want upstream_error", got)
	}
}

func TestFallbackHandlerCanceledClientIsNotReportedAsDegraded(t *testing.T) {
	quoter := &selectiveFallbackQuoter{
		failOn:  map[string]error{"partner-slow": context.Canceled},
		premium: defaultPremiums(),
	}
	req := httptest.NewRequest(http.MethodPost, "/quotes", strings.NewReader(validBody))
	req.Header.Set(TenantHeader, "corretora-a")
	ctx, cancel := context.WithCancel(req.Context())
	cancel()
	response := httptest.NewRecorder()
	fallbackAPI(quoter).ServeHTTP(response, req.WithContext(ctx))

	if response.Code != http.StatusBadGateway {
		t.Fatalf("status %d, want 502: %s", response.Code, response.Body)
	}
	var raw map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &raw); err != nil {
		t.Fatalf("unreadable body: %v", err)
	}
	if _, ok := raw["degraded"]; ok {
		t.Fatalf("canceled client was reported as degraded: %s", response.Body)
	}
}

func TestFallbackCanceledContextIsNotAPartnerFailure(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	quoter := &selectiveFallbackQuoter{
		failOn:  map[string]error{"partner-slow": context.Canceled},
		premium: defaultPremiums(),
	}
	_, err := NewService(threePartners, quoter, WithFallback()).Quote(ctx, "corretora-a", validRequest())
	if err == nil {
		t.Fatal("canceled context must keep the current error behavior")
	}
	var unavailable *UnavailableError
	if errors.As(err, &unavailable) {
		t.Fatal("canceled context was treated as a partner failure")
	}
}
