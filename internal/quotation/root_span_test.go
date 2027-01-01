package quotation

import (
	"context"
	"errors"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func installRootTracer(t *testing.T) *tracetest.SpanRecorder {
	t.Helper()
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	prev := otel.GetTracerProvider()
	otel.SetTracerProvider(provider)
	t.Cleanup(func() {
		otel.SetTracerProvider(prev)
		_ = provider.Shutdown(context.Background())
	})
	return recorder
}

func endedRoot(t *testing.T, recorder *tracetest.SpanRecorder, name string) sdktrace.ReadOnlySpan {
	t.Helper()
	for _, span := range recorder.Ended() {
		if span.Name() == name {
			return span
		}
	}
	t.Fatalf("span %q missing", name)
	return nil
}

func spanHasAttr(span sdktrace.ReadOnlySpan, key string) (attribute.Value, bool) {
	for _, attr := range span.Attributes() {
		if string(attr.Key) == key {
			return attr.Value, true
		}
	}
	return attribute.Value{}, false
}

func TestRootCacheSkippedWhenTenantContainsColon(t *testing.T) {
	recorder := installRootTracer(t)
	svc := NewService(threePartners, &fakeQuoter{premiums: defaultPremiums()}, WithCache(func(q Quoter) Quoter {
		return q
	}))

	ctx, span := otel.Tracer("test").Start(context.Background(), "POST /quotes")
	if _, err := svc.Quote(ctx, "corretora:a", validRequest()); err != nil {
		t.Fatalf("Quote: %v", err)
	}
	span.End()

	root := endedRoot(t, recorder, "POST /quotes")
	got, ok := spanHasAttr(root, "cache.skipped")
	if !ok {
		t.Fatal("cache.skipped missing")
	}
	if !got.AsBool() {
		t.Fatal("cache.skipped=false, want true for a tenant containing ':'")
	}
}

func TestCanceledRequestOmitsQuotationOutcomeOnRootSpan(t *testing.T) {
	recorder := installRootTracer(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	quoter := &selectiveFallbackQuoter{
		failOn:  map[string]error{"partner-slow": context.Canceled},
		premium: defaultPremiums(),
	}
	svc := NewService(threePartners, quoter, WithFallback())

	ctx, span := otel.Tracer("test").Start(ctx, "POST /quotes")
	_, err := svc.Quote(ctx, "corretora-a", validRequest())
	span.End()
	if err == nil {
		t.Fatal("canceled Quote succeeded")
	}
	var unavailable *UnavailableError
	if errors.As(err, &unavailable) {
		t.Fatal("canceled request was treated as refused")
	}

	root := endedRoot(t, recorder, "POST /quotes")
	if _, ok := spanHasAttr(root, "quotation.outcome"); ok {
		t.Fatal("quotation.outcome must be absent on a canceled request")
	}
}
