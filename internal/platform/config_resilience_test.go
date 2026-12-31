package platform

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestResilienceConfigDefaultsMatchTheSAD(t *testing.T) {
	cfg, err := LoadConfig(env(nil))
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
	if cfg.RedisAddr != "localhost:6379" {
		t.Errorf("RedisAddr %q, want localhost:6379", cfg.RedisAddr)
	}
}

func TestResilienceConfigEmptyValuesUseDefaults(t *testing.T) {
	cfg, err := LoadConfig(env(map[string]string{
		"PARTNER_TIMEOUT":           "",
		"BREAKER_FAILURE_THRESHOLD": "",
		"BREAKER_OPEN_DURATION":     "",
		"BREAKER_HALF_OPEN_PROBES":  "",
		"CACHE_TTL_CEILING":         "",
		"REDIS_TIMEOUT":             "",
		"REDIS_ADDR":                "",
	}))
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}

	if cfg.PartnerTimeout != 2500*time.Millisecond {
		t.Errorf("empty PARTNER_TIMEOUT: got %s, want 2.5s", cfg.PartnerTimeout)
	}
	if cfg.BreakerFailureThreshold != 3 {
		t.Errorf("empty BREAKER_FAILURE_THRESHOLD: got %d, want 3", cfg.BreakerFailureThreshold)
	}
	if cfg.BreakerOpenDuration != 10*time.Second {
		t.Errorf("empty BREAKER_OPEN_DURATION: got %s, want 10s", cfg.BreakerOpenDuration)
	}
	if cfg.BreakerHalfOpenProbes != 3 {
		t.Errorf("empty BREAKER_HALF_OPEN_PROBES: got %d, want 3", cfg.BreakerHalfOpenProbes)
	}
	if cfg.CacheTTLCeiling != 300*time.Second {
		t.Errorf("empty CACHE_TTL_CEILING: got %s, want 300s", cfg.CacheTTLCeiling)
	}
	if cfg.RedisTimeout != 50*time.Millisecond {
		t.Errorf("empty REDIS_TIMEOUT: got %s, want 50ms", cfg.RedisTimeout)
	}
	if cfg.RedisAddr != "localhost:6379" {
		t.Errorf("empty REDIS_ADDR: got %q, want localhost:6379", cfg.RedisAddr)
	}
}

func TestResilienceConfigReadsValidOverrides(t *testing.T) {
	cfg, err := LoadConfig(env(map[string]string{
		"PARTNER_TIMEOUT":           "4s",
		"BREAKER_FAILURE_THRESHOLD": "5",
		"BREAKER_OPEN_DURATION":     "15s",
		"BREAKER_HALF_OPEN_PROBES":  "2",
		"CACHE_TTL_CEILING":         "120s",
		"REDIS_TIMEOUT":             "80ms",
		"REDIS_ADDR":                "redis:6379",
	}))
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}

	if cfg.PartnerTimeout != 4*time.Second {
		t.Errorf("PartnerTimeout %s, want 4s", cfg.PartnerTimeout)
	}
	if cfg.BreakerFailureThreshold != 5 {
		t.Errorf("BreakerFailureThreshold %d, want 5", cfg.BreakerFailureThreshold)
	}
	if cfg.BreakerOpenDuration != 15*time.Second {
		t.Errorf("BreakerOpenDuration %s, want 15s", cfg.BreakerOpenDuration)
	}
	if cfg.BreakerHalfOpenProbes != 2 {
		t.Errorf("BreakerHalfOpenProbes %d, want 2", cfg.BreakerHalfOpenProbes)
	}
	if cfg.CacheTTLCeiling != 120*time.Second {
		t.Errorf("CacheTTLCeiling %s, want 120s", cfg.CacheTTLCeiling)
	}
	if cfg.RedisTimeout != 80*time.Millisecond {
		t.Errorf("RedisTimeout %s, want 80ms", cfg.RedisTimeout)
	}
	if cfg.RedisAddr != "redis:6379" {
		t.Errorf("RedisAddr %q, want redis:6379", cfg.RedisAddr)
	}
}

