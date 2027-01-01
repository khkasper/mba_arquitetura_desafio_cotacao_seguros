package main

import (
	"context"
	"testing"
	"time"

	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/cache"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/partner"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/platform"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/quotation"
)

type wiringBarrierQuoter struct {
	entered chan struct{}
	release chan struct{}
}

func (q *wiringBarrierQuoter) Quote(ctx context.Context, p platform.Partner, _ any) (partner.Quote, error) {
	select {
	case q.entered <- struct{}{}:
	case <-ctx.Done():
		return partner.Quote{}, ctx.Err()
	}
	select {
	case <-q.release:
	case <-ctx.Done():
		return partner.Quote{}, ctx.Err()
	}
	return partner.Quote{
		Partner:         p.Name,
		QuoteID:         p.Name + "-quote",
		PremiumCents:    100,
		Currency:        "BRL",
		ValidForSeconds: 300,
	}, nil
}

func wiringConfig(parallel bool) platform.Config {
	return platform.Config{
		Partners: []platform.Partner{
			{Name: "partner-slow", BaseURL: "http://slow"},
			{Name: "partner-flaky", BaseURL: "http://flaky"},
			{Name: "partner-degrading", BaseURL: "http://degrading"},
		},
		BreakerFailureThreshold: 3,
		BreakerOpenDuration:     10 * time.Second,
		BreakerHalfOpenProbes:   3,
		CacheTTLCeiling:         300 * time.Second,
		ParallelAggregation:     parallel,
	}
}

func wiringRequest() quotation.Request {
	r := quotation.Request{
		Driver:  quotation.Driver{Document: "12345678901", BirthYear: 1988},
		Vehicle: quotation.Vehicle{Plate: "ABC1D23", Model: "Gol 1.0", Year: 2020, ValueCents: 8500000},
	}
	if err := r.Normalize(); err != nil {
		panic(err)
	}
	return r
}

func TestBuildQuotationServiceEnablesParallelOnlyWhenConfigured(t *testing.T) {
	t.Run("true overlaps partner calls", func(t *testing.T) {
		cfg := wiringConfig(true)
		inner := &wiringBarrierQuoter{
			entered: make(chan struct{}, 3),
			release: make(chan struct{}),
		}
		group, err := wireResilienceTelemetry(cfg, inner)
		if err != nil {
			t.Fatalf("wireResilienceTelemetry: %v", err)
		}
		store := cache.NewMemory(time.Now)
		service := buildQuotationService(cfg, group, store)

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		done := make(chan error, 1)
		go func() {
			_, err := service.Quote(ctx, "corretora-a", wiringRequest())
			done <- err
		}()

		for i := 0; i < 3; i++ {
			select {
			case <-inner.entered:
			case <-ctx.Done():
				t.Fatal("deadline hit before all three partners were entered; WithParallel was not enabled")
			}
		}
		close(inner.release)
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("Quote: %v", err)
			}
		case <-ctx.Done():
			t.Fatal("deadline hit waiting for the parallel quote to finish")
		}
		if ctx.Err() != nil {
			t.Fatal("the safety-net deadline fired")
		}
	})

	t.Run("false keeps the serial path", func(t *testing.T) {
		opts := quotationServiceOptions(wiringConfig(false), func(q quotation.Quoter) quotation.Quoter { return q })
		if len(opts) != 2 {
			t.Fatalf("serial wiring passed %d options, want cache and fallback only", len(opts))
		}
		parallelOpts := quotationServiceOptions(wiringConfig(true), func(q quotation.Quoter) quotation.Quoter { return q })
		if len(parallelOpts) != 3 {
			t.Fatalf("parallel wiring passed %d options, want cache, fallback, and WithParallel", len(parallelOpts))
		}

		cfg := wiringConfig(false)
		inner := &wiringSuccessQuoter{}
		group, err := wireResilienceTelemetry(cfg, inner)
		if err != nil {
			t.Fatalf("wireResilienceTelemetry: %v", err)
		}
		service := buildQuotationService(cfg, group, cache.NewMemory(time.Now))
		if _, err := service.Quote(context.Background(), "corretora-a", wiringRequest()); err != nil {
			t.Fatalf("serial Quote: %v", err)
		}
		if inner.calls != 3 {
			t.Fatalf("serial wiring called %d partners, want 3", inner.calls)
		}
	})
}

type wiringSuccessQuoter struct {
	calls int
}

func (q *wiringSuccessQuoter) Quote(_ context.Context, p platform.Partner, _ any) (partner.Quote, error) {
	q.calls++
	return partner.Quote{
		Partner:         p.Name,
		QuoteID:         p.Name + "-quote",
		PremiumCents:    100,
		Currency:        "BRL",
		ValidForSeconds: 300,
	}, nil
}

func TestLoadStartupConfigRejectsInvalidParallelAggregation(t *testing.T) {
	_, err := loadStartupConfig(func(key string) string {
		if key == "PARALLEL_AGGREGATION" {
			return "maybe"
		}
		return ""
	})
	if err == nil {
		t.Fatal("invalid PARALLEL_AGGREGATION was accepted")
	}
}
