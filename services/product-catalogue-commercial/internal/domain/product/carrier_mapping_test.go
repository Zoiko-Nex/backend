package product

import (
	"errors"
	"reflect"
	"testing"
	"time"
)

// Issue #226 domain tests. Every code and reference here is synthetic; none is
// a real carrier or billing code.

const (
	testCarrier = "SYN-CARRIER-CODE-A"
	testBilling = "SYN-BILLING-CODE-A"
	testActor   = "user-synthetic-1"
)

var testAt = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

func newAddon(t *testing.T) *Product {
	t.Helper()
	p := &Product{}
	if _, err := p.Create("prod-1", "tenant-1", "brand-1", "GB", "GB-ENG",
		"Synthetic add-on", "ADDON", "RECURRING", "FLAT", "GBP", "STANDARD",
		"cv-1", "pv-1", "", "", testAt); err != nil {
		t.Fatalf("create: %v", err)
	}
	return p
}

// fullyApproved records all four facts on p.
func fullyApproved(t *testing.T, p *Product) {
	t.Helper()
	steps := []func() (*ProductEvent, error){
		func() (*ProductEvent, error) { return p.RecordCarrierMapping("DXT0001", testCarrier, testBilling) },
		func() (*ProductEvent, error) { return p.RecordCarrierProof("proof-ref-1", testActor, testAt) },
		func() (*ProductEvent, error) { return p.VerifyCarrierMapping(testActor, testAt) },
		func() (*ProductEvent, error) { return p.RecordEndToEndTest("PASSED", "e2e-ref-1", testActor, testAt) },
		func() (*ProductEvent, error) { return p.RecordCommercialApproval("approval-ref-1", testActor, testAt) },
	}
	for i, s := range steps {
		if _, err := s(); err != nil {
			t.Fatalf("step %d: %v", i, err)
		}
	}
}

func TestNewProductDefaultsToUnmappedAndUnsellable(t *testing.T) {
	p := newAddon(t)
	if p.Mapping.State != MappingUnmapped {
		t.Fatalf("state = %q, want UNMAPPED", p.Mapping.State)
	}
	if p.Mapping.EndToEndResult != EndToEndNotRun {
		t.Fatalf("e2e = %q, want NOT_RUN", p.Mapping.EndToEndResult)
	}
	if p.Mapping.Sellable() {
		t.Fatal("a new product must not be sellable")
	}
	want := []string{ConditionCarrierMapping, ConditionCarrierProof, ConditionMappingVerified, ConditionEndToEndTest, ConditionCommercialApproval}
	if got := p.Mapping.MissingConditions(); !reflect.DeepEqual(got, want) {
		t.Fatalf("missing = %v, want %v", got, want)
	}
	if p.Mapping.CarrierCode != "" || p.Mapping.BillingCode != "" || p.Mapping.InternalSKU != "" {
		t.Fatal("no code or SKU may be inferred for a new product")
	}
}

func TestZeroValueMappingIsUnsellable(t *testing.T) {
	if (CarrierMapping{}).Sellable() {
		t.Fatal("a zero mapping must not be sellable")
	}
}

func TestFullyApprovedMappingIsSellable(t *testing.T) {
	p := newAddon(t)
	fullyApproved(t, p)
	if !p.Mapping.Sellable() {
		t.Fatalf("fully approved mapping must be sellable; missing %v", p.Mapping.MissingConditions())
	}
	if p.Mapping.State != MappingVerified {
		t.Fatalf("state = %q", p.Mapping.State)
	}
	if p.Mapping.InternalSKU != "DXT0001" || p.Mapping.CarrierCode != testCarrier || p.Mapping.BillingCode != testBilling {
		t.Fatal("sku, carrier and billing codes must be stored separately, exactly as given")
	}
}

func TestStoredSellableFalseOverridesDomain(t *testing.T) {
	p := newAddon(t)
	fullyApproved(t, p)
	f := false
	p.Mapping.StoredSellable = &f
	if p.Mapping.Sellable() {
		t.Fatal("a database sellable=false must refuse the sale")
	}
}

