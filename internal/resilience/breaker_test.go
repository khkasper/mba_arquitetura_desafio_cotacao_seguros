package resilience

import (
	"context"
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/partner"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/platform"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

type stubQuoter struct {
	mu      sync.Mutex
	hits    map[string]int
	err     error
	block   chan struct{}
	entered chan struct{}
	quote   partner.Quote
}

func (s *stubQuoter) Quote(_ context.Context, p platform.Partner, _ any) (partner.Quote, error) {
	s.mu.Lock()
	if s.hits == nil {
		s.hits = map[string]int{}
	}
	s.hits[p.Name]++
	block := s.block
	entered := s.entered
	err := s.err
	quote := s.quote
	s.mu.Unlock()
	if entered != nil {
		entered <- struct{}{}
	}
	if block != nil {
		<-block
	}
	if err != nil {
		return partner.Quote{}, err
	}
	if quote.Partner == "" {
		quote.Partner = p.Name
	}
	return quote, nil
}

func (s *stubQuoter) hitCount(name string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hits[name]
}

func testConfig(clock *fakeClock) Config {
	return Config{
		FailureThreshold:         3,
		OpenTimeout:              10 * time.Second,
		HalfOpenMaxProbes:        3,
		HalfOpenSuccessThreshold: 1,
		Now:                      clock.Now,
	}
}

func failErr(name string) error {
	return &partner.Error{Partner: name, Status: 503, Reason: "partner replied 503"}
}

func TestBreakerOpensAfterThreeConsecutiveFailures(t *testing.T) {
	clock := &fakeClock{now: time.Unix(0, 0)}
	stub := &stubQuoter{err: failErr("partner-flaky")}
	group := NewGroup([]platform.Partner{{Name: "partner-flaky"}}, stub, testConfig(clock))
	p := platform.Partner{Name: "partner-flaky"}

	for i := 0; i < 3; i++ {
		if _, err := group.Quote(context.Background(), p, nil); err == nil {
			t.Fatal("expected partner failure")
		}
	}
	if got := group.Breaker("partner-flaky").State(); got != StateOpen {
		t.Fatalf("state %q, want %q", got, StateOpen)
	}
}

func TestCanceledOutcomeIsNotCounted(t *testing.T) {
	clock := &fakeClock{now: time.Unix(0, 0)}
	stub := &stubQuoter{err: failErr("partner-flaky")}
	group := NewGroup([]platform.Partner{{Name: "partner-flaky"}}, stub, testConfig(clock))
	p := platform.Partner{Name: "partner-flaky"}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for i := 0; i < 3; i++ {
		if _, err := group.Quote(ctx, p, nil); err == nil {
			t.Fatal("expected canceled call to return the partner error")
		}
	}
	if got := group.Breaker("partner-flaky").State(); got != StateClosed {
		t.Fatalf("state %q, want %q after canceled failures", got, StateClosed)
	}
}

func TestOpenBreakerDoesNotCallThePartner(t *testing.T) {
	clock := &fakeClock{now: time.Unix(0, 0)}
	stub := &stubQuoter{err: failErr("partner-flaky")}
	group := NewGroup([]platform.Partner{{Name: "partner-flaky"}}, stub, testConfig(clock))
	p := platform.Partner{Name: "partner-flaky"}

	for i := 0; i < 3; i++ {
		_, _ = group.Quote(context.Background(), p, nil)
	}
	hits := stub.hitCount("partner-flaky")
	_, err := group.Quote(context.Background(), p, nil)
	if !errors.Is(err, ErrCircuitOpen) {
		t.Fatalf("error %v is not ErrCircuitOpen", err)
	}
	var failure *partner.Error
	if !errors.As(err, &failure) || failure.Partner != "partner-flaky" {
		t.Fatalf("open error %v does not name the partner", err)
	}
	if stub.hitCount("partner-flaky") != hits {
		t.Fatalf("open breaker called the partner: hits %d -> %d", hits, stub.hitCount("partner-flaky"))
	}
}

func TestBreakerScopeIsIsolatedPerPartner(t *testing.T) {
	clock := &fakeClock{now: time.Unix(0, 0)}
	stub := &stubQuoter{err: failErr("partner-flaky")}
	partners := []platform.Partner{{Name: "partner-flaky"}, {Name: "partner-slow"}}
	group := NewGroup(partners, stub, testConfig(clock))

	for i := 0; i < 3; i++ {
		_, _ = group.Quote(context.Background(), partners[0], nil)
	}
	if group.Breaker("partner-flaky").State() != StateOpen {
		t.Fatal("partner-flaky breaker did not open")
	}
	if group.Breaker("partner-slow").State() != StateClosed {
		t.Fatal("partner-slow breaker opened because partner-flaky failed")
	}

	stub.mu.Lock()
	stub.err = nil
	stub.mu.Unlock()
	if _, err := group.Quote(context.Background(), partners[1], nil); err != nil {
		t.Fatalf("partner-slow call failed: %v", err)
	}
}

func TestHalfOpenAdmitsAtMostThreeConcurrentProbes(t *testing.T) {
	clock := &fakeClock{now: time.Unix(0, 0)}
	block := make(chan struct{})
	stub := &stubQuoter{err: failErr("partner-flaky")}
	group := NewGroup([]platform.Partner{{Name: "partner-flaky"}}, stub, testConfig(clock))
	p := platform.Partner{Name: "partner-flaky"}

	for i := 0; i < 3; i++ {
		_, _ = group.Quote(context.Background(), p, nil)
	}
	clock.Advance(10 * time.Second)

	entered := make(chan struct{}, 3)
	stub.mu.Lock()
	stub.err = nil
	stub.block = block
	stub.entered = entered
	stub.mu.Unlock()

	var done sync.WaitGroup
	done.Add(3)
	for i := 0; i < 3; i++ {
		go func() {
			defer done.Done()
			_, _ = group.Quote(context.Background(), p, nil)
		}()
	}
	for i := 0; i < 3; i++ {
		select {
		case <-entered:
		case <-t.Context().Done():
			t.Fatal("timed out waiting for half-open probes")
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for half-open probes")
		}
	}
	if stub.hitCount("partner-flaky") != 6 {
		t.Fatalf("half-open probes in flight: hits %d, want 6", stub.hitCount("partner-flaky"))
	}

	_, err := group.Quote(context.Background(), p, nil)
	if !errors.Is(err, ErrCircuitOpen) {
		t.Fatalf("fourth half-open call error %v, want circuit open", err)
	}
	if stub.hitCount("partner-flaky") != 6 {
		t.Fatal("half-open admitted more than 3 probes")
	}
	close(block)
	done.Wait()
}

func TestFirstSuccessfulProbeClosesTheBreaker(t *testing.T) {
	clock := &fakeClock{now: time.Unix(0, 0)}
	stub := &stubQuoter{err: failErr("partner-flaky")}
	group := NewGroup([]platform.Partner{{Name: "partner-flaky"}}, stub, testConfig(clock))
	p := platform.Partner{Name: "partner-flaky"}

	for i := 0; i < 3; i++ {
		_, _ = group.Quote(context.Background(), p, nil)
	}
	clock.Advance(10 * time.Second)
	stub.mu.Lock()
	stub.err = nil
	stub.mu.Unlock()

	if _, err := group.Quote(context.Background(), p, nil); err != nil {
		t.Fatalf("successful probe: %v", err)
	}
	if got := group.Breaker("partner-flaky").State(); got != StateClosed {
		t.Fatalf("state %q, want %q", got, StateClosed)
	}
}

func TestFailedProbeReopensTheBreaker(t *testing.T) {
	clock := &fakeClock{now: time.Unix(0, 0)}
	stub := &stubQuoter{err: failErr("partner-flaky")}
	group := NewGroup([]platform.Partner{{Name: "partner-flaky"}}, stub, testConfig(clock))
	p := platform.Partner{Name: "partner-flaky"}

	for i := 0; i < 3; i++ {
		_, _ = group.Quote(context.Background(), p, nil)
	}
	clock.Advance(10 * time.Second)
	if _, err := group.Quote(context.Background(), p, nil); err == nil {
		t.Fatal("failed probe was treated as success")
	}
	if got := group.Breaker("partner-flaky").State(); got != StateOpen {
		t.Fatalf("state %q, want %q", got, StateOpen)
	}
}

func TestStaleGenerationProbeResultIsIgnored(t *testing.T) {
	clock := &fakeClock{now: time.Unix(0, 0)}
	block := make(chan struct{})
	stub := &stubQuoter{err: failErr("partner-flaky")}
	group := NewGroup([]platform.Partner{{Name: "partner-flaky"}}, stub, testConfig(clock))
	p := platform.Partner{Name: "partner-flaky"}

	for i := 0; i < 3; i++ {
		_, _ = group.Quote(context.Background(), p, nil)
	}
	clock.Advance(10 * time.Second)

	entered := make(chan struct{}, 1)
	stub.mu.Lock()
	stub.err = nil
	stub.block = block
	stub.entered = entered
	stub.mu.Unlock()

	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = group.Quote(context.Background(), p, nil)
	}()
	select {
	case <-entered:
	case <-t.Context().Done():
		t.Fatal("timed out waiting for the stale probe to start")
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for the stale probe to start")
	}

	stub.mu.Lock()
	stub.block = nil
	stub.err = failErr("partner-flaky")
	stub.mu.Unlock()
	if _, err := group.Quote(context.Background(), p, nil); err == nil {
		t.Fatal("second probe should fail and reopen")
	}
	if group.Breaker("partner-flaky").State() != StateOpen {
		t.Fatal("failed probe did not reopen the breaker")
	}

	close(block)
	select {
	case <-done:
	case <-t.Context().Done():
		t.Fatal("timed out waiting for the stale probe to finish")
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for the stale probe to finish")
	}
	if got := group.Breaker("partner-flaky").State(); got != StateOpen {
		t.Fatalf("stale probe success changed state to %q", got)
	}
}

