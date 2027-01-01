package quotation

import (
	"context"
	"sync"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
)

const (
	outcomeComplete = "complete"
	outcomePartial  = "partial"
	outcomeRefused  = "refused"
)

var (
	responsesMu       sync.Mutex
	responsesOnce     sync.Once
	responsesCounter  metric.Int64Counter
	responsesProvider metric.MeterProvider
)

func quotationResponsesCounter() metric.Int64Counter {
	provider := otel.GetMeterProvider()
	responsesMu.Lock()
	defer responsesMu.Unlock()
	if responsesCounter == nil || responsesProvider != provider {
		responsesOnce = sync.Once{}
		responsesProvider = provider
		responsesCounter = nil
	}
	responsesOnce.Do(func() {
		responsesCounter, _ = provider.Meter("quotation-api").Int64Counter("quotation.responses")
	})
	return responsesCounter
}

// RecordQuotationResponse increments quotation_responses_total{outcome}.
// Degraded HTTP 200 responses use outcome=partial (docs/sad.md).
func RecordQuotationResponse(outcome string) {
	quotationResponsesCounter().Add(context.Background(), 1, metric.WithAttributes(
		attribute.String("outcome", outcome),
	))
}

// InitResponseSeries creates quotation_responses_total series at boot.
func InitResponseSeries() {
	ctx := context.Background()
	for _, outcome := range []string{outcomeComplete, outcomePartial, outcomeRefused} {
		quotationResponsesCounter().Add(ctx, 0, metric.WithAttributes(
			attribute.String("outcome", outcome),
		))
	}
}

func annotateRootSpan(ctx context.Context, tenant string, cacheHits, partners, shortCircuits int, cacheSkipped bool, outcome string, refused bool) {
	span := trace.SpanFromContext(ctx)
	cacheResult := "none"
	switch {
	case partners > 0 && cacheHits == partners:
		cacheResult = "all_hit"
	case cacheHits > 0:
		cacheResult = "partial"
	}
	span.SetAttributes(
		attribute.String("cache.result", cacheResult),
		attribute.Int("cache.hits", cacheHits),
		attribute.Bool("cache.skipped", cacheSkipped),
		attribute.Int("circuit_breaker.short_circuited_count", shortCircuits),
	)
	if outcome != "" {
		span.SetAttributes(attribute.String("quotation.outcome", outcome))
	}
	if tenant != "" {
		span.SetAttributes(attribute.String("tenant_id", tenant))
	}
	if refused {
		span.SetStatus(codes.Error, "no partner insurer available")
	}
}