func TestEachMissingConditionPreventsSelling(t *testing.T) {
	cases := []struct {
		name string
		want []string
		run  func(t *testing.T, p *Product)
	}{
		{"missing carrier proof", []string{ConditionCarrierProof, ConditionMappingVerified}, func(t *testing.T, p *Product) {
			mustOK(t)(p.RecordCarrierMapping("", testCarrier, testBilling))
			mustOK(t)(p.RecordEndToEndTest("PASSED", "e2e", testActor, testAt))
			mustOK(t)(p.RecordCommercialApproval("appr", testActor, testAt))
		}},
		{"missing mapping verification", []string{ConditionMappingVerified}, func(t *testing.T, p *Product) {
			mustOK(t)(p.RecordCarrierMapping("", testCarrier, testBilling))
			mustOK(t)(p.RecordCarrierProof("proof", testActor, testAt))
			mustOK(t)(p.RecordEndToEndTest("PASSED", "e2e", testActor, testAt))
			mustOK(t)(p.RecordCommercialApproval("appr", testActor, testAt))
		}},
		{"missing end-to-end test", []string{ConditionEndToEndTest}, func(t *testing.T, p *Product) {
			mustOK(t)(p.RecordCarrierMapping("", testCarrier, testBilling))
			mustOK(t)(p.RecordCarrierProof("proof", testActor, testAt))
			mustOK(t)(p.VerifyCarrierMapping(testActor, testAt))
			mustOK(t)(p.RecordCommercialApproval("appr", testActor, testAt))
		}},
		{"failed end-to-end test", []string{ConditionEndToEndTest}, func(t *testing.T, p *Product) {
			mustOK(t)(p.RecordCarrierMapping("", testCarrier, testBilling))
			mustOK(t)(p.RecordCarrierProof("proof", testActor, testAt))
			mustOK(t)(p.VerifyCarrierMapping(testActor, testAt))
			mustOK(t)(p.RecordEndToEndTest("FAILED", "e2e", testActor, testAt))
			mustOK(t)(p.RecordCommercialApproval("appr", testActor, testAt))
		}},
		{"missing commercial approval", []string{ConditionCommercialApproval}, func(t *testing.T, p *Product) {
			mustOK(t)(p.RecordCarrierMapping("", testCarrier, testBilling))
			mustOK(t)(p.RecordCarrierProof("proof", testActor, testAt))
			mustOK(t)(p.VerifyCarrierMapping(testActor, testAt))
			mustOK(t)(p.RecordEndToEndTest("PASSED", "e2e", testActor, testAt))
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := newAddon(t)
			c.run(t, p)
			if p.Mapping.Sellable() {
				t.Fatal("must not be sellable")
			}
			if got := p.Mapping.MissingConditions(); !reflect.DeepEqual(got, c.want) {
				t.Fatalf("missing = %v, want %v", got, c.want)
			}
		})
	}
}

func TestPassedTestAfterFailureMakesSellable(t *testing.T) {
	p := newAddon(t)
	fullyApproved(t, p)
	mustOK(t)(p.RecordEndToEndTest("FAILED", "e2e-2", testActor, testAt))
	if p.Mapping.Sellable() {
		t.Fatal("a later failed test must withdraw sellability")
	}
	mustOK(t)(p.RecordEndToEndTest("passed", "e2e-3", testActor, testAt))
	if !p.Mapping.Sellable() {
		t.Fatal("a later passed test restores sellability")
	}
}

func TestBlockedManualReferences(t *testing.T) {
	for _, v := range []string{"DXT0001", "DXT0002", "dxt0001", " DXT0002 ", "Dxt0001"} {
		if !IsBlockedManualReference(v) {
			t.Errorf("%q must be blocked", v)
		}
	}
	for _, v := range []string{"", "DXT0003", "DXT00010", "XDXT0001", testCarrier} {
		if IsBlockedManualReference(v) {
			t.Errorf("%q must not be blocked", v)
		}
	}
}

func TestManualDXTCodesAreRejected(t *testing.T) {
	for _, tc := range []struct{ carrier, billing string }{
		{"DXT0001", testBilling}, {testCarrier, "DXT0002"}, {"dxt0002", testBilling}, {testCarrier, " dxt0001 "},
	} {
		p := newAddon(t)
		if _, err := p.RecordCarrierMapping("", tc.carrier, tc.billing); !errors.Is(err, ErrBlockedManualReference) {
			t.Errorf("carrier=%q billing=%q: err = %v, want ErrBlockedManualReference", tc.carrier, tc.billing, err)
		}
		if p.Mapping.CarrierCode != "" {
			t.Error("refused mapping must not be stored")
		}
	}
}

func TestCodesAreNeverCopiedFromSKU(t *testing.T) {
	p := newAddon(t)
	if _, err := p.RecordCarrierMapping("SYN-SKU-9", "syn-sku-9", testBilling); !errors.Is(err, ErrCodeIsInternalSKU) {
		t.Fatalf("err = %v, want ErrCodeIsInternalSKU", err)
	}
	if _, err := p.RecordCarrierMapping("SYN-SKU-9", testCarrier, "SYN-SKU-9"); !errors.Is(err, ErrCodeIsInternalSKU) {
		t.Fatalf("err = %v, want ErrCodeIsInternalSKU", err)
	}
}

