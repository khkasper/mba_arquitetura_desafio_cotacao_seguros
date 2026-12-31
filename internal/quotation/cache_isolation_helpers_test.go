package quotation_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/cache"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/partner"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/platform"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/quotation"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/resilience"
)

const (
	isolationBrokerA = "corretora-a"
	isolationBrokerB = "corretora-b"
	isolationTTL     = 300 * time.Second
)

var isolationPartners = []platform.Partner{
	{Name: "partner-slow", BaseURL: "http://slow"},
	{Name: "partner-flaky", BaseURL: "http://flaky"},
	{Name: "partner-degrading", BaseURL: "http://degrading"},
}

var isolationEnabledTenants = []string{isolationBrokerA, isolationBrokerB}

var isolationKeyPattern = regexp.MustCompile(`^quote:v1:([^:]+):([^:]+):([0-9a-f]{64})$`)

// isolationServiceMode is one Service aggregation path that must keep
// per-broker cache isolation. Plan #25 can append a parallel constructor
// here without rewriting the scenarios.
type isolationServiceMode struct {
	name string
	opts func(wrap func(quotation.Quoter) quotation.Quoter) []quotation.Option
}

func isolationServiceModes() []isolationServiceMode {
	return []isolationServiceMode{
		{
			name: "serial",
			opts: func(wrap func(quotation.Quoter) quotation.Quoter) []quotation.Option {
				return []quotation.Option{quotation.WithCache(wrap)}
			},
		},
	}
}

func forEachIsolationMode(t *testing.T, fn func(t *testing.T, mode isolationServiceMode)) {
	t.Helper()
	for _, mode := range isolationServiceModes() {
		mode := mode
		t.Run(mode.name, func(t *testing.T) {
			fn(t, mode)
		})
	}
}

func isolationRisk() quotation.Request {
	r := quotation.Request{
		Driver:   quotation.Driver{Document: "12345678901", BirthYear: 1988},
		Vehicle:  quotation.Vehicle{Plate: "ABC1D23", Model: "Gol 1.0", Year: 2020, ValueCents: 8500000},
		Coverage: "comprehensive",
	}
	if err := r.Normalize(); err != nil {
		panic(err)
	}
	return r
}

func isolationBody(coverage string) string {
	return fmt.Sprintf(`{
  "driver": {"document": "12345678901", "birth_year": 1988},
  "vehicle": {"plate": "abc1d23", "model": "Gol 1.0", "year": 2020, "value_cents": 8500000},
  "coverage": %q
}`, coverage)
}

func isolationBodyWithoutCoverage() string {
	return `{
  "driver": {"document": "12345678901", "birth_year": 1988},
  "vehicle": {"plate": "abc1d23", "model": "Gol 1.0", "year": 2020, "value_cents": 8500000}
}`
}

// countingStore records every Get and Set so isolation tests can prove that
// a rejected tenant never touches the cache. It is safe for concurrent use
// so plan #25 can reuse it with a parallel Service option.
type countingStore struct {
	mu      sync.Mutex
	inner   cache.Store
	gets    int
	sets    int
	getKeys []string
	setKeys []string
}

func newCountingStore(inner cache.Store) *countingStore {
	return &countingStore{inner: inner}
}

func (s *countingStore) Get(ctx context.Context, key string) ([]byte, error) {
	s.mu.Lock()
	s.gets++
	s.getKeys = append(s.getKeys, key)
	s.mu.Unlock()
	return s.inner.Get(ctx, key)
}

func (s *countingStore) Set(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	s.mu.Lock()
	s.sets++
	s.setKeys = append(s.setKeys, key)
	s.mu.Unlock()
	return s.inner.Set(ctx, key, value, ttl)
}

func (s *countingStore) getCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.gets
}

func (s *countingStore) setCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sets
}

func (s *countingStore) writtenKeys() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, len(s.setKeys))
	copy(out, s.setKeys)
	return out
}

func (s *countingStore) readKeys() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, len(s.getKeys))
	copy(out, s.getKeys)
	return out
}

