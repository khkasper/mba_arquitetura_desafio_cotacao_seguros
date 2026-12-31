package resilience

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/platform"
)

func TestTwoConsecutiveFailuresStayClosedAndTheThirdOpens(t *testing.T) {
	clock := &fakeClock{now: time.Unix(0, 0)}
	stub := &stubQuoter{err: failErr("partner-flaky")}
	group := NewGroup([]platform.Partner{{Name: "partner-flaky"}}, stub, testConfig(clock))
	p := platform.Partner{Name: "partner-flaky"}

	for i := 0; i < 2; i++ {
		if _, err := group.Quote(context.Background(), p, nil); err == nil {
			t.Fatal("expected partner failure")
		}
		if got := group.Breaker("partner-flaky").State(); got != StateClosed {
			t.Fatalf("after %d failures state %q, want %q", i+1, got, StateClosed)
		}
	}
	if stub.hitCount("partner-flaky") != 2 {
		t.Fatalf("hits %d, want 2 after two failures", stub.hitCount("partner-flaky"))
	}

	if _, err := group.Quote(context.Background(), p, nil); err == nil {
		t.Fatal("expected third partner failure")
	}
	if got := group.Breaker("partner-flaky").State(); got != StateOpen {
		t.Fatalf("after 3 failures state %q, want %q", got, StateOpen)
	}

	hits := stub.hitCount("partner-flaky")
	_, err := group.Quote(context.Background(), p, nil)
	if !errors.Is(err, ErrCircuitOpen) {
		t.Fatalf("fourth call error %v, want circuit open", err)
	}
	if stub.hitCount("partner-flaky") != hits {
		t.Fatalf("open breaker called the partner: hits %d -> %d", hits, stub.hitCount("partner-flaky"))
	}
}

func TestSuccessResetsConsecutiveFailureCount(t *testing.T) {
	clock := &fakeClock{now: time.Unix(0, 0)}
	stub := &stubQuoter{err: failErr("partner-flaky")}
	group := NewGroup([]platform.Partner{{Name: "partner-flaky"}}, stub, testConfig(clock))
	p := platform.Partner{Name: "partner-flaky"}

	fail := func() {
		t.Helper()
		stub.mu.Lock()
		stub.err = failErr("partner-flaky")
		stub.mu.Unlock()
		if _, err := group.Quote(context.Background(), p, nil); err == nil {
			t.Fatal("expected partner failure")
		}
	}
	succeed := func() {
		t.Helper()
		stub.mu.Lock()
		stub.err = nil
		stub.mu.Unlock()
		if _, err := group.Quote(context.Background(), p, nil); err != nil {
			t.Fatalf("expected success: %v", err)
		}
	}

	fail()
	fail()
	succeed()
	fail()
	fail()

	if got := group.Breaker("partner-flaky").State(); got != StateClosed {
		t.Fatalf("state %q, want %q after failure, failure, success, failure, failure", got, StateClosed)
	}
	if stub.hitCount("partner-flaky") != 5 {
		t.Fatalf("hits %d, want 5", stub.hitCount("partner-flaky"))
	}
}

func TestOpenBreakerAdmitsAProbeOnlyAtOpenTimeout(t *testing.T) {
	clock := &fakeClock{now: time.Unix(0, 0)}
	stub := &stubQuoter{err: failErr("partner-flaky")}
	group := NewGroup([]platform.Partner{{Name: "partner-flaky"}}, stub, testConfig(clock))
	p := platform.Partner{Name: "partner-flaky"}

	for i := 0; i < 3; i++ {
		_, _ = group.Quote(context.Background(), p, nil)
	}
	if got := group.Breaker("partner-flaky").State(); got != StateOpen {
		t.Fatalf("state %q, want %q", got, StateOpen)
	}

	clock.Advance(10*time.Second - time.Nanosecond)
	hits := stub.hitCount("partner-flaky")
	_, err := group.Quote(context.Background(), p, nil)
	if !errors.Is(err, ErrCircuitOpen) {
		t.Fatalf("call at OpenTimeout-1ns error %v, want circuit open", err)
	}
	if stub.hitCount("partner-flaky") != hits {
		t.Fatalf("call at OpenTimeout-1ns reached the partner: hits %d -> %d", hits, stub.hitCount("partner-flaky"))
	}
	if got := group.Breaker("partner-flaky").State(); got != StateOpen {
		t.Fatalf("state at OpenTimeout-1ns %q, want %q", got, StateOpen)
	}

	clock.Advance(time.Nanosecond)
	stub.mu.Lock()
	stub.err = nil
	stub.mu.Unlock()
	if _, err := group.Quote(context.Background(), p, nil); err != nil {
		t.Fatalf("probe at OpenTimeout: %v", err)
	}
	if stub.hitCount("partner-flaky") != hits+1 {
		t.Fatalf("probe at OpenTimeout hits %d, want %d", stub.hitCount("partner-flaky"), hits+1)
	}
	if got := group.Breaker("partner-flaky").State(); got != StateClosed {
		t.Fatalf("state after successful probe %q, want %q", got, StateClosed)
	}
}
