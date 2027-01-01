package resilience

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/cache"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/partner"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/platform"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/quotation"
)

const (
	maxCacheTTLCeiling = 300 * time.Second
	cacheSource        = "cache"
	queriedAtLayout    = time.RFC3339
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
	now        func() time.Time
}

type recordedStateReader interface {
	RecordedBreakerState(partner string) string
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

// NewCachedQuoter builds the cache decorator. The Redis adapter owns the
// per-operation timeout; the decorator does not wrap the store context.
func NewCachedQuoter(next quotation.Quoter, store cache.Store, ttlCeiling time.Duration) (quotation.Quoter, error) {
	if next == nil {
		return nil, fmt.Errorf("cache next quoter is required")
	}
	if store == nil {
		return nil, fmt.Errorf("cache store is required")
	}
	if err := ValidateCacheTTLCeiling(ttlCeiling); err != nil {
		return nil, err
	}
	return &CachedQuoter{
		next:       next,
		store:      store,
		ttlCeiling: ttlCeiling,
		now:        time.Now,
	}, nil
}

func (c *CachedQuoter) Quote(ctx context.Context, p platform.Partner, request any) (partner.Quote, error) {
	ctx, span := startQuoteSpan(ctx, p.Name)
	defer span.End()

	if cached, hit, skipped := c.cachedQuote(ctx, p, request); skipped {
		setQuoteAttr(ctx, attrCacheResult("skipped"), attrShortCircuited(false))
		c.annotateBreakerState(ctx, p.Name)
		quote, err := c.next.Quote(ctx, p, request)
		if err == nil {
			c.storeQuote(ctx, p, request, quote)
		}
		return quote, err
	} else if hit {
		RecordCacheRequest(p.Name, "hit")
		setQuoteAttr(ctx, attrCacheResult("hit"), attrShortCircuited(false))
		c.annotateBreakerState(ctx, p.Name)
		return cached, nil
	}

	RecordCacheRequest(p.Name, "miss")
	setQuoteAttr(ctx, attrCacheResult("miss"))

	quote, err := c.next.Quote(ctx, p, request)
	if err == nil {
		c.storeQuote(ctx, p, request, quote)
	}
	return quote, err
}

func (c *CachedQuoter) annotateBreakerState(ctx context.Context, partnerName string) {
	if reader, ok := c.next.(recordedStateReader); ok {
		setQuoteAttr(ctx, attrBreakerState(State(reader.RecordedBreakerState(partnerName))))
	}
}

func (c *CachedQuoter) cachedQuote(ctx context.Context, p platform.Partner, request any) (partner.Quote, bool, bool) {
	tenant, risk, ok := quotation.CacheIdentity(request)
	if !ok || !quotation.CacheKeyAllowed(tenant, p.Name) {
		return partner.Quote{}, false, true
	}

	key := quotation.QuoteCacheKey(tenant, p.Name, risk)
	raw, err := c.store.Get(ctx, key)
	if err != nil {
		if !errors.Is(err, cache.ErrMiss) {
			RecordCacheError("get")
		}
		return partner.Quote{}, false, false
	}

	var entry cacheEntry
	if err := json.Unmarshal(raw, &entry); err != nil {
		return partner.Quote{}, false, false
	}
	if entry.QueriedAt == "" {
		return partner.Quote{}, false, false
	}

	quote := entry.Quote
	quote.Partner = p.Name
	quote.Source = cacheSource
	quote.OriginalQuoteID = entry.Quote.QuoteID
	quote.QueriedAt = entry.QueriedAt
	return quote, true, false
}

func (c *CachedQuoter) storeQuote(ctx context.Context, p platform.Partner, request any, quote partner.Quote) {
	tenant, risk, ok := quotation.CacheIdentity(request)
	if !ok || !quotation.CacheKeyAllowed(tenant, p.Name) {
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
	if err := c.store.Set(ctx, key, raw, ttl); err != nil {
		RecordCacheError("set")
		log.Printf("quotation-api: cache set failed partner=%s", p.Name)
	}
}

func cacheTTL(ceiling time.Duration, validForSeconds int64) time.Duration {
	if validForSeconds <= 0 {
		return 0
	}
	ceilingSeconds := int64(ceiling / time.Second)
	if ceilingSeconds <= 0 || validForSeconds > ceilingSeconds {
		return ceiling
	}
	return time.Duration(validForSeconds) * time.Second
}
