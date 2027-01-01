package quotation

import (
	"context"
	"testing"

	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/partner"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/platform"
)

// timeoutThenLateCancel fails the first partner with a client timeout and
// cancels the client context inside the last partner call, before that call
// returns. The calls are serial, so the order is fixed without any sleep.
type timeoutThenLateCancel struct {
	cancel context.CancelFunc
	calls  []string
}

// stubTimeoutError is a net.Error whose Timeout reports true, like the error
// returned by http.Client when its Timeout expires.
type stubTimeoutError struct{}

func (stubTimeoutError) Error() string   { return "partner call timed out" }
func (stubTimeoutError) Timeout() bool   { return true }
func (stubTimeoutError) Temporary() bool { return true }

func (q *timeoutThenLateCancel) Quote(ctx context.Context, p platform.Partner, _ any) (partner.Quote, error) {
	q.calls = append(q.calls, p.Name)
	if p.Name == "partner-slow" {
		if ctx.Err() != nil {
			return partner.Quote{}, ctx.Err()
		}
		return partner.Quote{}, &partner.Error{Partner: p.Name, Reason: "partner call timed out", Err: stubTimeoutError{}}
	}
	if p.Name == "partner-degrading" {
		q.cancel()
	}
	return partner.Quote{
		Partner:         p.Name,
		QuoteID:         p.Name + "-quote",
		PremiumCents:    defaultPremiums()[p.Name],
		Currency:        "BRL",
		ValidForSeconds: 300,
	}, nil
}

// TestSerialFallbackKeepsTimeoutReasonWhenClientCancelsAfterTheLastCall pins the
// per-call snapshot: the first partner timed out while the client context was
// still live, so its missing reason stays "timeout" even though the client
// cancels before the last partner call returns. If the reason or the context
// state were read again during aggregation, the canceled context would turn the
// reason into upstream_error or abort the quote.
func TestSerialFallbackKeepsTimeoutReasonWhenClientCancelsAfterTheLastCall(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	quoter := &timeoutThenLateCancel{cancel: cancel}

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
	if response.Degraded == nil || len(response.Degraded.MissingPartners) != 1 {
		t.Fatalf("degraded block missing: %+v", response.Degraded)
	}
	missing := response.Degraded.MissingPartners[0]
	if missing.Partner != "partner-slow" || missing.Reason != reasonTimeout {
		t.Fatalf("missing %+v, want partner-slow/timeout", missing)
	}
}
