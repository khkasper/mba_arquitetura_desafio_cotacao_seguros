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
	stateBindMu sync.Mutex
	stateGroup  *Group
)

func meter() metric.Meter {
	return otel.Meter(meterName)
}

func partnerRequestsCounter() metric.Int64Counter {
	c, _ := meter().Int64Counter("partner.requests")
	return c
}

func cacheRequestsCounter() metric.Int64Counter {
	c, _ := meter().Int64Counter("cache.requests")
	return c
}

func cacheErrorsCounter() metric.Int64Counter {
	c, _ := meter().Int64Counter("cache.errors")
	return c
}

func breakerTransitionsCounter() metric.Int64Counter {
	c, _ := meter().Int64Counter("circuit_breaker.transitions")
	return c
}

// RecordPartnerRequest increments partner_requests_total{partner,outcome}.
func RecordPartnerRequest(partner, outcome string) {
	partnerRequestsCounter().Add(context.Background(), 1, metric.WithAttributes(
		attribute.String("partner", partner),
		attribute.String("outcome", outcome),
	))
}

// RecordCacheRequest increments cache_requests_total{partner,result}.
func RecordCacheRequest(partner, result string) {
	cacheRequestsCounter().Add(context.Background(), 1, metric.WithAttributes(
		attribute.String("partner", partner),
		attribute.String("result", result),
	))
}

// RecordCacheError increments cache_errors_total{operation}.
func RecordCacheError(operation string) {
	cacheErrorsCounter().Add(context.Background(), 1, metric.WithAttributes(
		attribute.String("operation", operation),
	))
}

// RecordBreakerTransition increments circuit_breaker_transitions_total{partner,from,to}.
func RecordBreakerTransition(partner string, from, to State) {
	breakerTransitionsCounter().Add(context.Background(), 1, metric.WithAttributes(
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
func BindBreakerState(group *Group) error {
	stateBindMu.Lock()
	stateGroup = group
	stateBindMu.Unlock()

	gauge, err := meter().Int64ObservableGauge("circuit_breaker.state")
	if err != nil {
		return err
	}
	_, err = meter().RegisterCallback(func(_ context.Context, observer metric.Observer) error {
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
	return err
}

// InitSeries creates the frozen business series at boot so they exist before
// the first request (plan #24).
func InitSeries(partners []string) {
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
			partnerRequestsCounter().Add(ctx, 0, metric.WithAttributes(
				attribute.String("partner", partner),
				attribute.String("outcome", outcome),
			))
		}
		for _, result := range results {
			cacheRequestsCounter().Add(ctx, 0, metric.WithAttributes(
				attribute.String("partner", partner),
				attribute.String("result", result),
			))
		}
		for _, pair := range transitions {
			breakerTransitionsCounter().Add(ctx, 0, metric.WithAttributes(
				attribute.String("partner", partner),
				attribute.String("from", string(pair[0])),
				attribute.String("to", string(pair[1])),
			))
		}
	}
	for _, operation := range operations {
		cacheErrorsCounter().Add(ctx, 0, metric.WithAttributes(
			attribute.String("operation", operation),
		))
	}
}
