package resilience

import (
	"context"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"

	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/platform"
)

// callbackCountingProvider counts RegisterCallback calls on every meter it
// hands out, so a test can assert how many callbacks were registered.
type callbackCountingProvider struct {
	metric.MeterProvider
	mu    sync.Mutex
	count int
}

func (p *callbackCountingProvider) Meter(name string, opts ...metric.MeterOption) metric.Meter {
	return &callbackCountingMeter{Meter: p.MeterProvider.Meter(name, opts...), provider: p}
}

func (p *callbackCountingProvider) callbacks() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.count
}

type callbackCountingMeter struct {
	metric.Meter
	provider *callbackCountingProvider
}

func (m *callbackCountingMeter) RegisterCallback(f metric.Callback, instruments ...metric.Observable) (metric.Registration, error) {
	m.provider.mu.Lock()
	m.provider.count++
	m.provider.mu.Unlock()
	return m.Meter.RegisterCallback(f, instruments...)
}

// TestBindBreakerStateRegistersASingleCallback counts the callback
// registrations themselves: binding twice, and binding a second group, on the
// same meter provider registers exactly one circuit_breaker.state callback.
func TestBindBreakerStateRegistersASingleCallback(t *testing.T) {
	sdkProvider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(sdkmetric.NewManualReader()))
	provider := &callbackCountingProvider{MeterProvider: sdkProvider}
	prev := otel.GetMeterProvider()
	otel.SetMeterProvider(provider)
	t.Cleanup(func() {
		otel.SetMeterProvider(prev)
		_ = sdkProvider.Shutdown(context.Background())
	})

	clock := &fakeClock{now: time.Unix(0, 0)}
	partners := []platform.Partner{{Name: "partner-slow"}, {Name: "partner-flaky"}}
	first := wiredGroup(partners, &sendingStub{quote: liveQuote()}, testConfig(clock))
	second := wiredGroup(partners, &sendingStub{quote: liveQuote()}, testConfig(clock))

	for i, group := range []*Group{first, first, second, second} {
		if err := BindBreakerState(group); err != nil {
			t.Fatalf("BindBreakerState call %d: %v", i+1, err)
		}
	}
	if got := provider.callbacks(); got != 1 {
		t.Fatalf("RegisterCallback calls %d, want 1", got)
	}
}
