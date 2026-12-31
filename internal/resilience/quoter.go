package resilience

import (
	"context"
	"errors"
	"sync"

	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/partner"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/platform"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/quotation"
)

// ErrCircuitOpen is returned when a partner call is short-circuited. It is
// wrapped by *partner.Error so the base handler still responds 502 and names
// the partner.
var ErrCircuitOpen = errors.New("circuit open")

// Group holds one breaker per partner and wraps a quotation.Quoter.
type Group struct {
	next     quotation.Quoter
	breakers map[string]*Breaker
}

func NewGroup(partners []platform.Partner, next quotation.Quoter, cfg Config) *Group {
	breakers := make(map[string]*Breaker, len(partners))
	for _, p := range partners {
		breakers[p.Name] = NewBreaker(p.Name, cfg)
	}
	return &Group{next: next, breakers: breakers}
}

func (g *Group) Breaker(partnerName string) *Breaker {
	return g.breakers[partnerName]
}

func (g *Group) Quote(ctx context.Context, p platform.Partner, request any) (partner.Quote, error) {
	breaker := g.breakers[p.Name]
	if breaker == nil {
		return g.next.Quote(ctx, p, request)
	}

	adm := breaker.admit()
	if !adm.allowed {
		return partner.Quote{}, &partner.Error{
			Partner: p.Name,
			Reason:  "circuit open",
			Err:     ErrCircuitOpen,
		}
	}

	var once sync.Once
	release := func(kind outcomeKind) {
		once.Do(func() { breaker.record(adm, kind) })
	}

	quote, err := g.next.Quote(ctx, p, request)
	release(classifyOutcome(ctx, err))
	return quote, err
}

func classifyOutcome(ctx context.Context, err error) outcomeKind {
	switch partner.Classify(ctx, err) {
	case partner.OutcomeSuccess:
		return outcomeSuccess
	case partner.OutcomeCanceled:
		return outcomeCanceled
	default:
		return outcomeFailure
	}
}
