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

// CachedQuoter wraps a quotation.Quoter with a per-partner cache. A hit is
// returned without calling next, so the decorator can sit in front of the
// circuit breaker.
type CachedQuoter struct {
	next       quotation.Quoter
	store      cache.Store
	ttlCeiling time.Duration
	timeout    time.Duration
	now        func() time.Time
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

// NewCachedQuoter builds the cache decorator. timeout bounds each store
// operation; a non-positive timeout uses the SAD default of 50ms.
func NewCachedQuoter(next quotation.Quoter, store cache.Store, ttlCeiling, timeout time.Duration) (quotation.Quoter, error) {
	if next == nil {
		return nil, fmt.Errorf("cache next quoter is required")
	}
	if store == nil {
		return nil, fmt.Errorf("cache store is required")
	}
	if err := ValidateCacheTTLCeiling(ttlCeiling); err != nil {
		return nil, err
	}
	if timeout <= 0 {
		timeout = defaultCacheOpTimeout
	}
	return &CachedQuoter{
		next:       next,
		store:      store,
		ttlCeiling: ttlCeiling,
		timeout:    timeout,
		now:        time.Now,
	}, nil
}

func (c *CachedQuoter) Quote(ctx context.Context, p platform.Partner, request any) (partner.Quote, error) {
	if cached, hit := c.cachedQuote(ctx, p, request); hit {
		return cached, nil
	}

	quote, err := c.next.Quote(ctx, p, request)
	if err == nil {
		c.storeQuote(ctx, p, request, quote)
	}
	return quote, err
}

func (c *CachedQuoter) cachedQuote(ctx context.Context, p platform.Partner, request any) (partner.Quote, bool) {
	tenant, risk, ok := quotation.CacheIdentity(request)
	if !ok || tenant == "" {
		return partner.Quote{}, false
	}

	key := quotation.QuoteCacheKey(tenant, p.Name, risk)
	raw, err := c.cacheGet(ctx, key)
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

func (c *CachedQuoter) storeQuote(ctx context.Context, p platform.Partner, request any, quote partner.Quote) {
	tenant, risk, ok := quotation.CacheIdentity(request)
	if !ok || tenant == "" {
		return
	}
	ttl := cacheTTL(c.ttlCeiling, quote.ValidForSeconds)
	if ttl <= 0 {
		return
	}

	entry := cacheEntry{
		Quote:     quote,
		QueriedAt: c.now().UTC().Format(queriedAtLayout),
	}
	entry.Quote.Source = ""
	entry.Quote.OriginalQuoteID = ""
	entry.Quote.QueriedAt = ""

	raw, err := json.Marshal(entry)
	if err != nil {
		return
	}
	key := quotation.QuoteCacheKey(tenant, p.Name, risk)
	_ = c.cacheSet(ctx, key, raw, ttl)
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

func (c *CachedQuoter) cacheGet(ctx context.Context, key string) ([]byte, error) {
	opCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	return c.store.Get(opCtx, key)
}

func (c *CachedQuoter) cacheSet(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	opCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	return c.store.Set(opCtx, key, value, ttl)
}
