package resilience

import (
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/platform"
)

func TestBindBreakerStateRegistersOncePerPartner(t *testing.T) {
	reader, _ := installTelemetry(t)
	clock := &fakeClock{now: time.Unix(0, 0)}
	stub := &sendingStub{quote: liveQuote()}
	group := wiredGroup([]platform.Partner{
		{Name: "partner-slow"},
		{Name: "partner-flaky"},
	}, stub, testConfig(clock))

	if err := BindBreakerState(group); err != nil {
		t.Fatalf("first BindBreakerState: %v", err)
	}
	if err := BindBreakerState(group); err != nil {
		t.Fatalf("second BindBreakerState: %v", err)
	}

	rm := collectMetrics(t, reader)
	metric, ok := metricByName(rm, "circuit_breaker.state")
	if !ok {
		t.Fatal("circuit_breaker.state missing")
	}
	gauge, ok := metric.Data.(metricdata.Gauge[int64])
	if !ok {
		t.Fatalf("circuit_breaker.state data %T, want Gauge[int64]", metric.Data)
	}
	counts := map[string]int{}
	for _, point := range gauge.DataPoints {
		attr, ok := point.Attributes.Value(attribute.Key("partner"))
		if !ok {
			t.Fatal("gauge point missing partner")
		}
		counts[attr.AsString()]++
	}
	for _, partner := range []string{"partner-slow", "partner-flaky"} {
		if counts[partner] != 1 {
			t.Fatalf("observations for %s: %d, want 1", partner, counts[partner])
		}
	}
}
