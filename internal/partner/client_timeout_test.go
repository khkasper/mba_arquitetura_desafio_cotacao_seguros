package partner

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"testing"
	"time"
)

func TestNewClientDefaultTimeoutIsTwoPointFiveSeconds(t *testing.T) {
	client := NewClient()
	if client.http.Timeout != 2500*time.Millisecond {
		t.Fatalf("default Timeout %s, want 2.5s", client.http.Timeout)
	}
}

func TestNewClientWithTimeoutSetsTheHTTPClientTimeout(t *testing.T) {
	want := 750 * time.Millisecond
	client := NewClient(WithTimeout(want))
	if client.http.Timeout != want {
		t.Fatalf("Timeout %s, want %s", client.http.Timeout, want)
	}
}

func TestNewClientWithTimeoutIgnoresNonPositiveValues(t *testing.T) {
	for _, d := range []time.Duration{0, -time.Second} {
		client := NewClient(WithTimeout(d))
		if client.http.Timeout != defaultTimeout {
			t.Fatalf("WithTimeout(%s): Timeout %s, want default %s", d, client.http.Timeout, defaultTimeout)
		}
	}
}

func TestQuoteTransportTimeoutIsANetTimeout(t *testing.T) {
	p, closeServer := testPartner(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(200 * time.Millisecond)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"quote_id":"q-1","premium_cents":1,"currency":"BRL","coverage_cents":1,"valid_for_seconds":300}`))
	}))
	defer closeServer()

	_, err := NewClient(WithTimeout(50*time.Millisecond)).Quote(context.Background(), p, map[string]string{})
	assertPartnerTimeout(t, err, p.Name)

	var urlErr *url.Error
	if !errors.As(err, &urlErr) {
		t.Fatalf("transport timeout %v is not a *url.Error", err)
	}
}

func TestQuoteBodyReadTimeoutIsANetTimeout(t *testing.T) {
	p, closeServer := testPartner(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		time.Sleep(200 * time.Millisecond)
		_, _ = w.Write([]byte(`{"quote_id":"q-1","premium_cents":1,"currency":"BRL","coverage_cents":1,"valid_for_seconds":300}`))
	}))
	defer closeServer()

	_, err := NewClient(WithTimeout(50*time.Millisecond)).Quote(context.Background(), p, map[string]string{})
	assertPartnerTimeout(t, err, p.Name)

	var failure *Error
	if !errors.As(err, &failure) {
		t.Fatalf("error %v is not a *partner.Error", err)
	}
	want := fmt.Sprintf("partner %s: unreadable response: %s", p.Name, failure.Err)
	if failure.Error() != want {
		t.Fatalf("Error() %q, want %q", failure.Error(), want)
	}

	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		t.Fatalf("body-read timeout %v unexpectedly unwraps to *url.Error", err)
	}
}

func TestPartnerErrorStringIsUnchangedWhenWrapping(t *testing.T) {
	failure := &Error{Partner: "partner-flaky", Status: http.StatusServiceUnavailable, Reason: "partner replied 503"}
	if got, want := failure.Error(), "partner partner-flaky: partner replied 503"; got != want {
		t.Fatalf("Error() %q, want %q", got, want)
	}

	inner := errors.New("connection refused")
	wrapped := &Error{Partner: "partner-slow", Reason: inner.Error(), Err: inner}
	if got, want := wrapped.Error(), "partner partner-slow: connection refused"; got != want {
		t.Fatalf("Error() %q, want %q", got, want)
	}
	if !errors.Is(wrapped, inner) {
		t.Fatal("Unwrap did not expose the original error")
	}
}

func assertPartnerTimeout(t *testing.T, err error, partnerName string) {
	t.Helper()
	if err == nil {
		t.Fatal("timed-out partner call was treated as success")
	}

	var failure *Error
	if !errors.As(err, &failure) {
		t.Fatalf("error %v is not a *partner.Error", err)
	}
	if failure.Partner != partnerName {
		t.Fatalf("partner %q, want %q", failure.Partner, partnerName)
	}
	if failure.Error() != fmt.Sprintf("partner %s: %s", failure.Partner, failure.Reason) {
		t.Fatalf("Error() %q does not match the original format", failure.Error())
	}

	var netErr net.Error
	if !errors.As(err, &netErr) {
		t.Fatalf("error %v does not unwrap to net.Error", err)
	}
	if !netErr.Timeout() {
		t.Fatalf("net.Error Timeout()=false for %v", err)
	}
}
