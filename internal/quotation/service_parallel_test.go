package quotation

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/partner"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/platform"
)

// parallelSafeQuoter is a concurrent-safe stand-in for partner calls. The
// serial fakeQuoter in service_test.go is left unchanged and is not used here.
type parallelSafeQuoter struct {
	mu       sync.Mutex
	premiums map[string]int64
	failOn   map[string]error
	calls    []string
}

func (q *parallelSafeQuoter) Quote(ctx context.Context, p platform.Partner, _ any) (partner.Quote, error) {
	if err := ctx.Err(); err != nil {
		return partner.Quote{}, err
	}
	q.mu.Lock()
	q.calls = append(q.calls, p.Name)
	fail := q.failOn[p.Name]
	premium := q.premiums[p.Name]
	q.mu.Unlock()
	if fail != nil {
		return partner.Quote{}, fail
	}
	return partner.Quote{
		Partner:         p.Name,
		QuoteID:         p.Name + "-quote",
		PremiumCents:    premium,
		Currency:        "BRL",
		ValidForSeconds: 300,
	}, nil
}

func (q *parallelSafeQuoter) callCount() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.calls)
}

type overlapBarrierQuoter struct {
	entered  chan struct{}
	release  chan struct{}
	premiums map[string]int64
}

func (q *overlapBarrierQuoter) Quote(ctx context.Context, p platform.Partner, _ any) (partner.Quote, error) {
	select {
	case q.entered <- struct{}{}:
	case <-ctx.Done():
		return partner.Quote{}, ctx.Err()
	}
	select {
	case <-q.release:
	case <-ctx.Done():
		return partner.Quote{}, ctx.Err()
	}
	return partner.Quote{
		Partner:      p.Name,
		PremiumCents: q.premiums[p.Name],
		Currency:     "BRL",
	}, nil
}

func TestParallelQuoteOverlapsTheThreePartnerCalls(t *testing.T) {
	quoter := &overlapBarrierQuoter{
		entered:  make(chan struct{}, 3),
		release:  make(chan struct{}),
		premiums: defaultPremiums(),
	}
	service := NewService(threePartners, quoter, WithParallel())

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	done := make(chan error, 1)
	go func() {
		_, err := service.Quote(ctx, "corretora-a", validRequest())
		done <- err
	}()

	for i := 0; i < 3; i++ {
		select {
		case <-quoter.entered:
		case <-ctx.Done():
			t.Fatal("deadline hit before all three partners were entered; the calls did not overlap")
		}
	}
	close(quoter.release)

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Quote: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("deadline hit waiting for the parallel quote to finish")
	}
	if ctx.Err() != nil {
		t.Fatal("the safety-net deadline fired; overlap must complete without it")
	}
}

func TestParallelOrderedResultEqualsTheSerialResult(t *testing.T) {
	serialQuoter := &parallelSafeQuoter{premiums: defaultPremiums()}
	parallelQuoter := &parallelSafeQuoter{premiums: defaultPremiums()}

	serial, err := NewService(threePartners, serialQuoter, WithFallback()).Quote(context.Background(), "corretora-a", validRequest())
	if err != nil {
		t.Fatalf("serial Quote: %v", err)
	}
	parallel, err := NewService(threePartners, parallelQuoter, WithFallback(), WithParallel()).Quote(context.Background(), "corretora-a", validRequest())
	if err != nil {
		t.Fatalf("parallel Quote: %v", err)
	}

	if serial.TenantID != parallel.TenantID {
		t.Fatalf("tenant_id serial %q parallel %q", serial.TenantID, parallel.TenantID)
	}
	if !reflect.DeepEqual(serial.Quotes, parallel.Quotes) {
		t.Fatalf("quotes serial %+v parallel %+v", serial.Quotes, parallel.Quotes)
	}
	if serial.Degraded != nil || parallel.Degraded != nil {
		t.Fatalf("complete responses carried degraded: serial %+v parallel %+v", serial.Degraded, parallel.Degraded)
	}
	if len(parallel.Quotes) != 3 {
		t.Fatalf("%d quotes, want 3", len(parallel.Quotes))
	}
	for i := 1; i < len(parallel.Quotes); i++ {
		if parallel.Quotes[i-1].PremiumCents > parallel.Quotes[i].PremiumCents {
			t.Fatalf("parallel quotes not sorted by premium_cents: %+v", parallel.Quotes)
		}
	}
}

