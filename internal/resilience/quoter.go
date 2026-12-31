package resilience

import (
	"context"
	"net/http/httptrace"
	"sync"

	"go.opentelemetry.io/otel/trace"

	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/partner"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/platform"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/quotation"
)

// ErrCircuitOpen is returned when a partner call is short-circuited. It is
// wrapped by *partner.Error so the base handler still responds 502 and names
// the partner.
var ErrCircuitOpen = partner.ErrCircuitOpen

// Group holds one breaker per partner and wraps a quotation.Quoter.
type Group struct {
	mu       sync.Mutex
	cfg      Config
	next     quotation.Quoter
	breakers map[string]*Breaker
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

func (g *Group) partnerNames() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	names := make([]string, 0, len(g.breakers))
	for name := range g.breakers {
		names = append(names, name)
	}
	return names
}

// RecordedBreakerState returns the stored state for partner, or closed when
// the partner has no breaker yet.
func (g *Group) RecordedBreakerState(partnerName string) string {
	breaker := g.Breaker(partnerName)
	if breaker == nil {
		return string(StateClosed)
	}
	return string(breaker.RecordedState())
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
	if !quoteSpanStarted(ctx) {
		var span trace.Span
		ctx, span = startQuoteSpan(ctx, p.Name)
		defer span.End()
		setQuoteAttr(ctx, attrCacheResult("skipped"))
	}

	breaker := g.breakerFor(p.Name)

	adm := breaker.admit(ctx)
	setQuoteAttr(ctx, attrBreakerState(breaker.RecordedState()), attrShortCircuited(!adm.allowed))
	if !adm.allowed {
		RecordPartnerRequest(p.Name, "rejected")
		setQuoteAttr(ctx, attrPartnerOutcome("rejected"))
		return partner.Quote{}, &partner.Error{
			Partner: p.Name,
			Reason:  "circuit open",
			Err:     ErrCircuitOpen,
		}
	}

	var sentOnce sync.Once
	traced := httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		WroteHeaders: func() {
			sentOnce.Do(func() { breaker.markSent(adm) })
		},
	})

	var once sync.Once
	release := func(kind outcomeKind) {
		once.Do(func() { breaker.record(traced, adm, kind) })
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			release(outcomeFailure)
			RecordPartnerRequest(p.Name, "error")
			setQuoteAttr(traced, attrPartnerOutcome("error"))
			panic(recovered)
		}
		kind := classifyOutcome(ctx, err)
		release(kind)
		outcome := partnerOutcome(ctx, err)
		RecordPartnerRequest(p.Name, outcome)
		setQuoteAttr(traced, attrPartnerOutcome(outcome))
	}()

	return g.next.Quote(traced, p, request)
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

func partnerOutcome(ctx context.Context, err error) string {
	return string(partner.Classify(ctx, err))
}
