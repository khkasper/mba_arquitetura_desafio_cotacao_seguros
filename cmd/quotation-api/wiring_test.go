package main

import (
	"context"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/partner"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/platform"
)

type failingPartner struct{}

func (failingPartner) Quote(_ context.Context, p platform.Partner, _ any) (partner.Quote, error) {
	return partner.Quote{}, &partner.Error{Partner: p.Name, Status: 503, Reason: "partner replied 503"}
}

func installBootMetrics(t *testing.T) *sdkmetric.ManualReader {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	prev := otel.GetMeterProvider()
	otel.SetMeterProvider(provider)
	t.Cleanup(func() {
		otel.SetMeterProvider(prev)
		_ = provider.Shutdown(context.Background())
	})
	return reader
}

func collectBoot(t *testing.T, reader *sdkmetric.ManualReader) metricdata.ResourceMetrics {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect: %v", err)
	}
	return rm
}

func bootMetric(rm metricdata.ResourceMetrics, name string) (metricdata.Metrics, bool) {
	for _, scope := range rm.ScopeMetrics {
		for _, metric := range scope.Metrics {
			if metric.Name == name {
				return metric, true
			}
		}
	}
	return metricdata.Metrics{}, false
}

func bootCounter(t *testing.T, rm metricdata.ResourceMetrics, name string, want map[string]string) (int64, bool) {
	t.Helper()
	metric, ok := bootMetric(rm, name)
	if !ok {
		return 0, false
	}
	sum, ok := metric.Data.(metricdata.Sum[int64])
	if !ok {
		t.Fatalf("%s data %T, want Sum[int64]", name, metric.Data)
	}
	for _, point := range sum.DataPoints {
		match := true
		for key, value := range want {
			attr, ok := point.Attributes.Value(attribute.Key(key))
			if !ok || attr.AsString() != value {
				match = false
				break
			}
		}
		if match {
			return point.Value, true
		}
	}
	return 0, false
}

func TestWireResilienceTelemetryInitializesBootSeriesAndCountsTransitions(t *testing.T) {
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
	group, err := wireResilienceTelemetry(cfg, failingPartner{})
	if err != nil {
		t.Fatalf("wireResilienceTelemetry: %v", err)
	}

	rm := collectBoot(t, reader)
	bootSeries := []struct {
		name string
		want map[string]string
	}{
		{"partner.requests", map[string]string{"partner": "partner-flaky", "outcome": "rejected"}},
		{"cache.requests", map[string]string{"partner": "partner-slow", "result": "hit"}},
		{"cache.errors", map[string]string{"operation": "get"}},
		{"circuit_breaker.transitions", map[string]string{"partner": "partner-flaky", "from": "closed", "to": "open"}},
		{"quotation.responses", map[string]string{"outcome": "complete"}},
	}
	for _, series := range bootSeries {
		got, ok := bootCounter(t, rm, series.name, series.want)
		if !ok {
			t.Fatalf("boot series %s %v missing", series.name, series.want)
		}
		if got != 0 {
			t.Fatalf("boot series %s %v = %d, want 0", series.name, series.want, got)
		}
	}

	gaugeMetric, ok := bootMetric(rm, "circuit_breaker.state")
	if !ok {
		t.Fatal("boot circuit_breaker.state missing")
	}
	gauge, ok := gaugeMetric.Data.(metricdata.Gauge[int64])
	if !ok {
		t.Fatalf("circuit_breaker.state data %T", gaugeMetric.Data)
	}
	foundGauge := false
	for _, point := range gauge.DataPoints {
		attr, ok := point.Attributes.Value(attribute.Key("partner"))
		if ok && attr.AsString() == "partner-flaky" {
			foundGauge = true
			if point.Value != 0 {
				t.Fatalf("boot gauge %d, want 0", point.Value)
			}
		}
	}
	if !foundGauge {
		t.Fatal("boot circuit_breaker.state{partner=partner-flaky} missing")
	}

	p := platform.Partner{Name: "partner-flaky"}
	for i := 0; i < 3; i++ {
		_, _ = group.Quote(context.Background(), p, nil)
	}
	rm = collectBoot(t, reader)
	got, ok := bootCounter(t, rm, "circuit_breaker.transitions", map[string]string{
		"partner": "partner-flaky", "from": "closed", "to": "open",
	})
	if !ok {
		t.Fatal("transition series missing after breaker opened")
	}
	if got != 1 {
		t.Fatalf("closed->open transitions %d, want 1", got)
	}
}
