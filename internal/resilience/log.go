package resilience

import (
	"context"
	"log/slog"

	"go.opentelemetry.io/otel/trace"
)

// logBreakerTransition writes the SAD breaker_transition record. slog is used
// only in this package (docs/sad.md). Fields carry the partner name and
// counters; they never include request content.
func logBreakerTransition(ctx context.Context, partner string, from, to State, callsSent, halfOpenProbes int64) {
	attrs := []any{
		"partner", partner,
		"from", string(from),
		"to", string(to),
		"calls_sent", callsSent,
		"half_open_probes", halfOpenProbes,
	}
	if ctx != nil {
		sc := trace.SpanFromContext(ctx).SpanContext()
		if sc.IsValid() {
			attrs = append(attrs, "trace_id", sc.TraceID().String(), "span_id", sc.SpanID().String())
		}
	}
	slog.Info("breaker_transition", attrs...)
}