func TestParallelOnePartnerFailureAppliesTheSameFallback(t *testing.T) {
	fail := map[string]error{
		"partner-flaky": &partner.Error{Partner: "partner-flaky", Status: 503, Reason: "partner replied 503"},
	}
	premiums := map[string]int64{"partner-slow": 180000, "partner-degrading": 120000}

	serial, err := NewService(threePartners, &parallelSafeQuoter{failOn: fail, premiums: premiums}, WithFallback()).
		Quote(context.Background(), "corretora-a", validRequest())
	if err != nil {
		t.Fatalf("serial Quote: %v", err)
	}
	parallel, err := NewService(threePartners, &parallelSafeQuoter{failOn: fail, premiums: premiums}, WithFallback(), WithParallel()).
		Quote(context.Background(), "corretora-a", validRequest())
	if err != nil {
		t.Fatalf("parallel Quote: %v", err)
	}

	if !reflect.DeepEqual(serial.Quotes, parallel.Quotes) {
		t.Fatalf("quotes serial %+v parallel %+v", serial.Quotes, parallel.Quotes)
	}
	if parallel.Degraded == nil || len(parallel.Degraded.MissingPartners) != 1 {
		t.Fatalf("degraded block missing: %+v", parallel.Degraded)
	}
	missing := parallel.Degraded.MissingPartners[0]
	if missing.Partner != "partner-flaky" || missing.Reason != reasonUpstreamError {
		t.Fatalf("missing %+v, want partner-flaky/upstream_error", missing)
	}
	if !reflect.DeepEqual(serial.Degraded, parallel.Degraded) {
		t.Fatalf("degraded serial %+v parallel %+v", serial.Degraded, parallel.Degraded)
	}
}

func TestParallelAllPartnersFailReturnsTheSame503BodyAsSerial(t *testing.T) {
	fail := map[string]error{
		"partner-slow":      &partner.Error{Partner: "partner-slow", Reason: "timeout", Err: timeoutError{}},
		"partner-flaky":     &partner.Error{Partner: "partner-flaky", Reason: "circuit open", Err: partner.ErrCircuitOpen},
		"partner-degrading": &partner.Error{Partner: "partner-degrading", Status: 503, Reason: "partner replied 503"},
	}

	serialAPI := NewAPI(NewService(threePartners, &parallelSafeQuoter{failOn: fail}, WithFallback()), []string{"corretora-a"}).Routes()
	parallelAPI := NewAPI(NewService(threePartners, &parallelSafeQuoter{failOn: fail}, WithFallback(), WithParallel()), []string{"corretora-a"}).Routes()

	serial := postQuotes(serialAPI, "corretora-a", validBody)
	parallel := postQuotes(parallelAPI, "corretora-a", validBody)
	if serial.Code != http.StatusServiceUnavailable {
		t.Fatalf("serial status %d, want 503: %s", serial.Code, serial.Body)
	}
	if parallel.Code != http.StatusServiceUnavailable {
		t.Fatalf("parallel status %d, want 503: %s", parallel.Code, parallel.Body)
	}

	var serialBody, parallelBody map[string]any
	if err := json.Unmarshal(serial.Body.Bytes(), &serialBody); err != nil {
		t.Fatalf("serial body: %v", err)
	}
	if err := json.Unmarshal(parallel.Body.Bytes(), &parallelBody); err != nil {
		t.Fatalf("parallel body: %v", err)
	}
	if !reflect.DeepEqual(serialBody, parallelBody) {
		t.Fatalf("503 body serial %#v parallel %#v", serialBody, parallelBody)
	}

	want := map[string]any{
		"error": "no partner insurer available",
		"degraded": map[string]any{
			"missing_partners": []any{
				map[string]any{"partner": "partner-slow", "reason": "timeout"},
				map[string]any{"partner": "partner-flaky", "reason": "circuit_open"},
				map[string]any{"partner": "partner-degrading", "reason": "upstream_error"},
			},
		},
	}
	if !reflect.DeepEqual(parallelBody, want) {
		t.Fatalf("parallel 503 body %#v, want %#v", parallelBody, want)
	}
}

func TestParallelCanceledClientKeeps502AndRecordsNoOutcome(t *testing.T) {
	reader := installResponseMetrics(t)
	recorder := installRootTracer(t)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	quoter := &parallelSafeQuoter{
		failOn:   map[string]error{"partner-slow": context.Canceled},
		premiums: defaultPremiums(),
	}
	handler := NewAPI(NewService(threePartners, quoter, WithFallback(), WithParallel()), []string{"corretora-a"}).Routes()

	spanCtx, span := otel.Tracer("test").Start(ctx, "POST /quotes")
	response := postQuotesWithContext(handler, spanCtx, "corretora-a", validBody)
	span.End()

	if response.Code != http.StatusBadGateway {
		t.Fatalf("status %d, want 502: %s", response.Code, response.Body)
	}
	var raw map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &raw); err != nil {
		t.Fatalf("unreadable body: %v", err)
	}
	if _, ok := raw["degraded"]; ok {
		t.Fatalf("canceled client was reported as degraded: %s", response.Body)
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

	root := endedRoot(t, recorder, "POST /quotes")
	if _, ok := spanHasAttr(root, "quotation.outcome"); ok {
		t.Fatal("quotation.outcome must be absent on a canceled parallel request")
	}
}

func TestParallelCanceledContextIsNotAPartnerFailure(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	quoter := &parallelSafeQuoter{
		failOn:   map[string]error{"partner-slow": context.Canceled},
		premiums: defaultPremiums(),
	}
	_, err := NewService(threePartners, quoter, WithFallback(), WithParallel()).Quote(ctx, "corretora-a", validRequest())
	if err == nil {
		t.Fatal("canceled context must keep the current error behavior")
	}
	var unavailable *UnavailableError
	if errors.As(err, &unavailable) {
		t.Fatal("canceled context was treated as a partner failure")
	}
}

