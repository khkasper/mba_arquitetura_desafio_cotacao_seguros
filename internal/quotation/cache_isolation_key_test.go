package quotation_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/quotation"
)

// premiumNeutralRequestFields lists exported Request fields that do not affect
// the partner premium. None exist today; a future non-pricing field belongs
// here so the reflection guard can skip it on purpose.
var premiumNeutralRequestFields = map[string]string{}

type premiumFieldMutation struct {
	name   string
	mutate func(*quotation.Request)
}

func premiumAffectingMutations() []premiumFieldMutation {
	return []premiumFieldMutation{
		{name: "coverage", mutate: func(r *quotation.Request) { r.Coverage = "third_party" }},
		{name: "driver.document", mutate: func(r *quotation.Request) { r.Driver.Document = "10987654321" }},
		{name: "driver.birth_year", mutate: func(r *quotation.Request) { r.Driver.BirthYear = 1990 }},
		{name: "vehicle.plate", mutate: func(r *quotation.Request) { r.Vehicle.Plate = "XYZ9Z99" }},
		{name: "vehicle.model", mutate: func(r *quotation.Request) { r.Vehicle.Model = "Onix 1.0" }},
		{name: "vehicle.year", mutate: func(r *quotation.Request) { r.Vehicle.Year = 2021 }},
		{name: "vehicle.value_cents", mutate: func(r *quotation.Request) { r.Vehicle.ValueCents = 8600000 }},
	}
}

func TestIsolationQuoteCacheKeyDiffersPerBrokerAndKeepsLiteralFormat(t *testing.T) {
	risk := isolationRisk()
	for _, partnerName := range []string{"partner-slow", "partner-flaky", "partner-degrading"} {
		keyA := quotation.QuoteCacheKey(isolationBrokerA, partnerName, risk)
		keyB := quotation.QuoteCacheKey(isolationBrokerB, partnerName, risk)

		if keyA == keyB {
			t.Fatalf("same body produced the same key for both brokers: %q", keyA)
		}
		assertKeyContainsBroker(t, keyA, isolationBrokerA)
		assertKeyContainsBroker(t, keyB, isolationBrokerB)
		if keyA != expectedIsolationKey(t, isolationBrokerA, partnerName, risk) {
			t.Errorf("broker A key %q, want %q", keyA, expectedIsolationKey(t, isolationBrokerA, partnerName, risk))
		}
		if keyB != expectedIsolationKey(t, isolationBrokerB, partnerName, risk) {
			t.Errorf("broker B key %q, want %q", keyB, expectedIsolationKey(t, isolationBrokerB, partnerName, risk))
		}
		if strings.Contains(keyA, isolationBrokerB) {
			t.Errorf("broker A key %q contains corretora-b", keyA)
		}
		if strings.Contains(keyB, isolationBrokerA) {
			t.Errorf("broker B key %q contains corretora-a", keyB)
		}
	}
}

func TestIsolationCoverageNormalizationMatchesTheCode(t *testing.T) {
	// Request.Normalize and QuoteCacheKey both trim coverage and default an
	// empty value to "comprehensive". Plan #21 expects empty and
	// "comprehensive" to share a key, and "third_party" to differ.
	empty := isolationRisk()
	empty.Coverage = ""
	blank := isolationRisk()
	blank.Coverage = "   "
	comprehensive := isolationRisk()
	comprehensive.Coverage = "comprehensive"
	thirdParty := isolationRisk()
	thirdParty.Coverage = "third_party"

	emptyKey := quotation.QuoteCacheKey(isolationBrokerA, "partner-slow", empty)
	blankKey := quotation.QuoteCacheKey(isolationBrokerA, "partner-slow", blank)
	comprehensiveKey := quotation.QuoteCacheKey(isolationBrokerA, "partner-slow", comprehensive)
	thirdPartyKey := quotation.QuoteCacheKey(isolationBrokerA, "partner-slow", thirdParty)

	if emptyKey != comprehensiveKey {
		t.Fatalf("empty coverage key %q, want the same key as comprehensive %q", emptyKey, comprehensiveKey)
	}
	if blankKey != comprehensiveKey {
		t.Fatalf("whitespace coverage key %q, want the same key as comprehensive %q", blankKey, comprehensiveKey)
	}
	if thirdPartyKey == comprehensiveKey {
		t.Fatalf("third_party produced the same key as comprehensive: %q", thirdPartyKey)
	}
	if emptyKey != expectedIsolationKey(t, isolationBrokerA, "partner-slow", comprehensive) {
		t.Errorf("empty coverage key %q does not match the independently hashed comprehensive risk", emptyKey)
	}
	if thirdPartyKey != expectedIsolationKey(t, isolationBrokerA, "partner-slow", thirdParty) {
		t.Errorf("third_party key %q, want %q", thirdPartyKey, expectedIsolationKey(t, isolationBrokerA, "partner-slow", thirdParty))
	}
}

