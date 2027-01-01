package main

import (
	"log"

	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/cache"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/platform"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/quotation"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/resilience"
)

// wireResilienceTelemetry builds the breaker group used by main: OnTransition
// increments circuit_breaker_transitions_total, the recorded-state gauge is
// bound, and the frozen business series are created at 0.
func wireResilienceTelemetry(cfg platform.Config, next quotation.Quoter) (*resilience.Group, error) {
	partnerNames := make([]string, 0, len(cfg.Partners))
	for _, p := range cfg.Partners {
		partnerNames = append(partnerNames, p.Name)
	}
	breakers := resilience.NewGroup(cfg.Partners, next, resilience.Config{
		FailureThreshold:         cfg.BreakerFailureThreshold,
		OpenTimeout:              cfg.BreakerOpenDuration,
		HalfOpenMaxProbes:        cfg.BreakerHalfOpenProbes,
		HalfOpenSuccessThreshold: 1,
		OnTransition: func(partner string, from, to resilience.State) {
			resilience.RecordBreakerTransition(partner, from, to)
		},
	})
	if err := resilience.BindBreakerState(breakers); err != nil {
		return nil, err
	}
	resilience.InitSeries(partnerNames)
	quotation.InitResponseSeries()
	return breakers, nil
}

// quotationServiceOptions enables cache and fallback, and WithParallel only
// when PARALLEL_AGGREGATION is true. NewService itself stays serial by default.
func quotationServiceOptions(cfg platform.Config, wrap func(quotation.Quoter) quotation.Quoter) []quotation.Option {
	opts := []quotation.Option{
		quotation.WithCache(wrap),
		quotation.WithFallback(),
	}
	if cfg.ParallelAggregation {
		opts = append(opts, quotation.WithParallel())
	}
	return opts
}

// buildQuotationService wires the aggregator used by main: cache over the
// breaker group, fallback on, and parallel aggregation only when configured.
func buildQuotationService(cfg platform.Config, quoter quotation.Quoter, store cache.Store) *quotation.Service {
	return quotation.NewService(cfg.Partners, quoter, quotationServiceOptions(cfg, func(q quotation.Quoter) quotation.Quoter {
		cached, err := resilience.NewCachedQuoter(q, store, cfg.CacheTTLCeiling)
		if err != nil {
			log.Fatalf("quotation-api: cache: %v", err)
		}
		return cached
	})...)
}
