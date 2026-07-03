package jurisdiction

import (
	"errors"
	"testing"
	"time"
)

func validCategoryMap() CategoryMap {
	return CategoryMap{
		"TELECOM_USAGE": CategoryRule{Components: []TaxComponent{{Name: "federal_excise", RateBps: 300}}},
		DefaultCategoryKey: CategoryRule{Components: []TaxComponent{{Name: "general_sales", RateBps: 500}}},
	}
}

func TestCategoryMap_Lookup(t *testing.T) {
	m := validCategoryMap()

	tests := []struct {
		name     string
		category string
		wantOK   bool
		wantLen  int
	}{
		{name: "exact match", category: "TELECOM_USAGE", wantOK: true, wantLen: 1},
		{name: "falls back to default for unknown category", category: "SMS_PREMIUM", wantOK: true, wantLen: 1},
		{name: "empty category falls back to default", category: "", wantOK: true, wantLen: 1},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rule, ok := m.Lookup(tt.category)
			if ok != tt.wantOK {
				t.Fatalf("Lookup(%q) ok = %v, want %v", tt.category, ok, tt.wantOK)
			}
			if ok && len(rule.Components) != tt.wantLen {
				t.Errorf("Lookup(%q) components len = %d, want %d", tt.category, len(rule.Components), tt.wantLen)
			}
		})
	}

	t.Run("no match and no default returns false", func(t *testing.T) {
		noDefault := CategoryMap{"TELECOM_USAGE": CategoryRule{Components: []TaxComponent{{Name: "x", RateBps: 100}}}}
		_, ok := noDefault.Lookup("UNKNOWN")
		if ok {
			t.Errorf("expected no match, got ok=true")
		}
	})

	t.Run("empty map returns false", func(t *testing.T) {
		var empty CategoryMap
		_, ok := empty.Lookup("ANYTHING")
		if ok {
			t.Errorf("expected no match on empty map")
		}
	})
}

func TestIsExternalProvider(t *testing.T) {
	tests := []struct {
		provider string
		want     bool
	}{
		{ProviderSureTax, true},
		{ProviderCereTax, true},
		{ProviderLocalTable, false},
		{ProviderManual, false},
		{ProviderInternal, false},
		{"UNKNOWN_PROVIDER", false},
		{"", false},
	}
	for _, tt := range tests {
		t.Run(tt.provider, func(t *testing.T) {
			if got := IsExternalProvider(tt.provider); got != tt.want {
				t.Errorf("IsExternalProvider(%q) = %v, want %v", tt.provider, got, tt.want)
			}
		})
	}
}

func TestJurisdictionPolicy_Validate(t *testing.T) {
	base := func() JurisdictionPolicy {
		return JurisdictionPolicy{
			TenantID:         "t1",
			JurisdictionCode: "US-CA",
			CountryCode:      "US",
			CurrencyCode:     "USD",
			ProviderName:     ProviderLocalTable,
			TaxCategoryMap:   validCategoryMap(),
		}
	}

	tests := []struct {
		name    string
		mutate  func(p *JurisdictionPolicy)
		wantErr error
	}{
		{name: "valid", mutate: func(p *JurisdictionPolicy) {}, wantErr: nil},
		{name: "missing tenant", mutate: func(p *JurisdictionPolicy) { p.TenantID = "" }, wantErr: ErrMissingTenantID},
		{name: "missing jurisdiction", mutate: func(p *JurisdictionPolicy) { p.JurisdictionCode = "" }, wantErr: ErrMissingJurisdiction},
		{name: "missing country", mutate: func(p *JurisdictionPolicy) { p.CountryCode = "" }, wantErr: ErrMissingCountry},
		{name: "missing currency", mutate: func(p *JurisdictionPolicy) { p.CurrencyCode = "" }, wantErr: ErrMissingCurrency},
		{name: "missing provider", mutate: func(p *JurisdictionPolicy) { p.ProviderName = "" }, wantErr: ErrMissingProvider},
		{name: "invalid provider", mutate: func(p *JurisdictionPolicy) { p.ProviderName = "BOGUS" }, wantErr: ErrInvalidProvider},
		{name: "empty category map", mutate: func(p *JurisdictionPolicy) { p.TaxCategoryMap = CategoryMap{} }, wantErr: ErrInvalidCategoryMap},
		{name: "nil category map", mutate: func(p *JurisdictionPolicy) { p.TaxCategoryMap = nil }, wantErr: ErrInvalidCategoryMap},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := base()
			tt.mutate(&p)
			err := p.Validate()
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("Validate() error = %v, want %v", err, tt.wantErr)
			}
		})
	}
}