func TestMappingInputValidation(t *testing.T) {
	p := newAddon(t)
	for _, tc := range []struct {
		sku, c, b string
		want      error
	}{
		{"", "", testBilling, ErrMappingCodesRequired},
		{"", testCarrier, "  ", ErrMappingCodesRequired},
		{"", "has space", testBilling, ErrInvalidMappingValue},
		{"sku with space", testCarrier, testBilling, ErrInvalidMappingValue},
	} {
		if _, err := p.RecordCarrierMapping(tc.sku, tc.c, tc.b); !errors.Is(err, tc.want) {
			t.Errorf("%+v: err = %v, want %v", tc, err, tc.want)
		}
	}
}

func TestFactsRequireMappingProofAndActor(t *testing.T) {
	p := newAddon(t)
	if _, err := p.RecordCarrierProof("proof", testActor, testAt); !errors.Is(err, ErrNoMappingRecorded) {
		t.Fatalf("proof before mapping: %v", err)
	}
	if _, err := p.VerifyCarrierMapping(testActor, testAt); !errors.Is(err, ErrNoMappingRecorded) {
		t.Fatalf("verify before mapping: %v", err)
	}
	mustOK(t)(p.RecordCarrierMapping("", testCarrier, testBilling))
	if _, err := p.VerifyCarrierMapping(testActor, testAt); !errors.Is(err, ErrCarrierProofRequired) {
		t.Fatalf("verify before proof: %v", err)
	}
	if _, err := p.RecordCarrierProof("proof", "", testAt); !errors.Is(err, ErrMissingActor) {
		t.Fatalf("missing actor: %v", err)
	}
	if _, err := p.RecordCarrierProof("", testActor, testAt); !errors.Is(err, ErrReferenceRequired) {
		t.Fatalf("missing reference: %v", err)
	}
	if _, err := p.RecordEndToEndTest("MAYBE", "ref", testActor, testAt); !errors.Is(err, ErrInvalidEndToEndResult) {
		t.Fatalf("bad result: %v", err)
	}
}

func TestRemappingDiscardsAllFacts(t *testing.T) {
	p := newAddon(t)
	fullyApproved(t, p)
	mustOK(t)(p.RecordCarrierMapping("DXT0001", "SYN-CARRIER-CODE-B", testBilling))
	if p.Mapping.Sellable() || p.Mapping.State != MappingUnmapped {
		t.Fatal("a changed mapping must be UNMAPPED and unsellable")
	}
	if p.Mapping.CarrierProofRef != "" || p.Mapping.VerifiedAt != nil || p.Mapping.EndToEndResult != EndToEndNotRun || p.Mapping.CommercialApprovalRef != "" {
		t.Fatal("every fact recorded for the old mapping must be discarded")
	}
}

func TestNewProofWithdrawsVerification(t *testing.T) {
	p := newAddon(t)
	fullyApproved(t, p)
	mustOK(t)(p.RecordCarrierProof("proof-ref-2", testActor, testAt))
	if p.Mapping.Sellable() || p.Mapping.State != MappingUnmapped || p.Mapping.VerifiedAt != nil {
		t.Fatal("new proof must withdraw the verification made against the old proof")
	}
}

func TestExemptLegacyIsSellableButLeavesOnRemap(t *testing.T) {
	p := newAddon(t)
	p.Mapping.State = MappingExemptLegacy
	if !p.Mapping.Sellable() || p.Mapping.MissingConditions() != nil {
		t.Fatal("an EXEMPT_LEGACY product stays sellable")
	}
	mustOK(t)(p.RecordCarrierMapping("", testCarrier, testBilling))
	if p.Mapping.State != MappingUnmapped || p.Mapping.Sellable() {
		t.Fatal("recording a mapping leaves the exemption")
	}
}

func TestMappingEventsCarrySellability(t *testing.T) {
	p := newAddon(t)
	ev, err := p.RecordCarrierMapping("", testCarrier, testBilling)
	if err != nil {
		t.Fatal(err)
	}
	if ev.EventType != "ProductCarrierMappingRecorded" || ev.CarrierMappingState != MappingUnmapped || ev.TenantID != "tenant-1" {
		t.Fatalf("event = %+v", ev)
	}
}

func mustOK(t *testing.T) func(*ProductEvent, error) {
	t.Helper()
	return func(_ *ProductEvent, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	}
}
