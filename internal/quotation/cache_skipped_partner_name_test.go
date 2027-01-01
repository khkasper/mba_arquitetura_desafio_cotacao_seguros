package quotation

import (
	"context"
	"testing"

	"go.opentelemetry.io/otel"

	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/platform"
)

// TestRootCacheSkippedWhenPartnerNameIsRejected covers the partner-name check in
// cacheLookupsSkipped: with the cache enabled and a valid tenant, a partner name
// that CacheKeyAllowed rejects (a colon) makes the root span
// report cache.skipped=true, matching the cache decorator, which skips both read
// and write for that partner.
func TestRootCacheSkippedWhenPartnerNameIsRejected(t *testing.T) {
	cases := []struct {
		name     string
		partners []platform.Partner
		want     bool
	}{
		{"valid partner names", threePartners, false},
		{"partner name with a colon", []platform.Partner{
			{Name: "partner-slow", BaseURL: "http://slow"},
			{Name: "partner:flaky", BaseURL: "http://flaky"},
			{Name: "partner-degrading", BaseURL: "http://degrading"},
		}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			recorder := installRootTracer(t)
			svc := NewService(tc.partners, &fakeQuoter{premiums: defaultPremiums()}, WithCache(func(q Quoter) Quoter {
				return q
			}))

			ctx, span := otel.Tracer("test").Start(context.Background(), "POST /quotes")
			_, err := svc.Quote(ctx, "corretora-a", validRequest())
			span.End()
			if err != nil {
				t.Fatalf("Quote: %v", err)
			}

			root := endedRoot(t, recorder, "POST /quotes")
			got, ok := spanHasAttr(root, "cache.skipped")
			if !ok {
				t.Fatal("cache.skipped missing")
			}
			if got.AsBool() != tc.want {
				t.Fatalf("cache.skipped=%v, want %v", got.AsBool(), tc.want)
			}
		})
	}
}
