package cache

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

func TestRedisAdapterImplementsStore(t *testing.T) {
	client := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1"})
	t.Cleanup(func() { _ = client.Close() })

	var store Store = NewRedis(client, 50*time.Millisecond)
	if store == nil {
		t.Fatal("NewRedis returned a nil store")
	}
}

func TestMapGetErrMapsRedisNilToMiss(t *testing.T) {
	if err := mapGetErr(redis.Nil); !errors.Is(err, ErrMiss) {
		t.Fatalf("mapGetErr(redis.Nil)=%v, want ErrMiss", err)
	}
	other := errors.New("boom")
	if err := mapGetErr(other); !errors.Is(err, other) {
		t.Fatalf("mapGetErr(other)=%v, want original error", err)
	}
	if err := mapGetErr(nil); err != nil {
		t.Fatalf("mapGetErr(nil)=%v, want nil", err)
	}
}

func TestRedisSetWithNonPositiveTTLIsANoOp(t *testing.T) {
	client := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1"})
	t.Cleanup(func() { _ = client.Close() })
	store := NewRedis(client, 20*time.Millisecond)

	if err := store.Set(context.Background(), "k", []byte("v"), 0); err != nil {
		t.Fatalf("Set ttl=0: %v, want no-op", err)
	}
	if err := store.Set(context.Background(), "k", []byte("v"), -time.Second); err != nil {
		t.Fatalf("Set ttl<0: %v, want no-op", err)
	}
}

func TestRedisGetAndSetAgainstUnreachableAddrFailWithinTimeout(t *testing.T) {
	timeout := 30 * time.Millisecond
	client := redis.NewClient(&redis.Options{
		Addr:                  "127.0.0.1:1",
		MaxRetries:            -1,
		DialTimeout:           timeout,
		ReadTimeout:           timeout,
		WriteTimeout:          timeout,
		PoolTimeout:           timeout,
		ContextTimeoutEnabled: true,
	})
	t.Cleanup(func() { _ = client.Close() })
	store := NewRedis(client, timeout)

	start := time.Now()
	if _, err := store.Get(context.Background(), "k"); err == nil {
		t.Fatal("Get against an unreachable address succeeded")
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("Get took %s, want it bounded by the Redis timeout", elapsed)
	}

	start = time.Now()
	if err := store.Set(context.Background(), "k", []byte("v"), time.Second); err == nil {
		t.Fatal("Set against an unreachable address succeeded")
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("Set took %s, want it bounded by the Redis timeout", elapsed)
	}
}