func TestParallelFallbackOffStillCallsEveryPartnerThenReturnsTheBaseError(t *testing.T) {
	quoter := &parallelSafeQuoter{
		premiums: defaultPremiums(),
		failOn:   map[string]error{"partner-flaky": &partner.Error{Partner: "partner-flaky", Status: 503, Reason: "partner answered 503"}},
	}
	_, err := NewService(threePartners, quoter, WithParallel()).Quote(context.Background(), "corretora-a", validRequest())
	if err == nil {
		t.Fatal("fallback off must keep the base error")
	}
	var failure *partner.Error
	if !errors.As(err, &failure) || failure.Partner != "partner-flaky" {
		t.Fatalf("error %v does not identify the partner that failed", err)
	}
	if quoter.callCount() != 3 {
		t.Fatalf("parallel fallback-off called %d partners, want 3", quoter.callCount())
	}
}

func TestParallelRecordsQuotationResponseOncePerRequest(t *testing.T) {
	reader := installResponseMetrics(t)
	quoter := &parallelSafeQuoter{premiums: defaultPremiums()}
	handler := NewAPI(NewService(threePartners, quoter, WithFallback(), WithParallel()), []string{"corretora-a"}).Routes()

	response := postQuotes(handler, "corretora-a", validBody)
	if response.Code != http.StatusOK {
		t.Fatalf("status %d, want 200: %s", response.Code, response.Body)
	}
	if got := responseCount(t, reader, "complete"); got != 1 {
		t.Fatalf("complete count %d, want 1", got)
	}
	if got := responseCount(t, reader, "partial"); got != 0 {
		t.Fatalf("partial count %d, want 0", got)
	}
}

type spanBarrierQuoter struct {
	entered chan struct{}
	release chan struct{}
}

func (q *spanBarrierQuoter) Quote(ctx context.Context, p platform.Partner, _ any) (partner.Quote, error) {
	_, span := otel.Tracer("quotation-api").Start(ctx, "resilience.quote")
	defer span.End()

	select {
	case q.entered <- struct{}{}:
	case <-ctx.Done():
		return partner.Quote{}, ctx.Err()
	}
	select {
	case <-q.release:
	case <-ctx.Done():
		return partner.Quote{}, ctx.Err()
	}
	return partner.Quote{Partner: p.Name, PremiumCents: defaultPremiums()[p.Name], Currency: "BRL"}, nil
}

func TestParallelPartnerSpansOverlapUnderTheRootSpan(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	prev := otel.GetTracerProvider()
	otel.SetTracerProvider(provider)
	t.Cleanup(func() {
		otel.SetTracerProvider(prev)
		_ = provider.Shutdown(context.Background())
	})

	quoter := &spanBarrierQuoter{
		entered: make(chan struct{}, 3),
		release: make(chan struct{}),
	}
	service := NewService(threePartners, quoter, WithParallel())

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ctx, root := otel.Tracer("test").Start(ctx, "POST /quotes")

	done := make(chan error, 1)
	go func() {
		_, err := service.Quote(ctx, "corretora-a", validRequest())
		done <- err
	}()

	for i := 0; i < 3; i++ {
		select {
		case <-quoter.entered:
		case <-ctx.Done():
			t.Fatal("deadline hit before all three partner spans were entered")
		}
	}
	close(quoter.release)

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Quote: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("deadline hit waiting for the parallel quote to finish")
	}
	root.End()
	if ctx.Err() != nil {
		t.Fatal("the safety-net deadline fired")
	}

	var partnerSpans []sdktrace.ReadOnlySpan
	var rootSpan sdktrace.ReadOnlySpan
	for _, span := range recorder.Ended() {
		switch span.Name() {
		case "POST /quotes":
			rootSpan = span
		case "resilience.quote":
			partnerSpans = append(partnerSpans, span)
		}
	}
	if rootSpan == nil {
		t.Fatal("root span missing")
	}
	if len(partnerSpans) != 3 {
		t.Fatalf("%d resilience.quote spans, want 3", len(partnerSpans))
	}
	for _, span := range partnerSpans {
		if span.Parent().SpanID() != rootSpan.SpanContext().SpanID() {
			t.Fatalf("partner span parent %s, want root %s", span.Parent().SpanID(), rootSpan.SpanContext().SpanID())
		}
	}
	if !spansOverlap(partnerSpans[0], partnerSpans[1]) || !spansOverlap(partnerSpans[0], partnerSpans[2]) || !spansOverlap(partnerSpans[1], partnerSpans[2]) {
		t.Fatal("partner spans did not overlap in the trace")
	}
}

func spansOverlap(a, b sdktrace.ReadOnlySpan) bool {
	return a.StartTime().Before(b.EndTime()) && b.StartTime().Before(a.EndTime())
}
