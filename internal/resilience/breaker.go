package resilience

import (
	"sync"
	"time"
)

// State is one of the three circuit-breaker states named in docs/sad.md §4.3.
type State string

const (
	StateClosed   State = "closed"
	StateOpen     State = "open"
	StateHalfOpen State = "half_open"
)

// Config holds the frozen breaker parameters. Now is injectable so tests can
// advance time without sleeping.
type Config struct {
	FailureThreshold         int
	OpenTimeout              time.Duration
	HalfOpenMaxProbes        int
	HalfOpenSuccessThreshold int
	Now                      func() time.Time
	OnTransition             func(partner string, from, to State)
}

// Breaker is one partner's circuit breaker. State is guarded by a mutex and a
// generation counter; a result from a previous generation is ignored.
type Breaker struct {
	mu                sync.Mutex
	partner           string
	cfg               Config
	state             State
	failures          int
	openedAt          time.Time
	generation        uint64
	probes            int
	halfOpenSuccesses int
}

type admission struct {
	allowed    bool
	probe      bool
	generation uint64
}

func NewBreaker(partner string, cfg Config) *Breaker {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.HalfOpenSuccessThreshold <= 0 {
		cfg.HalfOpenSuccessThreshold = 1
	}
	return &Breaker{partner: partner, cfg: cfg, state: StateClosed}
}

// State returns the effective state. An open breaker whose OpenTimeout has
// elapsed reports half_open without mutating the stored state; the next
// admitted call performs the transition.
func (b *Breaker) State() State {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.state == StateOpen && b.cfg.Now().Sub(b.openedAt) >= b.cfg.OpenTimeout {
		return StateHalfOpen
	}
	return b.state
}

func (b *Breaker) inFlightProbes() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.probes
}

func (b *Breaker) admit() admission {
	b.mu.Lock()
	var hookFrom, hookTo State
	notify := false
	if b.state == StateOpen && b.cfg.Now().Sub(b.openedAt) >= b.cfg.OpenTimeout {
		hookFrom, hookTo, notify = b.transitionLocked(StateHalfOpen)
	}

	var adm admission
	switch b.state {
	case StateOpen:
		adm = admission{}
	case StateHalfOpen:
		if b.probes >= b.cfg.HalfOpenMaxProbes {
			adm = admission{}
		} else {
			b.probes++
			adm = admission{allowed: true, probe: true, generation: b.generation}
		}
	default:
		adm = admission{allowed: true, generation: b.generation}
	}
	partner := b.partner
	hook := b.cfg.OnTransition
	b.mu.Unlock()

	if notify && hook != nil {
		hook(partner, hookFrom, hookTo)
	}
	return adm
}

func (b *Breaker) record(adm admission, outcome outcomeKind) {
	b.mu.Lock()
	var hookFrom, hookTo State
	notify := false

	if adm.generation != b.generation {
		b.mu.Unlock()
		return
	}
	if adm.probe && b.probes > 0 {
		b.probes--
	}

	switch outcome {
	case outcomeCanceled:
		// Neutral: the probe slot is already released and the state stays put.
	case outcomeSuccess:
		b.failures = 0
		if b.state == StateHalfOpen {
			b.halfOpenSuccesses++
			if b.halfOpenSuccesses >= b.cfg.HalfOpenSuccessThreshold {
				hookFrom, hookTo, notify = b.transitionLocked(StateClosed)
			}
		}
	case outcomeFailure:
		if b.state == StateHalfOpen {
			b.openedAt = b.cfg.Now()
			hookFrom, hookTo, notify = b.transitionLocked(StateOpen)
			break
		}
		b.failures++
		if b.state == StateClosed && b.failures >= b.cfg.FailureThreshold {
			b.openedAt = b.cfg.Now()
			hookFrom, hookTo, notify = b.transitionLocked(StateOpen)
		}
	}
	partner := b.partner
	hook := b.cfg.OnTransition
	b.mu.Unlock()

	if notify && hook != nil {
		hook(partner, hookFrom, hookTo)
	}
}

func (b *Breaker) transitionLocked(to State) (State, State, bool) {
	from := b.state
	if from == to {
		return from, to, false
	}
	b.state = to
	b.generation++
	b.probes = 0
	b.halfOpenSuccesses = 0
	if to == StateClosed {
		b.failures = 0
	}
	return from, to, true
}

type outcomeKind int

const (
	outcomeSuccess outcomeKind = iota
	outcomeFailure
	outcomeCanceled
)