func TestTimeoutCountsAsBreakerFailure(t *testing.T) {
	clock := &fakeClock{now: time.Unix(0, 0)}
	stub := &stubQuoter{err: timeoutError{}}
	group := NewGroup([]platform.Partner{{Name: "partner-flaky"}}, stub, testConfig(clock))
	p := platform.Partner{Name: "partner-flaky"}

	for i := 0; i < 3; i++ {
		_, err := group.Quote(context.Background(), p, nil)
		if partner.Classify(context.Background(), err) != partner.OutcomeTimeout {
			t.Fatalf("Classify=%q, want timeout for %v", partner.Classify(context.Background(), err), err)
		}
	}
	if got := group.Breaker("partner-flaky").State(); got != StateOpen {
		t.Fatalf("state %q, want %q after three timeouts", got, StateOpen)
	}
}

func TestBreakerParallelCallsAreRaceFree(t *testing.T) {
	clock := &fakeClock{now: time.Unix(0, 0)}
	stub := &stubQuoter{}
	group := NewGroup([]platform.Partner{{Name: "partner-flaky"}}, stub, testConfig(clock))
	p := platform.Partner{Name: "partner-flaky"}

	var wg sync.WaitGroup
	var failures atomic.Int32
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if i%2 == 0 {
				stub.mu.Lock()
				stub.err = failErr("partner-flaky")
				stub.mu.Unlock()
			}
			if _, err := group.Quote(context.Background(), p, nil); err != nil {
				failures.Add(1)
			}
		}(i)
	}
	wg.Wait()
	_ = group.Breaker("partner-flaky").State()
}

