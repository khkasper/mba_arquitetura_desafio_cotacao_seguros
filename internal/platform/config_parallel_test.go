package platform

import (
	"strings"
	"testing"
	"time"
)

func TestParallelAggregationDefaultsToFalse(t *testing.T) {
	cfg, err := LoadConfig(env(nil))
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.ParallelAggregation {
		t.Fatal("ParallelAggregation defaulted to true, want false")
	}
}

func TestParallelAggregationEmptyValueUsesDefault(t *testing.T) {
	cfg, err := LoadConfig(env(map[string]string{"PARALLEL_AGGREGATION": ""}))
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.ParallelAggregation {
		t.Fatal("empty PARALLEL_AGGREGATION enabled parallel aggregation")
	}
}

func TestParallelAggregationReadsTrueAndFalse(t *testing.T) {
	on, err := LoadConfig(env(map[string]string{"PARALLEL_AGGREGATION": "true"}))
	if err != nil {
		t.Fatalf("PARALLEL_AGGREGATION=true: %v", err)
	}
	if !on.ParallelAggregation {
		t.Fatal("PARALLEL_AGGREGATION=true was not enabled")
	}

	off, err := LoadConfig(env(map[string]string{"PARALLEL_AGGREGATION": "false"}))
	if err != nil {
		t.Fatalf("PARALLEL_AGGREGATION=false: %v", err)
	}
	if off.ParallelAggregation {
		t.Fatal("PARALLEL_AGGREGATION=false was enabled")
	}
}

func TestInvalidParallelAggregationFails(t *testing.T) {
	for _, value := range []string{"maybe", "yes", "on", "2", "TRUEE"} {
		t.Run(value, func(t *testing.T) {
			_, err := LoadConfig(env(map[string]string{"PARALLEL_AGGREGATION": value}))
			if err == nil {
				t.Fatalf("PARALLEL_AGGREGATION=%q was accepted", value)
			}
			msg := err.Error()
			if !strings.Contains(msg, "PARALLEL_AGGREGATION") {
				t.Errorf("error %q does not name PARALLEL_AGGREGATION", msg)
			}
			if !strings.Contains(msg, value) {
				t.Errorf("error %q does not include received value %q", msg, value)
			}
		})
	}
}

func TestParallelAggregationDoesNotChangeFrozenDefaults(t *testing.T) {
	cfg, err := LoadConfig(env(map[string]string{"PARALLEL_AGGREGATION": "true"}))
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.PartnerTimeout != 2500*time.Millisecond {
		t.Errorf("PartnerTimeout %s, want 2.5s", cfg.PartnerTimeout)
	}
	if cfg.BreakerFailureThreshold != 3 {
		t.Errorf("BreakerFailureThreshold %d, want 3", cfg.BreakerFailureThreshold)
	}
	if cfg.BreakerOpenDuration != 10*time.Second {
		t.Errorf("BreakerOpenDuration %s, want 10s", cfg.BreakerOpenDuration)
	}
	if cfg.BreakerHalfOpenProbes != 3 {
		t.Errorf("BreakerHalfOpenProbes %d, want 3", cfg.BreakerHalfOpenProbes)
	}
	if cfg.CacheTTLCeiling != 300*time.Second {
		t.Errorf("CacheTTLCeiling %s, want 300s", cfg.CacheTTLCeiling)
	}
	if cfg.RedisTimeout != 50*time.Millisecond {
		t.Errorf("RedisTimeout %s, want 50ms", cfg.RedisTimeout)
	}
}
