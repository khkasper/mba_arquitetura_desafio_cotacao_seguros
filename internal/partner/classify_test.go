package partner

import (
	"context"
	"errors"
	"net"
	"net/http"
	"testing"
	"time"
)

func TestQuoteTimeoutOnSilentServerIsClassifiedTimeout(t *testing.T) {
	release := make(chan struct{})
	p, closeServer := testPartner(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer closeServer()
	defer close(release)

	_, err := NewClient(WithTimeout(50*time.Millisecond)).Quote(context.Background(), p, map[string]string{})
	if err == nil {
		t.Fatal("timed-out partner call was treated as success")
	}

	var failure *Error
	if !errors.As(err, &failure) {
		t.Fatalf("error %v is not a *partner.Error", err)
	}
	if failure.Partner != p.Name {
		t.Fatalf("partner %q, want %q", failure.Partner, p.Name)
	}

	var netErr net.Error
	if !errors.As(err, &netErr) || !netErr.Timeout() {
		t.Fatalf("error %v is not a timeout net.Error", err)
	}
	if got := Classify(context.Background(), err); got != OutcomeTimeout {
		t.Fatalf("Classify=%q, want %q", got, OutcomeTimeout)
	}
}

func TestQuoteCanceledBeforeTimeoutIsClassifiedCanceled(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	p, closeServer := testPartner(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		close(started)
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer closeServer()
	defer close(release)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	errCh := make(chan error, 1)
	go func() {
		_, err := NewClient(WithTimeout(2*time.Second)).Quote(ctx, p, map[string]string{})
		errCh <- err
	}()

	<-started
	cancel()
	err := <-errCh
	if err == nil {
		t.Fatal("canceled partner call was treated as success")
	}
	if got := Classify(ctx, err); got != OutcomeCanceled {
		t.Fatalf("Classify=%q, want %q", got, OutcomeCanceled)
	}
}

func TestQuoteHTTP5xxKeepsTheExistingErrorMessage(t *testing.T) {
	p, closeServer := testPartner(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"error":"partner unavailable"}`, http.StatusServiceUnavailable)
	}))
	defer closeServer()

	_, err := NewClient().Quote(context.Background(), p, map[string]string{})
	if err == nil {
		t.Fatal("a 503 from the partner was treated as success")
	}
	if got, want := err.Error(), "partner partner-flaky: partner replied 503"; got != want {
		t.Fatalf("Error() %q, want %q", got, want)
	}
	if got := Classify(context.Background(), err); got != OutcomeError {
		t.Fatalf("Classify=%q, want %q", got, OutcomeError)
	}
}

func TestClassifySuccessIgnoresADoneParentContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := Classify(ctx, nil); got != OutcomeSuccess {
		t.Fatalf("Classify=%q, want %q", got, OutcomeSuccess)
	}
}