func TestHalfOpenCanceledProbesReleaseSlots(t *testing.T) {
	clock := &fakeClock{now: time.Unix(0, 0)}
	stub := &stubQuoter{err: failErr("partner-flaky")}
	group := NewGroup([]platform.Partner{{Name: "partner-flaky"}}, stub, testConfig(clock))
	p := platform.Partner{Name: "partner-flaky"}
	breaker := group.Breaker("partner-flaky")

	for i := 0; i < 3; i++ {
		_, _ = group.Quote(context.Background(), p, nil)
	}
	clock.Advance(10 * time.Second)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for i := 0; i < 5; i++ {
		if _, err := group.Quote(ctx, p, nil); err == nil {
			t.Fatal("expected canceled half-open probe to return the partner error")
		}
		if got := breaker.inFlightProbes(); got != 0 {
			t.Fatalf("canceled probe %d left %d in-flight probes, want 0", i+1, got)
		}
		if got := breaker.State(); got != StateHalfOpen {
			t.Fatalf("canceled probe %d left state %q, want %q", i+1, got, StateHalfOpen)
		}
	}

	stub.mu.Lock()
	stub.err = nil
	stub.mu.Unlock()
	if _, err := group.Quote(context.Background(), p, nil); err != nil {
		t.Fatalf("successful probe after canceled probes: %v", err)
	}
	if got := breaker.State(); got != StateClosed {
		t.Fatalf("state %q, want %q after successful probe", got, StateClosed)
	}
}

