package quotation

import (
	"context"
	"errors"
	"sort"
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
}

// NewService builds the aggregator. The two-argument call keeps the base
// serial, all-or-nothing behavior. WithCache and WithFallback are off unless passed.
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
	cacheHits := 0
	shortCircuits := 0

	quotes := make([]partner.Quote, 0, len(s.partners))
	missing := make([]MissingPartner, 0)
	for _, p := range s.partners {
		quote, err := s.quoter.Quote(ctx, p, forPartner)
		if err != nil {
			if errors.Is(err, partner.ErrCircuitOpen) {
				shortCircuits++
			}
			if ctx.Err() != nil || !s.fallback {
				annotateRootSpan(ctx, tenant, cacheHits, len(s.partners), shortCircuits, cacheSkipped, "", false)
				return Response{}, err
			}
			missing = append(missing, MissingPartner{Partner: p.Name, Reason: missingReason(ctx, err)})
			continue
		}
		if quote.Source == "cache" {
			cacheHits++
		}
		quotes = append(quotes, quote)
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