func TestJurisdictionPolicy_Create(t *testing.T) {
	t.Run("valid create sets defaults", func(t *testing.T) {
		p := &JurisdictionPolicy{}
		err := p.Create("pol_1", "t1", "b1", "US-CA", "US", ProviderLocalTable, "v1", "USD", validCategoryMap())
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if p.Status != StatusDraft {
			t.Errorf("expected DRAFT status, got %s", p.Status)
		}
		if p.DataResidencyRegion != "us-east-1" {
			t.Errorf("expected default residency, got %s", p.DataResidencyRegion)
		}
		if p.RoundingPolicyID != "HALF_UP" {
			t.Errorf("expected default rounding policy, got %s", p.RoundingPolicyID)
		}
		if p.InvoiceLanguageCode != "en" || p.InvoiceLocaleCode != "en-US" {
			t.Errorf("expected default language/locale, got %s/%s", p.InvoiceLanguageCode, p.InvoiceLocaleCode)
		}
		if p.EffectiveFrom.IsZero() {
			t.Errorf("expected EffectiveFrom to be set")
		}
	})

	t.Run("preserves explicit overrides", func(t *testing.T) {
		p := &JurisdictionPolicy{DataResidencyRegion: "eu-west-1", RoundingPolicyID: "HALF_EVEN", InvoiceLanguageCode: "fr", InvoiceLocaleCode: "fr-FR"}
		if err := p.Create("pol_2", "t1", "b1", "FR", "FR", ProviderManual, "v1", "EUR", validCategoryMap()); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if p.DataResidencyRegion != "eu-west-1" || p.RoundingPolicyID != "HALF_EVEN" || p.InvoiceLanguageCode != "fr" || p.InvoiceLocaleCode != "fr-FR" {
			t.Errorf("expected overrides preserved, got %+v", p)
		}
	})

	t.Run("invalid input surfaces validation error", func(t *testing.T) {
		p := &JurisdictionPolicy{}
		err := p.Create("pol_3", "t1", "b1", "US-CA", "US", "INVALID_PROVIDER", "v1", "USD", validCategoryMap())
		if !errors.Is(err, ErrInvalidProvider) {
			t.Fatalf("expected ErrInvalidProvider, got %v", err)
		}
	})
}

func TestJurisdictionPolicy_ActivateSupersede_StateMachine(t *testing.T) {
	t.Run("draft to active succeeds", func(t *testing.T) {
		p := &JurisdictionPolicy{Status: StatusDraft}
		if err := p.Activate(); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if p.Status != StatusActive {
			t.Errorf("expected ACTIVE, got %s", p.Status)
		}
	})

	t.Run("active to superseded succeeds and sets effective_to", func(t *testing.T) {
		p := &JurisdictionPolicy{Status: StatusActive}
		before := time.Now().UTC()
		if err := p.Supersede(); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if p.Status != StatusSuperseded {
			t.Errorf("expected SUPERSEDED, got %s", p.Status)
		}
		if p.EffectiveTo == nil || p.EffectiveTo.Before(before) {
			t.Errorf("expected EffectiveTo to be set to now, got %v", p.EffectiveTo)
		}
	})

	t.Run("cannot activate an already active policy", func(t *testing.T) {
		p := &JurisdictionPolicy{Status: StatusActive}
		if err := p.Activate(); !errors.Is(err, ErrInvalidPolicyState) {
			t.Fatalf("expected ErrInvalidPolicyState, got %v", err)
		}
	})

	t.Run("cannot activate a superseded policy", func(t *testing.T) {
		p := &JurisdictionPolicy{Status: StatusSuperseded}
		if err := p.Activate(); !errors.Is(err, ErrInvalidPolicyState) {
			t.Fatalf("expected ErrInvalidPolicyState, got %v", err)
		}
	})

	t.Run("cannot supersede a draft policy directly", func(t *testing.T) {
		p := &JurisdictionPolicy{Status: StatusDraft}
		if err := p.Supersede(); !errors.Is(err, ErrInvalidPolicyState) {
			t.Fatalf("expected ErrInvalidPolicyState, got %v", err)
		}
	})

	t.Run("cannot supersede an already superseded policy", func(t *testing.T) {
		p := &JurisdictionPolicy{Status: StatusSuperseded}
		if err := p.Supersede(); !errors.Is(err, ErrInvalidPolicyState) {
			t.Fatalf("expected ErrInvalidPolicyState, got %v", err)
		}
	})

	t.Run("unknown status cannot transition anywhere", func(t *testing.T) {
		p := &JurisdictionPolicy{Status: "BOGUS"}
		if err := p.Activate(); !errors.Is(err, ErrInvalidPolicyState) {
			t.Fatalf("expected ErrInvalidPolicyState from unknown state, got %v", err)
		}
	})
}

