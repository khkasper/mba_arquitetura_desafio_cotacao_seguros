package main

import (
	"testing"
	"time"

	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/platform"
)

func countPoints(data metricdata.Aggregation) int {
	switch d := data.(type) {
	case metricdata.Sum[int64]:
		return len(d.DataPoints)
	case metricdata.Gauge[int64]:
		return len(d.DataPoints)
	default:
		return -1
	}
}

// TestWireResilienceTelemetryCreatesTheFortyOneBootSeries asserts the total
// number of business series present right after boot, before any request:
// 3 partners x (5 partner outcomes + 2 cache results + 4 breaker transitions)
// = 33, plus 2 cache error operations, 3 quotation outcomes and 3 breaker
// state gauges, for 41 series in total.
func TestWireResilienceTelemetryCreatesTheFortyOneBootSeries(t *testing.T) {
	reader := installBootMetrics(t)
	cfg := platform.Config{
		Partners: []platform.Partner{
			{Name: "partner-slow"},
			{Name: "partner-flaky"},
			{Name: "partner-degrading"},
		},
		BreakerFailureThreshold: 3,
		BreakerOpenDuration:     10 * time.Second,
		BreakerHalfOpenProbes:   3,
	}
	if _, err := wireResilienceTelemetry(cfg, failingPartner{}); err != nil {
		t.Fatalf("wireResilienceTelemetry: %v", err)
	}

	rm := collectBoot(t, reader)
	want := map[string]int{
		"partner.requests":            15,
		"cache.requests":              6,
		"circuit_breaker.transitions": 12,
		"cache.errors":                2,
		"quotation.responses":         3,
		"circuit_breaker.state":       3,
	}
	total := 0
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			n := countPoints(m.Data)
			if n < 0 {
				t.Fatalf("metric %s has unexpected data type %T", m.Name, m.Data)
			}
			if expected, ok := want[m.Name]; !ok {
				t.Errorf("unexpected metric %s with %d series", m.Name, n)
			} else if n != expected {
				t.Errorf("%s has %d series, want %d", m.Name, n, expected)
			}
			total += n
		}
	}
	for name := range want {
		if _, ok := bootMetric(rm, name); !ok {
			t.Errorf("boot metric %s missing", name)
		}
	}
	if total != 41 {
		t.Fatalf("boot series total %d, want 41", total)
	}
}
