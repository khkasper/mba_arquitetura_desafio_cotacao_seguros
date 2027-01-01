package quotation

import (
	"context"
	"errors"
	"sort"
	"sync"
	"time"

	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/partner"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/platform"
)

const (
	reasonCircuitOpen   = "circuit_open"
	reasonTimeout       = "timeout"
	reasonUpstreamError = "upstream_error"
)

type Quoter interface {
	Quote(ctx context.Context, p platform.Partner, request any) (partner.Quote, error)
}

// Option configures a Service. Options are off unless passed to NewService.
type Option func(*Service)

type Service struct {
	partners []platform.Partner
	quoter   Quoter
	fallback bool
	cache    bool
	parallel bool
}

// partnerCall is one partner's collected quote or error. Serial and parallel
// collection both produce a slice in partner-list order so aggregation stays
// identical. ctxDone and reason are snapshotted when that partner's Quote
// returns, matching the original loop that inspected the context immediately.
type partnerCall struct {
	partner platform.Partner
	quote   partner.Quote
	err     error
	ctxDone bool
	reason  string
}

// NewService builds the aggregator. The two-argument call keeps the base
// serial, all-or-nothing behavior. WithCache, WithFallback, and WithParallel
// are off unless passed.
func NewService(partners []platform.Partner, quoter Quoter, opts ...Option) *Service {
	s := &Service{partners: partners, quoter: quoter}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s
}

// WithCache wraps the service quoter with a cache decorator. The wrap function
// is injected so quotation does not import resilience, which would create an
// import cycle.
func WithCache(wrap func(Quoter) Quoter) Option {
	return func(s *Service) {
		if wrap == nil {
			return
		}
		s.cache = true
		s.quoter = wrap(s.quoter)
	}
}

// WithFallback enables the partial-response contract. Without it, the first
// partner failure still aborts the quote.
func WithFallback() Option {
	return func(s *Service) {
		s.fallback = true
	}
}

// WithParallel queries every partner concurrently. It is off by default so the
// base path stays serial. Each call still uses the same quoter decorator chain
// and the same aggregation as the serial path.
func WithParallel() Option {
	return func(s *Service) {
		s.parallel = true
	}
}

// UnavailableError is returned when fallback is on and no partner produced an
// offer. The handler maps it to HTTP 503.
type UnavailableError struct {
	Missing []MissingPartner
}

func (e *UnavailableError) Error() string {
	return "no partner insurer available"
}

func (s *Service) Quote(ctx context.Context, tenant string, request Request) (Response, error) {
	start := time.Now()
	forPartner := PartnerRequest{Broker: tenant, Request: request}
	cacheSkipped := s.cacheLookupsSkipped(tenant)

	var results []partnerCall
	if s.parallel {
		results = s.quotePartnersParallel(ctx, forPartner)
	} else {
		results = s.quotePartnersSerial(ctx, forPartner)
	}
	return s.aggregatePartnerCalls(ctx, tenant, start, cacheSkipped, results)
}

// quotePartnersSerial calls partners in list order and stops at the first
// failure when fallback is off or the client context is done, matching the
// original serial path.
func (s *Service) quotePartnersSerial(ctx context.Context, forPartner PartnerRequest) []partnerCall {
	results := make([]partnerCall, 0, len(s.partners))
	for _, p := range s.partners {
		quote, err := s.quoter.Quote(ctx, p, forPartner)
		call := snapshotPartnerCall(ctx, p, quote, err)
		results = append(results, call)
		if err != nil && (call.ctxDone || !s.fallback) {
			break
		}
	}
	return results
}

// quotePartnersParallel calls every partner in its own goroutine with the
// request context, so resilience.quote spans are siblings under the root span.
// It waits for every call: one failure does not cancel the others.
func (s *Service) quotePartnersParallel(ctx context.Context, forPartner PartnerRequest) []partnerCall {
	results := make([]partnerCall, len(s.partners))
	panics := make([]any, len(s.partners))
	var wg sync.WaitGroup
	wg.Add(len(s.partners))
	for i, p := range s.partners {
		go func() {
			defer wg.Done()
			defer func() {
				if recovered := recover(); recovered != nil {
					panics[i] = recovered
				}
			}()
			quote, err := s.quoter.Quote(ctx, p, forPartner)
			results[i] = snapshotPartnerCall(ctx, p, quote, err)
		}()
	}
	wg.Wait()
	for _, recovered := range panics {
		if recovered != nil {
			panic(recovered)
		}
	}
	return results
}

func snapshotPartnerCall(ctx context.Context, p platform.Partner, quote partner.Quote, err error) partnerCall {
	call := partnerCall{
		partner: p,
		quote:   quote,
		err:     err,
		ctxDone: ctx.Err() != nil,
	}
	if err != nil {
		call.reason = missingReason(ctx, err)
	}
	return call
}

// aggregatePartnerCalls applies the shared fallback, sort, telemetry, and
// root-span rules to partner results collected in partner-list order.
func (s *Service) aggregatePartnerCalls(ctx context.Context, tenant string, start time.Time, cacheSkipped bool, results []partnerCall) (Response, error) {
	cacheHits := 0
	shortCircuits := 0

	quotes := make([]partner.Quote, 0, len(s.partners))
	missing := make([]MissingPartner, 0)
	for _, result := range results {
		if result.err != nil {
			if errors.Is(result.err, partner.ErrCircuitOpen) {
				shortCircuits++
			}
			if result.ctxDone || !s.fallback {
				annotateRootSpan(ctx, tenant, cacheHits, len(s.partners), shortCircuits, cacheSkipped, "", false)
				return Response{}, result.err
			}
			missing = append(missing, MissingPartner{Partner: result.partner.Name, Reason: result.reason})
			continue
		}
		if result.quote.Source == "cache" {
			cacheHits++
		}
		quotes = append(quotes, result.quote)
	}

	if s.fallback && len(quotes) == 0 {
		RecordQuotationResponse(outcomeRefused)
		annotateRootSpan(ctx, tenant, cacheHits, len(s.partners), shortCircuits, cacheSkipped, outcomeRefused, true)
		return Response{}, &UnavailableError{Missing: missing}
	}

	sort.Slice(quotes, func(i, j int) bool {
		return quotes[i].PremiumCents < quotes[j].PremiumCents
	})

	response := Response{
		TenantID:  tenant,
		Quotes:    quotes,
		ElapsedMs: time.Since(start).Milliseconds(),
	}
	outcome := outcomeComplete
	if s.fallback && len(missing) > 0 {
		response.Degraded = &Degraded{MissingPartners: missing}
		outcome = outcomePartial
	}
	RecordQuotationResponse(outcome)
	annotateRootSpan(ctx, tenant, cacheHits, len(s.partners), shortCircuits, cacheSkipped, outcome, false)
	return response, nil
}

// cacheLookupsSkipped is true when WithCache is off or CacheKeyAllowed rejects
// the tenant or any partner name (empty value or a colon), matching the cache.
func (s *Service) cacheLookupsSkipped(tenant string) bool {
	if !s.cache {
		return true
	}
	if len(s.partners) == 0 {
		return !CacheKeyAllowed(tenant, "partner")
	}
	for _, p := range s.partners {
		if !CacheKeyAllowed(tenant, p.Name) {
			return true
		}
	}
	return false
}

func missingReason(ctx context.Context, err error) string {
	if errors.Is(err, partner.ErrCircuitOpen) {
		return reasonCircuitOpen
	}
	if partner.Classify(ctx, err) == partner.OutcomeTimeout {
		return reasonTimeout
	}
	return reasonUpstreamError
}
