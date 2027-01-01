package resilience

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/cache"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/partner"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/platform"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/quotation"
)

// countingBreaker records every call that reaches the circuit-breaker Group.
type countingBreaker struct {
	next quotation.Quoter
	mu   sync.Mutex
	n    int
}

func (c *countingBreaker) Quote(ctx context.Context, p platform.Partner, request any) (partner.Quote, error) {
	c.mu.Lock()
	c.n++
	c.mu.Unlock()
	return c.next.Quote(ctx, p, request)
}

func (c *countingBreaker) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.n
}

func TestCacheHitNeverReachesTheBreaker(t *testing.T) {
	reader, _ := installTelemetry(t)
	clock := &fakeClock{now: time.Unix(0, 0)}
	store := cache.NewMemory(clock.Now)
	stub := &stubQuoter{quote: liveQuote()}
	group := wiredGroup([]platform.Partner{{Name: "partner-slow"}}, stub, testConfig(clock))
	if err := BindBreakerState(group); err != nil {
		t.Fatalf("BindBreakerState: %v", err)
	}
	breakerCalls := &countingBreaker{next: group}
	cached := cachedQuoter(t, store, breakerCalls, clock, 300*time.Second)
	p := platform.Partner{Name: "partner-slow"}
	breaker := group.Breaker("partner-slow")
	cachedReq := partnerReqWithPlate("corretora-a", "AAA1A11")

	if _, err := cached.Quote(context.Background(), p, cachedReq); err != nil {
		t.Fatalf("seed cache: %v", err)
	}
	if breakerCalls.count() != 1 {
		t.Fatalf("seed admissions %d, want 1", breakerCalls.count())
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
		t.Fatalf("recorded state %q, want open", got)
	}
	if got := gaugeValueFor(t, collectMetrics(t, reader), "partner-slow"); got != 2 {
		t.Fatalf("open gauge %d, want 2", got)
	}

	admissionsBeforeHit := breakerCalls.count()
	hitsBefore := stub.hitCount("partner-slow")
	hit, err := cached.Quote(context.Background(), p, cachedReq)
	if err != nil {
		t.Fatalf("cache hit while open: %v", err)
	}
	if hit.Source != "cache" {
		t.Fatalf("source %q, want cache", hit.Source)
	}
	if breakerCalls.count() != admissionsBeforeHit {
		t.Fatalf("cache hit while open reached the breaker: admissions %d -> %d", admissionsBeforeHit, breakerCalls.count())
	}
	if stub.hitCount("partner-slow") != hitsBefore {
		t.Fatal("cache hit while open called the partner")
	}
	if got := breaker.RecordedState(); got != StateOpen {
		t.Fatalf("recorded state after open hit %q, want open", got)
	}
	if got := gaugeValueFor(t, collectMetrics(t, reader), "partner-slow"); got != 2 {
		t.Fatalf("gauge after open hit %d, want 2", got)
	}

	clock.Advance(10 * time.Second)
	if got := breaker.State(); got != StateHalfOpen {
		t.Fatalf("effective state after timeout %q, want half_open", got)
	}
	if got := breaker.RecordedState(); got != StateOpen {
		t.Fatalf("recorded state after timeout %q, want open", got)
	}

	admissionsBeforeTimeoutHit := breakerCalls.count()
	hit, err = cached.Quote(context.Background(), p, cachedReq)
	if err != nil {
		t.Fatalf("cache hit after OpenTimeout: %v", err)
	}
	if hit.Source != "cache" {
		t.Fatalf("source %q, want cache", hit.Source)
	}
	if breakerCalls.count() != admissionsBeforeTimeoutHit {
		t.Fatalf("cache hit after OpenTimeout reached the breaker: admissions %d -> %d", admissionsBeforeTimeoutHit, breakerCalls.count())
	}
	if got := breaker.inFlightProbes(); got != 0 {
		t.Fatalf("cache hit after OpenTimeout consumed a probe: %d", got)
	}
	if got := breaker.RecordedState(); got != StateOpen {
		t.Fatalf("recorded state after timeout hit %q, want open", got)
	}
	if got := gaugeValueFor(t, collectMetrics(t, reader), "partner-slow"); got != 2 {
		t.Fatalf("gauge after timeout hit %d, want 2", got)
	}
}
