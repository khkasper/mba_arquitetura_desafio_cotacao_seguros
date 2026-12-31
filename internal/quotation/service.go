package quotation

import (
	"context"
	"sort"
	"time"

	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/partner"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/platform"
)

type Quoter interface {
	Quote(ctx context.Context, p platform.Partner, request any) (partner.Quote, error)
}

// Option configures a Service. Options are off unless passed to NewService.
type Option func(*Service)

type Service struct {
	partners []platform.Partner
	quoter   Quoter
}

// NewService builds the aggregator. The two-argument call keeps the base
// serial, all-or-nothing behavior. WithCache is off unless passed.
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
		s.quoter = wrap(s.quoter)
	}
}

func (s *Service) Quote(ctx context.Context, tenant string, request Request) (Response, error) {
	start := time.Now()
	forPartner := PartnerRequest{Broker: tenant, Request: request}

	quotes := make([]partner.Quote, 0, len(s.partners))
	for _, p := range s.partners {
		quote, err := s.quoter.Quote(ctx, p, forPartner)
		if err != nil {
			return Response{}, err
		}
		quotes = append(quotes, quote)
	}

	sort.Slice(quotes, func(i, j int) bool {
		return quotes[i].PremiumCents < quotes[j].PremiumCents
	})

	return Response{
		TenantID:  tenant,
		Quotes:    quotes,
		ElapsedMs: time.Since(start).Milliseconds(),
	}, nil
}