func TestPanicInNextQuoterReleasesHalfOpenSlot(t *testing.T) {
	clock := &fakeClock{now: time.Unix(0, 0)}
	next := &panicQuoter{err: failErr("partner-flaky")}
	group := NewGroup([]platform.Partner{{Name: "partner-flaky"}}, next, testConfig(clock))
	p := platform.Partner{Name: "partner-flaky"}
	breaker := group.Breaker("partner-flaky")

	for i := 0; i < 3; i++ {
		_, _ = group.Quote(context.Background(), p, nil)
	}
	clock.Advance(10 * time.Second)

	next.mu.Lock()
	next.panicOnQuote = true
	next.mu.Unlock()

	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("expected panic from the next quoter")
			}
		}()
		_, _ = group.Quote(context.Background(), p, nil)
	}()

	if got := breaker.inFlightProbes(); got != 0 {
		t.Fatalf("panic left %d in-flight probes, want 0", got)
	}
	if got := breaker.State(); got != StateOpen {
		t.Fatalf("state %q, want %q after panic recorded as failure", got, StateOpen)
	}
}

func TestStateReportsHalfOpenWithoutMutating(t *testing.T) {
	clock := &fakeClock{now: time.Unix(0, 0)}
	stub := &stubQuoter{err: failErr("partner-flaky")}
	cfg := testConfig(clock)
	var transitions atomic.Int32
	cfg.OnTransition = func(string, State, State) { transitions.Add(1) }
	group := NewGroup([]platform.Partner{{Name: "partner-flaky"}}, stub, cfg)
	p := platform.Partner{Name: "partner-flaky"}
	breaker := group.Breaker("partner-flaky")

	for i := 0; i < 3; i++ {
		_, _ = group.Quote(context.Background(), p, nil)
	}
	if got := breaker.State(); got != StateOpen {
		t.Fatalf("state %q, want %q", got, StateOpen)
	}
	if StateHalfOpen != "half_open" {
		t.Fatalf("StateHalfOpen = %q, want half_open", StateHalfOpen)
	}

	clock.Advance(10 * time.Second)
	before := transitions.Load()
	if got := breaker.State(); got != StateHalfOpen {
		t.Fatalf("effective state %q, want %q", got, StateHalfOpen)
	}
	if transitions.Load() != before {
		t.Fatal("State() mutated the breaker and fired a transition")
	}
	if got := breaker.State(); got != StateHalfOpen {
		t.Fatalf("second State() call %q, want %q", got, StateHalfOpen)
	}

	stub.mu.Lock()
	stub.err = nil
	stub.mu.Unlock()
	if _, err := group.Quote(context.Background(), p, nil); err != nil {
		t.Fatalf("probe after State() reported half_open: %v", err)
	}
	if got := breaker.State(); got != StateClosed {
		t.Fatalf("state %q, want %q", got, StateClosed)
	}
}

func TestUnknownPartnerGetsABreaker(t *testing.T) {
	clock := &fakeClock{now: time.Unix(0, 0)}
	stub := &stubQuoter{err: failErr("partner-unknown")}
	group := NewGroup([]platform.Partner{{Name: "partner-flaky"}}, stub, testConfig(clock))
	unknown := platform.Partner{Name: "partner-unknown"}

	if group.Breaker("partner-unknown") != nil {
		t.Fatal("unknown partner already had a breaker before the first call")
	}
	for i := 0; i < 3; i++ {
		if _, err := group.Quote(context.Background(), unknown, nil); err == nil {
			t.Fatal("expected partner failure")
		}
	}
	breaker := group.Breaker("partner-unknown")
	if breaker == nil {
		t.Fatal("unknown partner did not get a breaker")
	}
	if got := breaker.State(); got != StateOpen {
		t.Fatalf("unknown partner state %q, want %q", got, StateOpen)
	}

	hits := stub.hitCount("partner-unknown")
	_, err := group.Quote(context.Background(), unknown, nil)
	if !errors.Is(err, ErrCircuitOpen) {
		t.Fatalf("unknown partner open error %v, want circuit open", err)
	}
	if stub.hitCount("partner-unknown") != hits {
		t.Fatal("unknown partner bypassed the breaker after it opened")
	}
}

type panicQuoter struct {
	mu           sync.Mutex
	err          error
	panicOnQuote bool
}

func (p *panicQuoter) Quote(_ context.Context, partnerInfo platform.Partner, _ any) (partner.Quote, error) {
	p.mu.Lock()
	shouldPanic := p.panicOnQuote
	err := p.err
	p.mu.Unlock()
	if shouldPanic {
		panic("next quoter panic")
	}
	if err != nil {
		return partner.Quote{}, err
	}
	return partner.Quote{Partner: partnerInfo.Name}, nil
}

type timeoutError struct{}

func (timeoutError) Error() string   { return "i/o timeout" }
func (timeoutError) Timeout() bool   { return true }
func (timeoutError) Temporary() bool { return true }

var _ net.Error = timeoutError{}