func TestIsolationAnyPremiumAffectingFieldChangesTheHash(t *testing.T) {
	base := isolationRisk()
	baseKey := quotation.QuoteCacheKey(isolationBrokerA, "partner-slow", base)
	_, _, baseHash := parseIsolationKey(t, baseKey)

	assertPremiumMutationTableCoversRequest(t)

	for _, tc := range premiumAffectingMutations() {
		t.Run(tc.name, func(t *testing.T) {
			changed := base
			tc.mutate(&changed)
			got := quotation.QuoteCacheKey(isolationBrokerA, "partner-slow", changed)
			_, _, gotHash := parseIsolationKey(t, got)
			if gotHash == baseHash {
				t.Fatalf("changing %s left the hash unchanged: %s", tc.name, gotHash)
			}
			if got == baseKey {
				t.Fatalf("changing %s left the key unchanged: %s", tc.name, got)
			}
			if got != expectedIsolationKey(t, isolationBrokerA, "partner-slow", changed) {
				t.Errorf("changed key %q, want independently computed %q", got, expectedIsolationKey(t, isolationBrokerA, "partner-slow", changed))
			}
		})
	}
}

func TestIsolationPremiumMutationTableCoversEveryRequestField(t *testing.T) {
	assertPremiumMutationTableCoversRequest(t)
}

func assertPremiumMutationTableCoversRequest(t *testing.T) {
	t.Helper()
	covered := make(map[string]struct{})
	for _, tc := range premiumAffectingMutations() {
		covered[tc.name] = struct{}{}
	}

	for _, field := range exportedRequestFieldPaths(reflect.TypeOf(quotation.Request{}), "") {
		if reason, excluded := premiumNeutralRequestFields[field]; excluded {
			if reason == "" {
				t.Errorf("premium-neutral field %s needs a comment explaining why it does not affect the premium", field)
			}
			continue
		}
		if _, ok := covered[field]; !ok {
			t.Errorf("exported Request field %s is missing from the premium-affecting mutation table", field)
		}
	}
}

func exportedRequestFieldPaths(typ reflect.Type, prefix string) []string {
	// Descend into pointer-to-struct fields as well as struct fields so a
	// future *Driver or *Vehicle on Request cannot hide nested premium inputs.
	for typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	var fields []string
	for i := 0; i < typ.NumField(); i++ {
		field := typ.Field(i)
		if !field.IsExported() {
			continue
		}
		name := jsonFieldName(field)
		path := name
		if prefix != "" {
			path = prefix + "." + name
		}
		fieldType := field.Type
		for fieldType.Kind() == reflect.Pointer {
			fieldType = fieldType.Elem()
		}
		if fieldType.Kind() == reflect.Struct {
			fields = append(fields, exportedRequestFieldPaths(fieldType, path)...)
			continue
		}
		fields = append(fields, path)
	}
	return fields
}

func jsonFieldName(field reflect.StructField) string {
	tag := field.Tag.Get("json")
	if tag == "" || tag == "-" {
		return strings.ToLower(field.Name)
	}
	name, _, _ := strings.Cut(tag, ",")
	if name == "" {
		return strings.ToLower(field.Name)
	}
	return name
}

func TestIsolationQuoteCacheKeyKeepsTenantCaseVerbatim(t *testing.T) {
	// docs/sad.md requires an exact tenant match, without normalization.
	risk := isolationRisk()
	partnerName := "partner-slow"
	mixed := quotation.QuoteCacheKey("Corretora-A", partnerName, risk)
	lower := quotation.QuoteCacheKey("corretora-a", partnerName, risk)

	if mixed == lower {
		t.Fatalf("tenant case was normalized: %q", mixed)
	}
	mixedTenant, _, _ := parseIsolationKey(t, mixed)
	lowerTenant, _, _ := parseIsolationKey(t, lower)
	if mixedTenant != "Corretora-A" {
		t.Fatalf("mixed-case key tenant %q, want verbatim Corretora-A", mixedTenant)
	}
	if lowerTenant != "corretora-a" {
		t.Fatalf("lowercase key tenant %q, want verbatim corretora-a", lowerTenant)
	}
	if mixed != expectedIsolationKey(t, "Corretora-A", partnerName, risk) {
		t.Errorf("mixed-case key %q, want %q", mixed, expectedIsolationKey(t, "Corretora-A", partnerName, risk))
	}
	if lower != expectedIsolationKey(t, "corretora-a", partnerName, risk) {
		t.Errorf("lowercase key %q, want %q", lower, expectedIsolationKey(t, "corretora-a", partnerName, risk))
	}
}

func TestIsolationCacheKeyHidesDocumentAndPlate(t *testing.T) {
	risk := isolationRisk()
	for _, tenant := range []string{isolationBrokerA, isolationBrokerB} {
		for _, partnerName := range []string{"partner-slow", "partner-flaky", "partner-degrading"} {
			key := quotation.QuoteCacheKey(tenant, partnerName, risk)
			assertKeyHidesPII(t, key, risk.Driver.Document, risk.Vehicle.Plate)
			assertKeyHidesPII(t, key, risk.Driver.Document, "abc1d23")
		}
	}
}
