package resilience

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/cache"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/partner"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/platform"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/quotation"
)

const (
	maxCacheTTLCeiling    = 300 * time.Second
	defaultCacheOpTimeout = 50 * time.Millisecond
	cacheSource           = "cache"
	queriedAtLayout       = time.RFC3339
)

// cacheEntry is the payload stored for one successful partner quote.
type cacheEntry struct {
	Quote     partner.Quote `json:"quote"`
	QueriedAt string        `json:"queried_at"`
}

type cacheConfig struct {
	store      cache.Store
	ttlCeiling time.Duration
	timeout    time.Duration
}

// ValidateCacheTTLCeiling applies the SAD ceiling rules: duration > 0 and ≤ 300s.
func ValidateCacheTTLCeiling(ceiling time.Duration) error {
	if ceiling <= 0 {
		return fmt.Errorf("cache TTL ceiling %s must be greater than 0", ceiling)
	}
	if ceiling > maxCacheTTLCeiling {
		return fmt.Errorf("cache TTL ceiling %s must be less than or equal to %s", ceiling, maxCacheTTLCeiling)
	}
	return nil
}

// WithCache enables the per-partner quote cache on this group. The cache is
// consulted before the circuit breaker. timeout bounds each store operation;
// a non-positive timeout uses the SAD default of 50ms.
func (g *Group) WithCache(store cache.Store, ttlCeiling, timeout time.Duration) error {
	if store == nil {
		return fmt.Errorf("cache store is required")
	}
	if err := ValidateCacheTTLCeiling(ttlCeiling); err != nil {
		return err
	}
	if timeout <= 0 {
		timeout = defaultCacheOpTimeout
	}
	g.cache = &cacheConfig{store: store, ttlCeiling: ttlCeiling, timeout: timeout}
	return nil
}

func (g *Group) cachedQuote(ctx context.Context, p platform.Partner, request any) (partner.Quote, bool) {
	cfg := g.cache
	if cfg == nil {
		return partner.Quote{}, false
	}
	tenant, risk, ok := quotation.CacheIdentity(request)
	if !ok || tenant == "" {
		return partner.Quote{}, false
	}

	key := quotation.QuoteCacheKey(tenant, p.Name, risk)
	raw, err := g.cacheGet(ctx, cfg, key)
	if err != nil {
		return partner.Quote{}, false
	}

	var entry cacheEntry
	if err := json.Unmarshal(raw, &entry); err != nil {
		return partner.Quote{}, false
	}
	if entry.QueriedAt == "" {
		return partner.Quote{}, false
	}

	quote := entry.Quote
	quote.Partner = p.Name
	quote.Source = cacheSource
	quote.OriginalQuoteID = entry.Quote.QuoteID
	quote.QueriedAt = entry.QueriedAt
	return quote, true
}

func (g *Group) storeQuote(ctx context.Context, p platform.Partner, request any, quote partner.Quote) {
	cfg := g.cache
	if cfg == nil {
		return
	}
	tenant, risk, ok := quotation.CacheIdentity(request)
	if !ok || tenant == "" {
		return
	}
	ttl := cacheTTL(cfg.ttlCeiling, quote.ValidForSeconds)
	if ttl <= 0 {
		return
	}

	entry := cacheEntry{
		Quote:     quote,
		QueriedAt: g.now().UTC().Format(queriedAtLayout),
	}
	// Live quotes must not persist origin fields; those are set only when serving a hit.
	entry.Quote.Source = ""
	entry.Quote.OriginalQuoteID = ""
	entry.Quote.QueriedAt = ""

	raw, err := json.Marshal(entry)
	if err != nil {
		return
	}
	key := quotation.QuoteCacheKey(tenant, p.Name, risk)
	_ = g.cacheSet(ctx, cfg, key, raw, ttl)
}

func cacheTTL(ceiling time.Duration, validForSeconds int64) time.Duration {
	if validForSeconds <= 0 {
		return 0
	}
	partnerTTL := time.Duration(validForSeconds) * time.Second
	if partnerTTL < ceiling {
		return partnerTTL
	}
	return ceiling
}

func (g *Group) cacheGet(ctx context.Context, cfg *cacheConfig, key string) ([]byte, error) {
	opCtx, cancel := context.WithTimeout(ctx, cfg.timeout)
	defer cancel()
	return cfg.store.Get(opCtx, key)
}

func (g *Group) cacheSet(ctx context.Context, cfg *cacheConfig, key string, value []byte, ttl time.Duration) error {
	opCtx, cancel := context.WithTimeout(ctx, cfg.timeout)
	defer cancel()
	return cfg.store.Set(opCtx, key, value, ttl)
}

func (g *Group) now() time.Time {
	if g.cfg.Now != nil {
		return g.cfg.Now()
	}
	return time.Now()
}
