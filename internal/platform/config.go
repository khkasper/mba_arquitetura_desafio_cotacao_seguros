package platform

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Port                    string
	Partners                []Partner
	Tenants                 []string
	Telemetry               Telemetry
	PartnerTimeout          time.Duration
	BreakerFailureThreshold int
	BreakerOpenDuration     time.Duration
	BreakerHalfOpenProbes   int
	CacheTTLCeiling         time.Duration
	RedisTimeout            time.Duration
	RedisAddr               string
	// ParallelAggregation is PARALLEL_AGGREGATION. Empty or unset keeps the
	// default false. Accepted values are those of strconv.ParseBool:
	// 1, t, T, TRUE, true, True, 0, f, F, FALSE, false, False.
	ParallelAggregation bool
}

type Partner struct {
	Name    string
	BaseURL string
}

type Telemetry struct {
	ServiceName string
	Endpoint    string
	Enabled     bool
}

const defaultEndpoints = "partner-slow=http://localhost:9001," +
	"partner-flaky=http://localhost:9002," +
	"partner-degrading=http://localhost:9003"

const defaultTenants = "corretora-a,corretora-b"

const defaultCollector = "http://localhost:4317"

const defaultServiceName = "quotation-api"

const (
	defaultPartnerTimeout          = "2.5s"
	defaultBreakerFailureThreshold = "3"
	defaultBreakerOpenDuration     = "10s"
	defaultBreakerHalfOpenProbes   = "3"
	defaultCacheTTLCeiling         = "300s"
	defaultRedisTimeout            = "50ms"
	defaultRedisAddr               = "localhost:6379"
	maxPartnerTimeout              = 5 * time.Second
	maxCacheTTLCeiling             = 300 * time.Second
	maxRedisTimeout                = 500 * time.Millisecond
)

func LoadConfig(env func(string) string) (Config, error) {
	cfg := Config{Port: text(env, "PORT", "8080")}

	var err error
	if cfg.Partners, err = parsePartners(text(env, "PARTNER_ENDPOINTS", defaultEndpoints)); err != nil {
		return Config{}, err
	}
	if cfg.Tenants, err = parseTenants(text(env, "TENANTS", defaultTenants)); err != nil {
		return Config{}, err
	}
	if cfg.Telemetry, err = parseTelemetry(env); err != nil {
		return Config{}, err
	}
	if cfg.PartnerTimeout, err = parsePositiveDuration(env, "PARTNER_TIMEOUT", defaultPartnerTimeout, maxPartnerTimeout); err != nil {
		return Config{}, err
	}
	if cfg.BreakerFailureThreshold, err = parsePositiveInt(env, "BREAKER_FAILURE_THRESHOLD", defaultBreakerFailureThreshold); err != nil {
		return Config{}, err
	}
	if cfg.BreakerOpenDuration, err = parsePositiveDuration(env, "BREAKER_OPEN_DURATION", defaultBreakerOpenDuration, 0); err != nil {
		return Config{}, err
	}
	if cfg.BreakerHalfOpenProbes, err = parsePositiveInt(env, "BREAKER_HALF_OPEN_PROBES", defaultBreakerHalfOpenProbes); err != nil {
		return Config{}, err
	}
	if cfg.CacheTTLCeiling, err = parsePositiveDuration(env, "CACHE_TTL_CEILING", defaultCacheTTLCeiling, maxCacheTTLCeiling); err != nil {
		return Config{}, err
	}
	if cfg.RedisTimeout, err = parsePositiveDuration(env, "REDIS_TIMEOUT", defaultRedisTimeout, maxRedisTimeout); err != nil {
		return Config{}, err
	}
	if cfg.RedisAddr, err = parseRedisAddr(env); err != nil {
		return Config{}, err
	}
	if cfg.ParallelAggregation, err = parseBool(env, "PARALLEL_AGGREGATION", false); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// parseBool reads a strconv.ParseBool value. Empty keeps fallback. Accepted
// non-empty values are 1, t, T, TRUE, true, True, 0, f, F, FALSE, false, False.
// OTEL_SDK_DISABLED is the other boolean field and uses a stricter true/false
// parse; this helper is used only by PARALLEL_AGGREGATION.
func parseBool(env func(string) string, key string, fallback bool) (bool, error) {
	raw := env(key)
	if raw == "" {
		return fallback, nil
	}
	v, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("%s: %q is neither true nor false", key, raw)
	}
	return v, nil
}

func parsePositiveDuration(env func(string) string, key, fallback string, max time.Duration) (time.Duration, error) {
	raw := text(env, key, fallback)
	d, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("%s: %q is not a valid duration", key, raw)
	}
	if d <= 0 {
		return 0, fmt.Errorf("%s: %q must be greater than 0", key, raw)
	}
	if max > 0 && d > max {
		return 0, fmt.Errorf("%s: %q must be less than or equal to %s", key, raw, max)
	}
	return d, nil
}