func TestJurisdictionPolicy_UpdateDraft(t *testing.T) {
	t.Run("editable while draft, partial update preserves unset fields", func(t *testing.T) {
		p := &JurisdictionPolicy{
			Status:         StatusDraft,
			ProviderName:   ProviderLocalTable,
			PolicyVersion:  "v1",
			CurrencyCode:   "USD",
			TaxCategoryMap: validCategoryMap(),
			TenantID:       "t1",
			JurisdictionCode: "US-CA",
			CountryCode:    "US",
		}
		err := p.UpdateDraft("", "v2", "", nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if p.PolicyVersion != "v2" {
			t.Errorf("expected policy version updated to v2, got %s", p.PolicyVersion)
		}
		if p.ProviderName != ProviderLocalTable {
			t.Errorf("expected provider preserved, got %s", p.ProviderName)
		}
		if p.CurrencyCode != "USD" {
			t.Errorf("expected currency preserved, got %s", p.CurrencyCode)
		}
	})

	t.Run("cannot edit an active policy", func(t *testing.T) {
		p := &JurisdictionPolicy{Status: StatusActive}
		err := p.UpdateDraft("", "v2", "", nil)
		if !errors.Is(err, ErrPolicyNotEditable) {
			t.Fatalf("expected ErrPolicyNotEditable, got %v", err)
		}
	})

	t.Run("cannot edit a superseded policy", func(t *testing.T) {
		p := &JurisdictionPolicy{Status: StatusSuperseded}
		err := p.UpdateDraft("", "v2", "", nil)
		if !errors.Is(err, ErrPolicyNotEditable) {
			t.Fatalf("expected ErrPolicyNotEditable, got %v", err)
		}
	})

	t.Run("update that results in invalid state surfaces validation error", func(t *testing.T) {
		p := &JurisdictionPolicy{
			Status:           StatusDraft,
			TenantID:         "t1",
			JurisdictionCode: "US-CA",
			CountryCode:      "US",
			CurrencyCode:     "USD",
			ProviderName:     ProviderLocalTable,
			TaxCategoryMap:   validCategoryMap(),
		}
		err := p.UpdateDraft("BOGUS_PROVIDER", "", "", nil)
		if !errors.Is(err, ErrInvalidProvider) {
			t.Fatalf("expected ErrInvalidProvider, got %v", err)
		}
	})
}

// TestJurisdictionPolicy_PolicyVersionPinning ensures that mutating a policy's
// rule content (simulating a new rate) does not retroactively change a value
// captured earlier by reference/copy semantics — i.e. a decision that pinned a
// PolicyVersion string and a copy of the CategoryMap remains unaffected by
// later map mutation performed on the *same underlying map* is a known risk:
// this test documents that TaxCategoryMap is a reference type and callers
// must snapshot/copy it (or the PolicyVersion string) before allowing further
// draft edits, since UpdateDraft mutates the same map in place when the caller
// passes a nil categoryMap (preserving) vs a new map (replacing wholesale).
func TestJurisdictionPolicy_PolicyVersionPinning_ReplacingMapDoesNotMutateOldReference(t *testing.T) {
	p := &JurisdictionPolicy{
		Status:           StatusDraft,
		TenantID:         "t1",
		JurisdictionCode: "US-CA",
		CountryCode:      "US",
		CurrencyCode:     "USD",
		ProviderName:     ProviderLocalTable,
		TaxCategoryMap:   validCategoryMap(),
	}
	// Simulate a decision engine holding a reference to the original map/version.
	pinnedVersion := p.PolicyVersion
	pinnedMap := p.TaxCategoryMap

	newMap := CategoryMap{
		"TELECOM_USAGE": CategoryRule{Components: []TaxComponent{{Name: "federal_excise", RateBps: 999}}},
	}
	if err := p.UpdateDraft("", "v2", "", newMap); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if pinnedVersion == p.PolicyVersion {
		t.Errorf("expected pinned version snapshot to differ from updated live policy version")
	}
	// The old map reference the "decision" held must be unaffected because
	// UpdateDraft assigns a new map value rather than mutating in place.
	rule, ok := pinnedMap.Lookup("TELECOM_USAGE")
	if !ok || rule.Components[0].RateBps != 300 {
		t.Errorf("expected pinned map snapshot to retain original rate 300, got %+v (ok=%v)", rule, ok)
	}
}
