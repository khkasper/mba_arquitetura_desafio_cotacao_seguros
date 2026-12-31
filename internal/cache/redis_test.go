package cache

import (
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
