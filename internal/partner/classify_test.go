package partner

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"testing"
	"time"
)

func TestClassifyPartnerCallOutcomes(t *testing.T) {
	cases := []struct {
		name string
		run  func(t *testing.T) (context.Context, error)
		want Outcome
	}{
		{
			name: "transport timeout",
			run: func(t *testing.T) (context.Context, error) {
				t.Helper()
				release := make(chan struct{})
				p, closeServer := testPartner(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
					select {
					case <-r.Context().Done():
					case <-release:
					}
				}))
				t.Cleanup(closeServer)
				t.Cleanup(func() { close(release) })

				ctx := context.Background()
				_, err := NewClient(WithTimeout(50*time.Millisecond)).Quote(ctx, p, map[string]string{})
				if err == nil {
					t.Fatal("timed-out partner call was treated as success")
				}
				var failure *Error
				if !errors.As(err, &failure) || failure.Partner != p.Name {
					t.Fatalf("error %v does not name partner %q", err, p.Name)
				}
				var netErr net.Error
				if !errors.As(err, &netErr) || !netErr.Timeout() {
					t.Fatalf("error %v is not a timeout net.Error", err)
				}
				return ctx, err
			},
			want: OutcomeTimeout,
		},
		{
			name: "body-read timeout",
			run: func(t *testing.T) (context.Context, error) {
				t.Helper()
				release := make(chan struct{})
				p, closeServer := testPartner(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusOK)
					if flusher, ok := w.(http.Flusher); ok {
						flusher.Flush()
					}
					<-release
				}))
				t.Cleanup(closeServer)
				t.Cleanup(func() { close(release) })

				ctx := context.Background()
				_, err := NewClient(WithTimeout(50*time.Millisecond)).Quote(ctx, p, map[string]string{})
				if err == nil {
					t.Fatal("body-read timeout was treated as success")
				}
				var netErr net.Error
				if !errors.As(err, &netErr) || !netErr.Timeout() {
					t.Fatalf("error %v is not a timeout net.Error", err)
				}
				var urlErr *url.Error
				if errors.As(err, &urlErr) {
					t.Fatalf("body-read timeout %v unexpectedly unwraps to *url.Error", err)
				}
				if got := Classify(ctx, err); got != OutcomeTimeout {
					t.Fatalf("Classify=%q, want %q for body-read timeout %v", got, OutcomeTimeout, err)
				}
				return ctx, err
			},
			want: OutcomeTimeout,
		},
		{
			name: "client canceled before timeout",
			run: func(t *testing.T) (context.Context, error) {
				t.Helper()
				started := make(chan struct{})
				release := make(chan struct{})
				p, closeServer := testPartner(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
					close(started)
					select {
					case <-r.Context().Done():
					case <-release:
					}
				}))
				t.Cleanup(closeServer)
				t.Cleanup(func() { close(release) })

				ctx, cancel := context.WithCancel(context.Background())
				t.Cleanup(cancel)

				errCh := make(chan error, 1)
				go func() {
					_, err := NewClient(WithTimeout(2*time.Second)).Quote(ctx, p, map[string]string{})
					errCh <- err
				}()

				select {
				case <-started:
				case <-t.Context().Done():
					t.Fatal("timed out waiting for the partner request to start")
				case <-time.After(2 * time.Second):
					t.Fatal("timed out waiting for the partner request to start")
				}
				cancel()
				var err error
				select {
				case err = <-errCh:
				case <-t.Context().Done():
					t.Fatal("timed out waiting for the canceled partner call to return")
				case <-time.After(5 * time.Second):
					t.Fatal("timed out waiting for the canceled partner call to return")
				}
				if err == nil {
					t.Fatal("canceled partner call was treated as success")
				}
				return ctx, err
			},
			want: OutcomeCanceled,
		},
		{
			name: "parent deadline already expired",
			run: func(t *testing.T) (context.Context, error) {
				t.Helper()
				p, closeServer := testPartner(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
					<-r.Context().Done()
				}))
				t.Cleanup(closeServer)

				ctx, cancel := context.WithDeadline(context.Background(), time.Unix(1, 0))
				t.Cleanup(cancel)

				_, err := NewClient(WithTimeout(2*time.Second)).Quote(ctx, p, map[string]string{})
				if err == nil {
					t.Fatal("expired parent deadline was treated as success")
				}
				return ctx, err
			},
			want: OutcomeCanceled,
		},
		{
			name: "generic error with done parent context",
			run: func(t *testing.T) (context.Context, error) {
				t.Helper()
				ctx, cancel := context.WithCancel(context.Background())
				cancel()
				err := &Error{Partner: "partner-flaky", Status: http.StatusServiceUnavailable, Reason: "partner replied 503"}
				return ctx, err
			},
			want: OutcomeCanceled,
		},
		{
			name: "http 5xx",
			run: func(t *testing.T) (context.Context, error) {
				t.Helper()
				p, closeServer := testPartner(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					http.Error(w, `{"error":"partner unavailable"}`, http.StatusServiceUnavailable)
				}))
				t.Cleanup(closeServer)

				ctx := context.Background()
				_, err := NewClient().Quote(ctx, p, map[string]string{})
				if err == nil {
					t.Fatal("a 503 from the partner was treated as success")
				}
				if got, want := err.Error(), "partner partner-flaky: partner replied 503"; got != want {
					t.Fatalf("Error() %q, want %q", got, want)
				}
				return ctx, err
			},
			want: OutcomeError,
		},
		{
			name: "success ignores a done parent context",
			run: func(t *testing.T) (context.Context, error) {
				t.Helper()
				ctx, cancel := context.WithCancel(context.Background())
				cancel()
				return ctx, nil
			},
			want: OutcomeSuccess,
		},
		{
			name: "typed-nil partner error",
			run: func(t *testing.T) (context.Context, error) {
				t.Helper()
				var failure *Error
				return context.Background(), failure
			},
			want: OutcomeError,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, err := tc.run(t)
			if got := Classify(ctx, err); got != tc.want {
				t.Fatalf("Classify=%q, want %q (err=%v)", got, tc.want, err)
			}
		})
	}
}
