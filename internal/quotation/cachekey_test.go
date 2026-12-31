package quotation

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"testing"

	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/partner"
)

func TestQuoteCacheKeyMatchesTheSADFormat(t *testing.T) {
	risk := validRequest()
	got := QuoteCacheKey("corretora-a", "partner-slow", risk)

	canonical, err := json.Marshal(struct {
		Coverage string `json:"coverage"`
		Driver   struct {
			Document  string `json:"document"`
			BirthYear int    `json:"birth_year"`
		} `json:"driver"`
		Vehicle struct {
			Plate      string `json:"plate"`
			Model      string `json:"model"`
			Year       int    `json:"year"`
			ValueCents int64  `json:"value_cents"`
		} `json:"vehicle"`
	}{
		Coverage: "comprehensive",
		Driver: struct {
			Document  string `json:"document"`
			BirthYear int    `json:"birth_year"`
		}{Document: "12345678901", BirthYear: 1988},
		Vehicle: struct {
			Plate      string `json:"plate"`
			Model      string `json:"model"`
			Year       int    `json:"year"`
			ValueCents int64  `json:"value_cents"`
		}{Plate: "ABC1D23", Model: "Gol 1.0", Year: 2020, ValueCents: 8500000},
	})
	if err != nil {
		t.Fatalf("canonical json: %v", err)
	}
	sum := sha256.Sum256(canonical)
	want := "quote:v1:corretora-a:partner-slow:" + hex.EncodeToString(sum[:])
	if got != want {
		t.Fatalf("key %q, want %q", got, want)
	}
}

func TestQuoteCacheKeyIsolatesBrokers(t *testing.T) {
	risk := validRequest()
	a := QuoteCacheKey("corretora-a", "partner-slow", risk)
	b := QuoteCacheKey("corretora-b", "partner-slow", risk)
	if a == b {
		t.Fatalf("different brokers produced the same key %q", a)
	}
}

func TestQuoteCacheKeyNormalizesPlateAndCoverage(t *testing.T) {
	messy := Request{
		Driver:   Driver{Document: "  12345678901 ", BirthYear: 1988},
		Vehicle:  Vehicle{Plate: " abc1d23 ", Model: " Gol 1.0 ", Year: 2020, ValueCents: 8500000},
		Coverage: "",
	}
	clean := validRequest()
	if QuoteCacheKey("corretora-a", "partner-flaky", messy) != QuoteCacheKey("corretora-a", "partner-flaky", clean) {
		t.Fatal("abc1d23 and ABC1D23 with surrounding spaces must share a cache key")
	}
}

func TestCacheKeyAllowedRejectsColonInTenantOrPartner(t *testing.T) {
	if !CacheKeyAllowed("corretora-a", "partner-slow") {
		t.Fatal("plain tenant and partner must be allowed")
	}
	if CacheKeyAllowed("corretora:a", "partner-slow") {
		t.Fatal("tenant containing ':' must be rejected")
	}
	if CacheKeyAllowed("corretora-a", "partner:slow") {
		t.Fatal("partner containing ':' must be rejected")
	}
	if CacheKeyAllowed("", "partner-slow") {
		t.Fatal("empty tenant must be rejected")
	}
}

func TestCacheIdentityReadsTheExportedPartnerRequest(t *testing.T) {
	req := PartnerRequest{Broker: "corretora-a", Request: validRequest()}
	tenant, risk, ok := CacheIdentity(req)
	if !ok {
		t.Fatal("PartnerRequest was not recognized")
	}
	if tenant != "corretora-a" {
		t.Errorf("tenant %q, want corretora-a", tenant)
	}
	if risk.Vehicle.Plate != "ABC1D23" {
		t.Errorf("plate %q, want ABC1D23", risk.Vehicle.Plate)
	}
}

func TestNewServiceTwoArgumentCallKeepsAllOrNothing(t *testing.T) {
	quoter := &fakeQuoter{premiums: defaultPremiums(), failOn: "partner-flaky"}
	_, err := NewService(threePartners, quoter).Quote(context.Background(), "corretora-a", validRequest())
	if err == nil {
		t.Fatal("two-argument NewService must keep all-or-nothing behavior")
	}
}

func TestLiveQuoteJSONOmitsCacheFields(t *testing.T) {
	quote := partner.Quote{
		Partner:         "partner-slow",
		QuoteID:         "q-1",
		PremiumCents:    123456,
		Currency:        "BRL",
		CoverageCents:   5000000,
		ValidForSeconds: 300,
	}
	raw, err := json.Marshal(quote)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	for _, field := range []string{"source", "original_quote_id", "queried_at"} {
		if _, ok := body[field]; ok {
			t.Errorf("live quote JSON includes %s: %s", field, raw)
		}
	}
}
