package cache

import (
	"context"
	"testing"
	"time"
)

type frozenClock struct {
	now time.Time
}

func (c *frozenClock) Now() time.Time { return c.now }

func (c *frozenClock) Advance(d time.Duration) { c.now = c.now.Add(d) }

func TestMemoryGetMissAndHit(t *testing.T) {
	clock := &frozenClock{now: time.Unix(1_700_000_000, 0)}
	store := NewMemory(clock.Now)
	ctx := context.Background()

	if _, err := store.Get(ctx, "missing"); err != ErrMiss {
		t.Fatalf("missing key: %v, want ErrMiss", err)
	}
	if err := store.Set(ctx, "k", []byte("v"), 10*time.Second); err != nil {
		t.Fatalf("Set: %v", err)
	}
	got, err := store.Get(ctx, "k")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if string(got) != "v" {
		t.Fatalf("value %q, want v", got)
	}
}

func TestMemoryExpiresWithTheInjectableClock(t *testing.T) {
	clock := &frozenClock{now: time.Unix(1_700_000_000, 0)}
	store := NewMemory(clock.Now)
	ctx := context.Background()

	if err := store.Set(ctx, "k", []byte("v"), 5*time.Second); err != nil {
		t.Fatalf("Set: %v", err)
	}
	clock.Advance(5 * time.Second)
	if _, err := store.Get(ctx, "k"); err != ErrMiss {
		t.Fatalf("expired key: %v, want ErrMiss", err)
	}
}

func TestMemoryHitDoesNotRenewTTL(t *testing.T) {
	clock := &frozenClock{now: time.Unix(1_700_000_000, 0)}
	store := NewMemory(clock.Now)
	ctx := context.Background()

	if err := store.Set(ctx, "k", []byte("v"), 10*time.Second); err != nil {
		t.Fatalf("Set: %v", err)
	}
	clock.Advance(4 * time.Second)
	if _, err := store.Get(ctx, "k"); err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got := store.TTL("k"); got != 6*time.Second {
		t.Fatalf("TTL after hit %s, want 6s (hit must not renew)", got)
	}
}