func TestInvalidResilienceConfigFails(t *testing.T) {
	cases := []struct {
		name  string
		key   string
		value string
	}{
		{"partner timeout non-numeric", "PARTNER_TIMEOUT", "fast"},
		{"partner timeout zero", "PARTNER_TIMEOUT", "0s"},
		{"partner timeout negative", "PARTNER_TIMEOUT", "-1s"},
		{"partner timeout above max", "PARTNER_TIMEOUT", "5.1s"},
		{"partner timeout just above max", "PARTNER_TIMEOUT", "5001ms"},
		{"breaker threshold non-numeric", "BREAKER_FAILURE_THRESHOLD", "three"},
		{"breaker threshold zero", "BREAKER_FAILURE_THRESHOLD", "0"},
		{"breaker threshold negative", "BREAKER_FAILURE_THRESHOLD", "-1"},
		{"breaker open duration non-numeric", "BREAKER_OPEN_DURATION", "soon"},
		{"breaker open duration zero", "BREAKER_OPEN_DURATION", "0s"},
		{"breaker open duration negative", "BREAKER_OPEN_DURATION", "-10s"},
		{"half-open probes non-numeric", "BREAKER_HALF_OPEN_PROBES", "many"},
		{"half-open probes zero", "BREAKER_HALF_OPEN_PROBES", "0"},
		{"half-open probes negative", "BREAKER_HALF_OPEN_PROBES", "-3"},
		{"cache ttl non-numeric", "CACHE_TTL_CEILING", "forever"},
		{"cache ttl zero", "CACHE_TTL_CEILING", "0s"},
		{"cache ttl negative", "CACHE_TTL_CEILING", "-1s"},
		{"cache ttl above max", "CACHE_TTL_CEILING", "301s"},
		{"redis timeout non-numeric", "REDIS_TIMEOUT", "slow"},
		{"redis timeout zero", "REDIS_TIMEOUT", "0s"},
		{"redis timeout negative", "REDIS_TIMEOUT", "-50ms"},
		{"redis timeout above max", "REDIS_TIMEOUT", "501ms"},
		{"redis addr missing port", "REDIS_ADDR", "localhost"},
		{"redis addr missing host", "REDIS_ADDR", ":6379"},
		{"redis addr empty port", "REDIS_ADDR", "localhost:"},
		{"redis addr not host:port", "REDIS_ADDR", "not-a-host-port"},
		{"redis addr non-numeric port", "REDIS_ADDR", "localhost:abc"},
		{"redis addr port zero", "REDIS_ADDR", "redis:0"},
		{"redis addr port out of range", "REDIS_ADDR", "redis:70000"},
		{"redis addr signed port", "REDIS_ADDR", "redis:+6379"},
		{"redis addr leading-zero port", "REDIS_ADDR", "redis:06379"},
		{"redis addr whitespace host", "REDIS_ADDR", " :6379"},
		{"redis addr leading whitespace", "REDIS_ADDR", " redis:6379"},
		{"redis addr trailing whitespace", "REDIS_ADDR", "redis:6379 "},
		{"redis addr userinfo host", "REDIS_ADDR", "s3cr3t@localhost:6379"},
		{"redis addr host with slash", "REDIS_ADDR", "redis/cache:6379"},
		{"redis addr percent-encoded credentials", "REDIS_ADDR", "user%3Asecret%40localhost:6379"},
		{"redis addr bracketed percent-encoded credentials", "REDIS_ADDR", "[user%3Asecret%40localhost]:6379"},
		{"redis addr double-encoded credentials", "REDIS_ADDR", "user%253Asecret%2540localhost:6379"},
		{"redis addr query password", "REDIS_ADDR", "localhost:6379?password=secret"},
		{"redis addr invalid bracketed host", "REDIS_ADDR", "[deadbeef]:6379"},
		{"redis addr ipv6 zone with encoded secret", "REDIS_ADDR", "[::1%40secret]:6379"},
		{"redis addr underscore hostname", "REDIS_ADDR", "redis_cache:6379"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := LoadConfig(env(map[string]string{tc.key: tc.value}))
			if err == nil {
				t.Fatalf("%s=%q was accepted", tc.key, tc.value)
			}
			msg := err.Error()
			if !strings.Contains(msg, tc.key) {
				t.Errorf("error %q does not name %s", msg, tc.key)
			}
			if tc.key == "REDIS_ADDR" {
				if msg != "REDIS_ADDR: invalid value (expected host:port)" {
					t.Errorf("error %q, want generic REDIS_ADDR validation message", msg)
				}
				if strings.Contains(msg, tc.value) {
					t.Errorf("error %q echoes the REDIS_ADDR value", msg)
				}
			} else if !strings.Contains(msg, fmt.Sprintf("%q", tc.value)) {
				t.Errorf("error %q does not include received value %q", msg, tc.value)
			}
		})
	}
}