func (s *countingStore) uniqueWrittenKeys() []string {
	seen := make(map[string]struct{})
	var keys []string
	for _, key := range s.writtenKeys() {
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		keys = append(keys, key)
	}
	return keys
}

// brokerPremiumQuoter returns a distinct premium per broker so a leaked cache
// entry is visible in the HTTP/service response. It never sleeps.
type brokerPremiumQuoter struct {
	mu       sync.Mutex
	calls    []isolationCall
	premiums map[string]map[string]int64
}

type isolationCall struct {
	partner string
	broker  string
}

func newBrokerPremiumQuoter() *brokerPremiumQuoter {
	return &brokerPremiumQuoter{
		premiums: map[string]map[string]int64{
			isolationBrokerA: {
				"partner-slow":      180000,
				"partner-flaky":     90000,
				"partner-degrading": 120000,
			},
			isolationBrokerB: {
				"partner-slow":      280000,
				"partner-flaky":     190000,
				"partner-degrading": 220000,
			},
		},
	}
}

func (q *brokerPremiumQuoter) Quote(_ context.Context, p platform.Partner, request any) (partner.Quote, error) {
	broker, _, ok := quotation.CacheIdentity(request)
	if !ok {
		return partner.Quote{}, fmt.Errorf("partner request is not a quotation.PartnerRequest")
	}

	q.mu.Lock()
	defer q.mu.Unlock()
	q.calls = append(q.calls, isolationCall{partner: p.Name, broker: broker})

	premium, found := q.premiums[broker][p.Name]
	if !found {
		// Fail-closed tenant cases still need a live partner quote so the
		// test can prove the partners were called while the cache stayed idle.
		if byPartner, ok := q.premiums[isolationBrokerA]; ok {
			premium, found = byPartner[p.Name]
		}
	}
	if !found {
		return partner.Quote{}, fmt.Errorf("no premium for broker %q partner %q", broker, p.Name)
	}
	return partner.Quote{
		Partner:         p.Name,
		QuoteID:         p.Name + "-" + broker,
		PremiumCents:    premium,
		Currency:        "BRL",
		CoverageCents:   5000000,
		ValidForSeconds: 300,
	}, nil
}

func (q *brokerPremiumQuoter) callCount() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.calls)
}

func (q *brokerPremiumQuoter) callsForBroker(broker string) int {
	q.mu.Lock()
	defer q.mu.Unlock()
	n := 0
	for _, call := range q.calls {
		if call.broker == broker {
			n++
		}
	}
	return n
}

func newIsolationClock() time.Time {
	return time.Unix(1_700_000_000, 0).UTC()
}

func newCachedIsolationService(t *testing.T, quoter quotation.Quoter, store cache.Store, mode isolationServiceMode) *quotation.Service {
	t.Helper()
	wrap := func(q quotation.Quoter) quotation.Quoter {
		cached, err := resilience.NewCachedQuoter(q, store, isolationTTL)
		if err != nil {
			t.Fatalf("NewCachedQuoter: %v", err)
		}
		return cached
	}
	return quotation.NewService(isolationPartners, quoter, mode.opts(wrap)...)
}

func premiumsByPartner(quotes []partner.Quote) map[string]int64 {
	out := make(map[string]int64, len(quotes))
	for _, quote := range quotes {
		out[quote.Partner] = quote.PremiumCents
	}
	return out
}

func assertLivePremiums(t *testing.T, quotes []partner.Quote, want map[string]int64, broker string) {
	t.Helper()
	if len(quotes) != len(isolationPartners) {
		t.Fatalf("%s: %d quotes, want %d", broker, len(quotes), len(isolationPartners))
	}
	got := premiumsByPartner(quotes)
	for _, p := range isolationPartners {
		if got[p.Name] != want[p.Name] {
			t.Errorf("%s partner %s premium %d, want %d", broker, p.Name, got[p.Name], want[p.Name])
		}
	}
	for _, quote := range quotes {
		if quote.Source == "cache" {
			t.Errorf("%s partner %s was served from cache: %+v", broker, quote.Partner, quote)
		}
		if quote.QuoteID != quote.Partner+"-"+broker {
			t.Errorf("%s partner %s quote_id %q, want live id for that broker", broker, quote.Partner, quote.QuoteID)
		}
	}
}