func parsePositiveInt(env func(string) string, key, fallback string) (int, error) {
	raw := text(env, key, fallback)
	n, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("%s: %q is not a valid integer", key, raw)
	}
	if n <= 0 {
		return 0, fmt.Errorf("%s: %q must be greater than 0", key, raw)
	}
	return n, nil
}

func parseRedisAddr(env func(string) string) (string, error) {
	raw := text(env, "REDIS_ADDR", defaultRedisAddr)
	if raw != strings.TrimSpace(raw) {
		return "", invalidRedisAddr()
	}
	host, port, err := net.SplitHostPort(raw)
	if err != nil || host == "" || !validRedisPort(port) {
		return "", invalidRedisAddr()
	}
	if strings.HasPrefix(raw, "[") {
		if strings.Contains(host, "%") {
			return "", invalidRedisAddr()
		}
		ip := net.ParseIP(host)
		if ip == nil || ip.To4() != nil {
			return "", invalidRedisAddr()
		}
	} else if !validRedisHostname(host) {
		return "", invalidRedisAddr()
	}
	return raw, nil
}

func invalidRedisAddr() error {
	return fmt.Errorf("REDIS_ADDR: invalid value (expected host:port)")
}

func validRedisHostname(host string) bool {
	if host == "" {
		return false
	}
	for i := 0; i < len(host); i++ {
		c := host[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '.' || c == '-' {
			continue
		}
		return false
	}
	return true
}

func validRedisPort(port string) bool {
	if port == "" || (len(port) > 1 && port[0] == '0') {
		return false
	}
	for i := 0; i < len(port); i++ {
		if port[i] < '0' || port[i] > '9' {
			return false
		}
	}
	n, err := strconv.Atoi(port)
	return err == nil && n >= 1 && n <= 65535
}

func parseTelemetry(env func(string) string) (Telemetry, error) {
	telemetry := Telemetry{
		ServiceName: text(env, "OTEL_SERVICE_NAME", defaultServiceName),
		Endpoint:    strings.TrimSpace(text(env, "OTEL_EXPORTER_OTLP_ENDPOINT", defaultCollector)),
	}

	switch disabled := strings.ToLower(strings.TrimSpace(env("OTEL_SDK_DISABLED"))); disabled {
	case "", "false":
		telemetry.Enabled = true
	case "true":
		return Telemetry{Enabled: false}, nil
	default:
		return Telemetry{}, fmt.Errorf("OTEL_SDK_DISABLED: %q is neither true nor false", disabled)
	}

	if u, err := url.Parse(telemetry.Endpoint); err != nil || u.Scheme == "" || u.Host == "" {
		return Telemetry{}, fmt.Errorf("OTEL_EXPORTER_OTLP_ENDPOINT: %q is not an absolute URL", telemetry.Endpoint)
	}
	return telemetry, nil
}

func parsePartners(raw string) ([]Partner, error) {
	var partners []Partner
	seen := map[string]bool{}

	for _, item := range strings.Split(raw, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}

		name, endpoint, found := strings.Cut(item, "=")
		name, endpoint = strings.TrimSpace(name), strings.TrimSpace(endpoint)
		if !found || name == "" || endpoint == "" {
			return nil, fmt.Errorf("PARTNER_ENDPOINTS: %q is not in the name=url format", item)
		}

		if u, err := url.Parse(endpoint); err != nil || u.Scheme == "" || u.Host == "" {
			return nil, fmt.Errorf("PARTNER_ENDPOINTS: %q is not an absolute URL", endpoint)
		}
		if seen[name] {
			return nil, fmt.Errorf("PARTNER_ENDPOINTS: partner %q is repeated", name)
		}

		seen[name] = true
		partners = append(partners, Partner{Name: name, BaseURL: strings.TrimRight(endpoint, "/")})
	}

	if len(partners) == 0 {
		return nil, fmt.Errorf("PARTNER_ENDPOINTS: at least one partner is required")
	}
	return partners, nil
}

func parseTenants(raw string) ([]string, error) {
	var tenants []string
	for _, t := range strings.Split(raw, ",") {
		if t = strings.TrimSpace(t); t != "" {
			tenants = append(tenants, t)
		}
	}
	if len(tenants) == 0 {
		return nil, fmt.Errorf("TENANTS: at least one broker is required")
	}
	return tenants, nil
}

func Environment() func(string) string { return os.Getenv }

func text(env func(string) string, key, fallback string) string {
	if v := env(key); v != "" {
		return v
	}
	return fallback
}