func TestCacheTTLCeilingAtTheSADMaximumIsAccepted(t *testing.T) {
	cfg, err := LoadConfig(env(map[string]string{"CACHE_TTL_CEILING": "300s"}))
	if err != nil {
		t.Fatalf("CACHE_TTL_CEILING=300s: %v", err)
	}
	if cfg.CacheTTLCeiling != 300*time.Second {
		t.Errorf("CacheTTLCeiling %s, want 300s", cfg.CacheTTLCeiling)
	}
}

func TestInvalidRedisAddrRedactsCredentialLikeValues(t *testing.T) {
	for _, value := range []string{
		"redis://localhost:6379",
		"user:secret@localhost:6379",
		"s3cr3t@localhost:6379",
		"redis/cache:6379",
		"user%3Asecret%40localhost:6379",
		"[user%3Asecret%40localhost]:6379",
		"user%253Asecret%2540localhost:6379",
		"localhost:6379?password=secret",
		" redis://localhost:6379",
	} {
		t.Run(value, func(t *testing.T) {
			_, err := LoadConfig(env(map[string]string{"REDIS_ADDR": value}))
			if err == nil {
				t.Fatalf("REDIS_ADDR=%q was accepted", value)
			}
			msg := err.Error()
			if msg != "REDIS_ADDR: invalid value (expected host:port)" {
				t.Errorf("error %q, want generic REDIS_ADDR validation message", msg)
			}
			if strings.Contains(msg, value) || strings.Contains(msg, "secret") || strings.Contains(msg, "s3cr3t") || strings.Contains(msg, "password") {
				t.Errorf("error %q echoes a credential-like REDIS_ADDR", msg)
			}
		})
	}
}

func TestRedisAddrAcceptsIPv6HostPort(t *testing.T) {
	cfg, err := LoadConfig(env(map[string]string{"REDIS_ADDR": "[::1]:6379"}))
	if err != nil {
		t.Fatalf("REDIS_ADDR=[::1]:6379: %v", err)
	}
	if cfg.RedisAddr != "[::1]:6379" {
		t.Errorf("RedisAddr %q, want [::1]:6379", cfg.RedisAddr)
	}
}

func TestPartnerTimeoutAndRedisTimeoutAtTheSADMaximaAreAccepted(t *testing.T) {
	cfg, err := LoadConfig(env(map[string]string{
		"PARTNER_TIMEOUT": "5s",
		"REDIS_TIMEOUT":   "500ms",
	}))
	if err != nil {
		t.Fatalf("LoadConfig at SAD maxima: %v", err)
	}
	if cfg.PartnerTimeout != 5*time.Second {
		t.Errorf("PartnerTimeout %s, want 5s", cfg.PartnerTimeout)
	}
	if cfg.RedisTimeout != 500*time.Millisecond {
		t.Errorf("RedisTimeout %s, want 500ms", cfg.RedisTimeout)
	}
}
