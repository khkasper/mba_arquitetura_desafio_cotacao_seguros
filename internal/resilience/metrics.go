package resilience

import (
	"context"
	"sync"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

const meterName = "quotation-api"

var (
	stateBindMu     sync.Mutex
	stateRegisterMu sync.Mutex
	stateGroup      *Group
	stateProvider   metric.MeterProvider
	stateRegistered bool

	instMu                  sync.Mutex
	instOnce                sync.Once
	instProvider            metric.MeterProvider
	partnerRequestsCounter  metric.Int64Counter
	cacheRequestsCounter    metric.Int64Counter
	cacheErrorsCounter      metric.Int64Counter
	breakerTransitionsCount metric.Int64Counter
)

func meter() metric.Meter {
	return otel.Meter(meterName)
}

// instrumentSet is a snapshot of the business counters, copied while instMu is
// held so callers never read the package variables outside the lock.
type instrumentSet struct {
	partnerRequests    metric.Int64Counter
	cacheRequests      metric.Int64Counter
	cacheErrors        metric.Int64Counter
	breakerTransitions metric.Int64Counter
}

func ensureInstruments() instrumentSet {
	provider := otel.GetMeterProvider()
	instMu.Lock()
	defer instMu.Unlock()
	if instProvider != provider {
		instOnce = sync.Once{}
		instProvider = provider
		partnerRequestsCounter = nil
		cacheRequestsCounter = nil
		cacheErrorsCounter = nil
		breakerTransitionsCount = nil
	}
	instOnce.Do(func() {
		m := provider.Meter(meterName)
		partnerRequestsCounter, _ = m.Int64Counter("partner.requests")
		cacheRequestsCounter, _ = m.Int64Counter("cache.requests")
		cacheErrorsCounter, _ = m.Int64Counter("cache.errors")
		breakerTransitionsCount, _ = m.Int64Counter("circuit_breaker.transitions")
	})
	return instrumentSet{
		partnerRequests:    partnerRequestsCounter,
		cacheRequests:      cacheRequestsCounter,
		cacheErrors:        cacheErrorsCounter,
		breakerTransitions: breakerTransitionsCount,
	}
}

// RecordPartnerRequest increments partner_requests_total{partner,outcome}.
func RecordPartnerRequest(partner, outcome string) {
	ensureInstruments().partnerRequests.Add(context.Background(), 1, metric.WithAttributes(
		attribute.String("partner", partner),
		attribute.String("outcome", outcome),
	))
}

// RecordCacheRequest increments cache_requests_total{partner,result}.
func RecordCacheRequest(partner, result string) {
	ensureInstruments().cacheRequests.Add(context.Background(), 1, metric.WithAttributes(
		attribute.String("partner", partner),
		attribute.String("result", result),
	))
}

// RecordCacheError increments cache_errors_total{operation}.
func RecordCacheError(operation string) {
	ensureInstruments().cacheErrors.Add(context.Background(), 1, metric.WithAttributes(
		attribute.String("operation", operation),
	))
}

// RecordBreakerTransition increments circuit_breaker_transitions_total{partner,from,to}.
func RecordBreakerTransition(partner string, from, to State) {
	ensureInstruments().breakerTransitions.Add(context.Background(), 1, metric.WithAttributes(
		attribute.String("partner", partner),
		attribute.String("from", string(from)),
		attribute.String("to", string(to)),
	))
}

func gaugeValue(state State) int64 {
	switch state {
	case StateHalfOpen:
		return 1
	case StateOpen:
		return 2
	default:
		return 0
	}
}

// BindBreakerState registers the circuit_breaker.state observable gauge.
// The callback publishes each breaker's recorded state, not State().
// A second call on the same meter provider updates the group and does not
// register another callback.
func BindBreakerState(group *Group) error {
	stateRegisterMu.Lock()
	defer stateRegisterMu.Unlock()

	stateBindMu.Lock()
	stateGroup = group
	stateBindMu.Unlock()

	provider := otel.GetMeterProvider()
	if stateRegistered && stateProvider == provider {
		return nil
	}

	gauge, err := provider.Meter(meterName).Int64ObservableGauge("circuit_breaker.state")
	if err != nil {
		return err
	}
	_, err = provider.Meter(meterName).RegisterCallback(func(_ context.Context, observer metric.Observer) error {
		stateBindMu.Lock()
		g := stateGroup
		stateBindMu.Unlock()
		if g == nil {
			return nil
		}
		for _, name := range g.partnerNames() {
			breaker := g.Breaker(name)
			if breaker == nil {
				continue
			}
			observer.ObserveInt64(gauge, gaugeValue(breaker.RecordedState()), metric.WithAttributes(
				attribute.String("partner", name),
			))
		}
		return nil
	}, gauge)
	if err != nil {
		return err
	}
	stateProvider = provider
	stateRegistered = true
	return nil
}

// InitSeries creates the frozen business series at boot so they exist before
// the first request (plan #24).
func InitSeries(partners []string) {
	instruments := ensureInstruments()
	outcomes := []string{"success", "error", "timeout", "rejected", "canceled"}
	results := []string{"hit", "miss"}
	operations := []string{"get", "set"}
	transitions := [][2]State{
		{StateClosed, StateOpen},
		{StateOpen, StateHalfOpen},
		{StateHalfOpen, StateClosed},
		{StateHalfOpen, StateOpen},
	}

	ctx := context.Background()
	for _, partner := range partners {
		for _, outcome := range outcomes {
			instruments.partnerRequests.Add(ctx, 0, metric.WithAttributes(
				attribute.String("partner", partner),
				attribute.String("outcome", outcome),
			))
		}
		for _, result := range results {
			instruments.cacheRequests.Add(ctx, 0, metric.WithAttributes(
				attribute.String("partner", partner),
				attribute.String("result", result),
			))
		}
		for _, pair := range transitions {
			instruments.breakerTransitions.Add(ctx, 0, metric.WithAttributes(
				attribute.String("partner", partner),
				attribute.String("from", string(pair[0])),
				attribute.String("to", string(pair[1])),
			))
		}
	}
	for _, operation := range operations {
		instruments.cacheErrors.Add(ctx, 0, metric.WithAttributes(
			attribute.String("operation", operation),
		))
	}
}
