package quotation

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
)

// PartnerRequest is the payload sent to a partner. It is exported so the
// resilience cache decorator can read the broker and the normalized risk
// without depending on an unexported type (docs/sad.md §4.4).
type PartnerRequest struct {
	Broker string `json:"broker"`
	Request
}

// CacheIdentity returns the broker and risk carried by a partner request.
// The second result is false when request is not a PartnerRequest.
func CacheIdentity(request any) (tenant string, risk Request, ok bool) {
	switch typed := request.(type) {
	case PartnerRequest:
		return typed.Broker, typed.Request, true
	case *PartnerRequest:
		if typed == nil {
			return "", Request{}, false
		}
		return typed.Broker, typed.Request, true
	default:
		return "", Request{}, false
	}
}

// CacheKeyAllowed reports whether tenant and partner can appear in a cache key.
// A colon would make quote:v1:{tenant}:{partner}:... ambiguous, so the cache
// fails closed and skips both read and write.
func CacheKeyAllowed(tenant, partnerName string) bool {
	if tenant == "" || partnerName == "" {
		return false
	}
	return !strings.Contains(tenant, ":") && !strings.Contains(partnerName, ":")
}

// QuoteCacheKey builds quote:v1:{tenant}:{partner}:{sha256(normalized_risk)}.
// The tenant is used exactly as received. Risk fields are normalized the same
// way as Request.Normalize so equivalent plates share a key. Callers must
// check CacheKeyAllowed first.
// The hash is an unsalted SHA-256 per the SAD. Production hardening would use
// HMAC-SHA256 with a secret key so low-entropy documents cannot be brute-forced
// from keys.
func QuoteCacheKey(tenant, partnerName string, risk Request) string {
	sum := sha256.Sum256(canonicalRiskJSON(normalizeRisk(risk)))
	return "quote:v1:" + tenant + ":" + partnerName + ":" + hex.EncodeToString(sum[:])
}

func normalizeRisk(risk Request) Request {
	risk.Coverage = strings.TrimSpace(risk.Coverage)
	if risk.Coverage == "" {
		risk.Coverage = defaultCoverage
	}
	risk.Driver.Document = strings.TrimSpace(risk.Driver.Document)
	risk.Vehicle.Plate = strings.ToUpper(strings.TrimSpace(risk.Vehicle.Plate))
	risk.Vehicle.Model = strings.TrimSpace(risk.Vehicle.Model)
	return risk
}

// canonicalRisk is the field order declared in docs/sad.md §4.4.
type canonicalRisk struct {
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
}

func canonicalRiskJSON(risk Request) []byte {
	payload := canonicalRisk{Coverage: risk.Coverage}
	payload.Driver.Document = risk.Driver.Document
	payload.Driver.BirthYear = risk.Driver.BirthYear
	payload.Vehicle.Plate = risk.Vehicle.Plate
	payload.Vehicle.Model = risk.Vehicle.Model
	payload.Vehicle.Year = risk.Vehicle.Year
	payload.Vehicle.ValueCents = risk.Vehicle.ValueCents
	encoded, err := json.Marshal(payload)
	if err != nil {
		return []byte{}
	}
	return encoded
}
