package quotation

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/partner"
)

func installResponseMetrics(t *testing.T) *sdkmetric.ManualReader {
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

func responseCount(t *testing.T, reader *sdkmetric.ManualReader, outcome string) int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect: %v", err)
	}
	for _, scope := range rm.ScopeMetrics {
		for _, metric := range scope.Metrics {
			if metric.Name != "quotation.responses" {
				continue
			}
			sum, ok := metric.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("quotation.responses data %T", metric.Data)
			}
			for _, point := range sum.DataPoints {
				if attr, ok := point.Attributes.Value(attribute.Key("outcome")); ok && attr.AsString() == outcome {
					return point.Value
				}
			}
		}
	}
	return 0
}

func TestDegradedCounterOnPartial200AndRefused503(t *testing.T) {
	reader := installResponseMetrics(t)

	partial := &selectiveFallbackQuoter{
		failOn:  map[string]error{"partner-flaky": &partner.Error{Partner: "partner-flaky", Status: 503, Reason: "partner replied 503"}},
		premium: map[string]int64{"partner-slow": 180000, "partner-degrading": 120000},
	}
	response := postQuotes(fallbackAPI(partial), "corretora-a", validBody)
	if response.Code != http.StatusOK {
		t.Fatalf("partial status %d, want 200: %s", response.Code, response.Body)
	}
	if got := responseCount(t, reader, "partial"); got != 1 {
		t.Fatalf("partial count %d, want 1", got)
	}
	if got := responseCount(t, reader, "complete"); got != 0 {
		t.Fatalf("complete count %d, want 0", got)
	}

	refused := &selectiveFallbackQuoter{
		failOn: map[string]error{
			"partner-slow":      &partner.Error{Partner: "partner-slow", Reason: "down"},
			"partner-flaky":     &partner.Error{Partner: "partner-flaky", Reason: "down"},
			"partner-degrading": &partner.Error{Partner: "partner-degrading", Reason: "down"},
		},
	}
	response = postQuotes(fallbackAPI(refused), "corretora-a", validBody)
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("refused status %d, want 503: %s", response.Code, response.Body)
	}
	if got := responseCount(t, reader, "refused"); got != 1 {
		t.Fatalf("refused count %d, want 1", got)
	}
}

func TestCanceledClientKeeps502AndIsNotADegradedOrCompleteResponse(t *testing.T) {
	reader := installResponseMetrics(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	quoter := &selectiveFallbackQuoter{
		failOn:  map[string]error{"partner-slow": context.Canceled},
		premium: defaultPremiums(),
	}
	handler := fallbackAPI(quoter)
	response := postQuotesWithContext(handler, ctx, "corretora-a", validBody)
	if response.Code != http.StatusBadGateway {
		t.Fatalf("status %d, want 502: %s", response.Code, response.Body)
	}
	if got := responseCount(t, reader, "complete"); got != 0 {
		t.Fatalf("complete count %d, want 0", got)
	}
	if got := responseCount(t, reader, "partial"); got != 0 {
		t.Fatalf("partial count %d, want 0", got)
	}
	if got := responseCount(t, reader, "refused"); got != 0 {
		t.Fatalf("refused count %d, want 0", got)
	}
}

func postQuotesWithContext(h http.Handler, ctx context.Context, tenant, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/quotes", strings.NewReader(body)).WithContext(ctx)
	if tenant != "" {
		req.Header.Set(TenantHeader, tenant)
	}
	response := httptest.NewRecorder()
	h.ServeHTTP(response, req)
	return response
}
