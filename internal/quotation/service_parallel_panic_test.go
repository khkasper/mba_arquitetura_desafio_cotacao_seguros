package quotation

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/partner"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/platform"
)

type panicPartnerQuoter struct {
	finished atomic.Int32
}

func (q *panicPartnerQuoter) Quote(_ context.Context, p platform.Partner, _ any) (partner.Quote, error) {
	defer q.finished.Add(1)
	if p.Name == "partner-flaky" {
		panic("partner-flaky boom")
	}
	return partner.Quote{
		Partner:      p.Name,
		PremiumCents: defaultPremiums()[p.Name],
		Currency:     "BRL",
	}, nil
}

func TestParallelPartnerPanicPropagatesToTheCaller(t *testing.T) {
	quoter := &panicPartnerQuoter{}
	service := NewService(threePartners, quoter, WithParallel())

	defer func() {
		recovered := recover()
		if recovered == nil {
			t.Fatal("parallel partner panic did not propagate to the caller")
		}
		if recovered != "partner-flaky boom" {
			t.Fatalf("panic value %v, want partner-flaky boom", recovered)
		}
		if got := quoter.finished.Load(); got != 3 {
			t.Fatalf("finished partner calls %d, want 3", got)
		}
	}()

	_, _ = service.Quote(context.Background(), "corretora-a", validRequest())
	t.Fatal("Quote returned without propagating the partner panic")
}
