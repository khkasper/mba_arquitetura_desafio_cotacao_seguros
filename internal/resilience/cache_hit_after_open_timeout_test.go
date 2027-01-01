package resilience

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/cache"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/platform"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/quotation"
)

func partnerReqWithPlate(tenant, plate string) quotation.PartnerRequest {
	risk := sampleRisk()
	risk.Vehicle.Plate = plate
	if err := risk.Normalize(); err != nil {
		panic(err)
	}
	return quotation.PartnerRequest{Broker: tenant, Request: risk}
}

func TestCacheHitAfterOpenTimeoutDoesNotConsumeHalfOpenProbe(t *testing.T) {
	reader, _ := installTelemetry(t)
	clock := &fakeClock{now: time.Unix(0, 0)}
	store := cache.NewMemory(clock.Now)
	stub := &stubQuoter{quote: liveQuote()}
	group := wiredGroup([]platform.Partner{{Name: "partner-slow"}}, stub, testConfig(clock))
	if err := BindBreakerState(group); err != nil {
		t.Fatalf("BindBreakerState: %v", err)
	}
	cached := cachedQuoter(t, store, group, clock, 300*time.Second)
	p := platform.Partner{Name: "partner-slow"}
	breaker := group.Breaker("partner-slow")

	cachedReq := partnerReqWithPlate("corretora-a", "AAA1A11")
	if _, err := cached.Quote(context.Background(), p, cachedReq); err != nil {
		t.Fatalf("seed cache: %v", err)
	}
	if stub.hitCount("partner-slow") != 1 {
		t.Fatalf("seed hits %d, want 1", stub.hitCount("partner-slow"))
	}

	stub.mu.Lock()
	stub.err = failErr("partner-slow")
	stub.mu.Unlock()
	for i, plate := range []string{"BBB2B22", "CCC3C33", "DDD4D44"} {
		if _, err := cached.Quote(context.Background(), p, partnerReqWithPlate("corretora-a", plate)); err == nil {
			t.Fatalf("failure %d succeeded", i+1)
		}
	}
	if got := breaker.RecordedState(); got != StateOpen {
		t.Fatalf("recorded state %q, want %q", got, StateOpen)
	}
	if got := gaugeValueFor(t, collectMetrics(t, reader), "partner-slow"); got != 2 {
		t.Fatalf("open gauge %d, want 2", got)
	}

	clock.Advance(10 * time.Second)
	if got := breaker.State(); got != StateHalfOpen {
		t.Fatalf("effective state after timeout %q, want %q", got, StateHalfOpen)
	}
	if got := breaker.RecordedState(); got != StateOpen {
		t.Fatalf("recorded state after timeout %q, want %q", got, StateOpen)
	}

	hitsBefore := stub.hitCount("partner-slow")
	hit, err := cached.Quote(context.Background(), p, cachedReq)
	if err != nil {
		t.Fatalf("cache hit after OpenTimeout: %v", err)
	}
	if hit.Source != "cache" {
		t.Fatalf("source %q, want cache", hit.Source)
	}
	if stub.hitCount("partner-slow") != hitsBefore {
		t.Fatalf("cache hit called the partner: hits %d -> %d", hitsBefore, stub.hitCount("partner-slow"))
	}
	if got := breaker.inFlightProbes(); got != 0 {
		t.Fatalf("cache hit consumed a probe: in-flight %d, want 0", got)
	}
	if got := breaker.RecordedState(); got != StateOpen {
		t.Fatalf("recorded state after cache hit %q, want %q", got, StateOpen)
	}
	if got := gaugeValueFor(t, collectMetrics(t, reader), "partner-slow"); got != 2 {
		t.Fatalf("gauge after cache hit %d, want 2 (still recorded open)", got)
	}

	block := make(chan struct{})
	entered := make(chan struct{}, 3)
	stub.mu.Lock()
	stub.err = nil
	stub.block = block
	stub.entered = entered
	stub.mu.Unlock()

	var done sync.WaitGroup
	done.Add(3)
	missPlates := []string{"EEE5E55", "FFF6F66", "GGG7G77"}
	for _, plate := range missPlates {
		plate := plate
		go func() {
			defer done.Done()
			_, _ = cached.Quote(context.Background(), p, partnerReqWithPlate("corretora-a", plate))
		}()
	}
	for i := 0; i < 3; i++ {
		select {
		case <-entered:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for half-open probe admissions")
		}
	}
	if stub.hitCount("partner-slow") != hitsBefore+3 {
		t.Fatalf("admitted probes %d, want %d", stub.hitCount("partner-slow")-hitsBefore, 3)
	}
	if got := breaker.inFlightProbes(); got != 3 {
		t.Fatalf("in-flight probes %d, want HalfOpenMaxProbes=3", got)
	}
	if got := breaker.RecordedState(); got != StateHalfOpen {
		t.Fatalf("recorded state after first admission %q, want %q", got, StateHalfOpen)
	}
	if got := gaugeValueFor(t, collectMetrics(t, reader), "partner-slow"); got != 1 {
		t.Fatalf("gauge after first admission %d, want 1 half_open", got)
	}

	_, err = cached.Quote(context.Background(), p, partnerReqWithPlate("corretora-a", "HHH8H88"))
	if !errors.Is(err, ErrCircuitOpen) {
		t.Fatalf("fourth miss error %v, want circuit open", err)
	}
	if stub.hitCount("partner-slow") != hitsBefore+3 {
		t.Fatal("half-open admitted more than HalfOpenMaxProbes after the cache hit")
	}

	close(block)
	done.Wait()
}
