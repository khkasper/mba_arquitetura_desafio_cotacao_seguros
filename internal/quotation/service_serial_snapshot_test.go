package quotation

import (
	"context"
	"testing"

	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/partner"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/platform"
)

// lateCancelAfterLastPartner fails the first partner, succeeds on the others,
// and cancels the client context only after the last partner call has returned.
type lateCancelAfterLastPartner struct {
	cancel context.CancelFunc
	calls  []string
}

func (q *lateCancelAfterLastPartner) Quote(_ context.Context, p platform.Partner, _ any) (partner.Quote, error) {
	q.calls = append(q.calls, p.Name)
	if p.Name == "partner-slow" {
		return partner.Quote{}, &partner.Error{Partner: p.Name, Status: 503, Reason: "partner replied 503"}
	}
	quote := partner.Quote{
		Partner:         p.Name,
		QuoteID:         p.Name + "-quote",
		PremiumCents:    defaultPremiums()[p.Name],
		Currency:        "BRL",
		ValidForSeconds: 300,
	}
	if p.Name == "partner-degrading" {
		q.cancel()
	}
	return quote, nil
}

func TestSerialFallbackKeepsDegradedResponseWhenCancelHappensAfterTheLastCall(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	quoter := &lateCancelAfterLastPartner{cancel: cancel}

	response, err := NewService(threePartners, quoter, WithFallback()).Quote(ctx, "corretora-a", validRequest())
	if err != nil {
		t.Fatalf("Quote: %v", err)
	}
	if ctx.Err() == nil {
		t.Fatal("the last partner call did not cancel the client context")
	}
	if len(quoter.calls) != 3 {
		t.Fatalf("partner calls %v, want all three serial calls", quoter.calls)
	}
	if len(response.Quotes) != 2 {
		t.Fatalf("%d quotes, want 2", len(response.Quotes))
	}
	if response.Quotes[0].Partner != "partner-flaky" || response.Quotes[1].Partner != "partner-degrading" {
		t.Fatalf("quotes not sorted by premium: %+v", response.Quotes)
	}
	if response.Degraded == nil || len(response.Degraded.MissingPartners) != 1 {
		t.Fatalf("degraded block missing: %+v", response.Degraded)
	}
	missing := response.Degraded.MissingPartners[0]
	if missing.Partner != "partner-slow" || missing.Reason != reasonUpstreamError {
		t.Fatalf("missing %+v, want partner-slow/upstream_error", missing)
	}
}
