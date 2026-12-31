package resilience

import (
	"context"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

const tracerName = "quotation-api"

type quoteSpanKey struct{}

func tracer() trace.Tracer {
	return otel.Tracer(tracerName)
}

func startQuoteSpan(ctx context.Context, partner string) (context.Context, trace.Span) {
	ctx, span := tracer().Start(ctx, "resilience.quote",
		trace.WithSpanKind(trace.SpanKindInternal),
		trace.WithAttributes(attribute.String("partner", partner)),
	)
	return context.WithValue(ctx, quoteSpanKey{}, true), span
}

func quoteSpanStarted(ctx context.Context) bool {
	started, _ := ctx.Value(quoteSpanKey{}).(bool)
	return started
}

func setQuoteAttr(ctx context.Context, attrs ...attribute.KeyValue) {
	trace.SpanFromContext(ctx).SetAttributes(attrs...)
}

func attrBreakerState(state State) attribute.KeyValue {
	return attribute.String("circuit_breaker.state", string(state))
}

func attrShortCircuited(v bool) attribute.KeyValue {
	return attribute.Bool("circuit_breaker.short_circuited", v)
}

func attrCacheResult(result string) attribute.KeyValue {
	return attribute.String("cache.result", result)
}

func attrPartnerOutcome(outcome string) attribute.KeyValue {
	return attribute.String("partner.outcome", outcome)
}
