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
	mu       sync.Mutex
	cfg      Config
	next     quotation.Quoter
	breakers map[string]*Breaker
	cache    *cacheConfig
}

func NewGroup(partners []platform.Partner, next quotation.Quoter, cfg Config) *Group {
	breakers := make(map[string]*Breaker, len(partners))
	for _, p := range partners {
		breakers[p.Name] = NewBreaker(p.Name, cfg)
	}
	return &Group{cfg: cfg, next: next, breakers: breakers}
}

func (g *Group) Breaker(partnerName string) *Breaker {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.breakers[partnerName]
}

func (g *Group) breakerFor(name string) *Breaker {
	g.mu.Lock()
	defer g.mu.Unlock()
	if breaker, ok := g.breakers[name]; ok {
		return breaker
	}
	breaker := NewBreaker(name, g.cfg)
	g.breakers[name] = breaker
	return breaker
}

func (g *Group) Quote(ctx context.Context, p platform.Partner, request any) (quote partner.Quote, err error) {
	if cached, hit := g.cachedQuote(ctx, p, request); hit {
		return cached, nil
	}

	breaker := g.breakerFor(p.Name)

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
	defer func() {
		if recovered := recover(); recovered != nil {
			release(outcomeFailure)
			panic(recovered)
		}
		release(classifyOutcome(ctx, err))
	}()

	quote, err = g.next.Quote(ctx, p, request)
	if err == nil {
		g.storeQuote(ctx, p, request, quote)
	}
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