func parseIsolationKey(t *testing.T, key string) (tenant, partnerName, hash string) {
	t.Helper()
	match := isolationKeyPattern.FindStringSubmatch(key)
	if match == nil {
		t.Fatalf("key %q does not match quote:v1:{tenant}:{partner}:{sha256 hex}", key)
	}
	return match[1], match[2], match[3]
}

func assertKeyContainsBroker(t *testing.T, key, tenant string) {
	t.Helper()
	gotTenant, partnerName, hash := parseIsolationKey(t, key)
	if gotTenant != tenant {
		t.Fatalf("key %q tenant %q, want %q", key, gotTenant, tenant)
	}
	if partnerName == "" || hash == "" {
		t.Fatalf("key %q is missing partner or hash", key)
	}
	wantPrefix := "quote:v1:" + tenant + ":" + partnerName + ":"
	if !strings.HasPrefix(key, wantPrefix) {
		t.Fatalf("key %q, want prefix %q", key, wantPrefix)
	}
}

func independentNormalizedHash(t *testing.T, risk quotation.Request) string {
	t.Helper()
	normalized := risk
	if err := normalized.Normalize(); err != nil {
		t.Fatalf("Normalize: %v", err)
	}
	payload := struct {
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
	}{Coverage: normalized.Coverage}
	payload.Driver.Document = normalized.Driver.Document
	payload.Driver.BirthYear = normalized.Driver.BirthYear
	payload.Vehicle.Plate = normalized.Vehicle.Plate
	payload.Vehicle.Model = normalized.Vehicle.Model
	payload.Vehicle.Year = normalized.Vehicle.Year
	payload.Vehicle.ValueCents = normalized.Vehicle.ValueCents

	encoded, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("canonical json: %v", err)
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

func expectedIsolationKey(t *testing.T, tenant, partnerName string, risk quotation.Request) string {
	t.Helper()
	return "quote:v1:" + tenant + ":" + partnerName + ":" + independentNormalizedHash(t, risk)
}

func assertKeysMatchLiteralFormat(t *testing.T, keys []string, tenant string, risk quotation.Request) {
	t.Helper()
	if len(keys) != len(isolationPartners) {
		t.Fatalf("tenant %s wrote %d keys, want %d: %v", tenant, len(keys), len(isolationPartners), keys)
	}
	seenPartners := make(map[string]string, len(keys))
	for _, key := range keys {
		assertKeyContainsBroker(t, key, tenant)
		_, partnerName, hash := parseIsolationKey(t, key)
		want := expectedIsolationKey(t, tenant, partnerName, risk)
		if key != want {
			t.Errorf("key %q, want literal %q", key, want)
		}
		if hash != independentNormalizedHash(t, risk) {
			t.Errorf("key %q hash %q, want independently computed sha256", key, hash)
		}
		if _, dup := seenPartners[partnerName]; dup {
			t.Errorf("duplicate cache key for partner %s: %v", partnerName, keys)
		}
		seenPartners[partnerName] = key
	}
	for _, p := range isolationPartners {
		if _, ok := seenPartners[p.Name]; !ok {
			t.Errorf("missing cache key for partner %s: %v", p.Name, keys)
		}
	}
}

func assertKeyHidesPII(t *testing.T, key, document, plate string) {
	t.Helper()
	if strings.Contains(key, document) {
		t.Errorf("key %q contains the document in clear text", key)
	}
	if strings.Contains(key, plate) {
		t.Errorf("key %q contains the plate in clear text", key)
	}
	if strings.Contains(strings.ToUpper(key), strings.ToUpper(plate)) {
		t.Errorf("key %q contains the plate in clear text (case-insensitive)", key)
	}
}
