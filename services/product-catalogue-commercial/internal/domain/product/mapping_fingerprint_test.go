package product

import (
	"strings"
	"testing"
	"time"
)

// Issue #230 mapping fingerprint tests. Synthetic identifiers and codes only.

func fpTimeAt(s string) *time.Time {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		panic(err)
	}
	return &t
}

// goldenProduct exercises every normalization rule: upper-case identifiers,
// non-UTC zones, sub-microsecond precision and characters JSON would
// HTML-escape by default.
func goldenProduct() *Product {
	return &Product{
		TenantID:  "A1000000-0000-4000-8000-000000000001",
		BrandID:   "b1000000-0000-4000-8000-000000000002",
		ProductID: "C1000000-0000-4000-8000-000000000003",
		Status:    "ACTIVE",
		Mapping: CarrierMapping{
			InternalSKU: "SYN-SKU-1", CarrierCode: "SYN-CARRIER-1", BillingCode: "SYN-BILL-<&>",
			State:                  MappingVerified,
			CarrierProofRef:        "proof-ref-1",
			CarrierProofRecordedAt: fpTimeAt("2026-01-02T04:04:05.123456789+01:00"),
			CarrierProofRecordedBy: "user-a",
			VerifiedAt:             fpTimeAt("2026-01-03T00:00:00Z"),
			VerifiedBy:             "user-b",
			EndToEndResult:         EndToEndPassed,
			EndToEndRef:            "e2e-ref-1",
			EndToEndRecordedAt:     fpTimeAt("2026-01-04T00:00:00.000001999Z"),
			EndToEndRecordedBy:     "user-c",
			CommercialApprovalRef:  "approval-ref-1",
			CommercialApprovedAt:   fpTimeAt("2026-01-04T19:00:00-05:00"),
			CommercialApprovedBy:   "user-d",
		},
	}
}

const goldenFingerprintBytes = `[["fingerprint_version",1],` +
	`["tenant_id","a1000000-0000-4000-8000-000000000001"],` +
	`["brand_id","b1000000-0000-4000-8000-000000000002"],` +
	`["product_id","c1000000-0000-4000-8000-000000000003"],` +
	`["internal_sku","SYN-SKU-1"],["carrier_code","SYN-CARRIER-1"],["billing_code","SYN-BILL-<&>"],` +
	`["carrier_mapping_state","VERIFIED"],` +
	`["carrier_proof_ref","proof-ref-1"],["carrier_proof_recorded_at","2026-01-02T03:04:05.123456Z"],["carrier_proof_recorded_by","user-a"],` +
	`["mapping_verified_at","2026-01-03T00:00:00.000000Z"],["mapping_verified_by","user-b"],` +
	`["e2e_test_result","PASSED"],["e2e_test_ref","e2e-ref-1"],["e2e_test_recorded_at","2026-01-04T00:00:00.000001Z"],["e2e_test_recorded_by","user-c"],` +
	`["commercial_approval_ref","approval-ref-1"],["commercially_approved_at","2026-01-05T00:00:00.000000Z"],["commercially_approved_by","user-d"]]`

// goldenFingerprint is SHA-256 of goldenFingerprintBytes, computed outside Go
// (Python hashlib) so this test does not check the code against itself.
const goldenFingerprint = "sha256:21ee87596b8b901215b41cfdd498711b396c2195e2ad58e4acb8df6dd41472ed"

func TestMappingFingerprintGoldenVector(t *testing.T) {
	p := goldenProduct()
	b, err := p.MappingFingerprintBytes()
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != goldenFingerprintBytes {
		t.Fatalf("serialized bytes differ:\n got %s\nwant %s", b, goldenFingerprintBytes)
	}
	if strings.HasSuffix(string(b), "\n") {
		t.Fatal("serialization must not end with a newline")
	}
	if strings.Contains(string(b), `\u003c`) || strings.Contains(string(b), `\u0026`) {
		t.Fatal("HTML escaping must be disabled")
	}
	fp, err := p.MappingFingerprint()
	if err != nil {
		t.Fatal(err)
	}
	if fp != goldenFingerprint {
		t.Fatalf("fingerprint = %s, want %s", fp, goldenFingerprint)
	}
}

func TestMappingFingerprintFieldCount(t *testing.T) {
	// fingerprint_version plus 19 recorded facts; product status is excluded.
	if len(MappingFingerprintFields) != 20 {
		t.Fatalf("fingerprint has %d fields, want 20", len(MappingFingerprintFields))
	}
	for _, f := range MappingFingerprintFields {
		if f == "status" {
			t.Fatal("product status must not be fingerprinted")
		}
	}
}

func TestMappingFingerprintAbsentValuesAreNull(t *testing.T) {
	p := &Product{TenantID: "t", BrandID: "b", ProductID: "p", Mapping: NewCarrierMapping()}
	b, err := p.MappingFingerprintBytes()
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"internal_sku", "carrier_code", "carrier_proof_recorded_at", "commercially_approved_by"} {
		if !strings.Contains(string(b), `["`+f+`",null]`) {
			t.Fatalf("%s should serialize as null: %s", f, b)
		}
	}
}

// Every one of the 19 recorded facts changes the fingerprint.
func TestMappingFingerprintChangesWithEveryFact(t *testing.T) {
	base, _ := goldenProduct().MappingFingerprint()
	other := fpTimeAt("2027-06-01T00:00:00Z")
	mutations := map[string]func(p *Product){
		"tenant_id":                 func(p *Product) { p.TenantID = "a1000000-0000-4000-8000-000000000009" },
		"brand_id":                  func(p *Product) { p.BrandID = "b1000000-0000-4000-8000-000000000009" },
		"product_id":                func(p *Product) { p.ProductID = "c1000000-0000-4000-8000-000000000009" },
		"internal_sku":              func(p *Product) { p.Mapping.InternalSKU = "SYN-SKU-2" },
		"carrier_code":              func(p *Product) { p.Mapping.CarrierCode = "SYN-CARRIER-2" },
		"billing_code":              func(p *Product) { p.Mapping.BillingCode = "SYN-BILL-2" },
		"carrier_mapping_state":     func(p *Product) { p.Mapping.State = MappingUnmapped },
		"carrier_proof_ref":         func(p *Product) { p.Mapping.CarrierProofRef = "proof-ref-2" },
		"carrier_proof_recorded_at": func(p *Product) { p.Mapping.CarrierProofRecordedAt = other },
		"carrier_proof_recorded_by": func(p *Product) { p.Mapping.CarrierProofRecordedBy = "user-z" },
		"mapping_verified_at":       func(p *Product) { p.Mapping.VerifiedAt = other },
		"mapping_verified_by":       func(p *Product) { p.Mapping.VerifiedBy = "user-z" },
		"e2e_test_result":           func(p *Product) { p.Mapping.EndToEndResult = EndToEndFailed },
		"e2e_test_ref":              func(p *Product) { p.Mapping.EndToEndRef = "e2e-ref-2" },
		"e2e_test_recorded_at":      func(p *Product) { p.Mapping.EndToEndRecordedAt = other },
		"e2e_test_recorded_by":      func(p *Product) { p.Mapping.EndToEndRecordedBy = "user-z" },
		"commercial_approval_ref":   func(p *Product) { p.Mapping.CommercialApprovalRef = "approval-ref-2" },
		"commercially_approved_at":  func(p *Product) { p.Mapping.CommercialApprovedAt = other },
		"commercially_approved_by":  func(p *Product) { p.Mapping.CommercialApprovedBy = "user-z" },
	}
	if len(mutations) != len(MappingFingerprintFields)-1 {
		t.Fatalf("%d mutations for %d facts", len(mutations), len(MappingFingerprintFields)-1)
	}
	for _, f := range MappingFingerprintFields[1:] {
		mutate, ok := mutations[f]
		if !ok {
			t.Fatalf("no mutation for %s", f)
		}
		p := goldenProduct()
		mutate(p)
		got, _ := p.MappingFingerprint()
		if got == base {
			t.Errorf("changing %s did not change the fingerprint", f)
		}
	}
	// A recorded value and no value are different facts.
	clear := map[string]func(p *Product){
		"carrier_proof_recorded_at": func(p *Product) { p.Mapping.CarrierProofRecordedAt = nil },
		"mapping_verified_at":       func(p *Product) { p.Mapping.VerifiedAt = nil },
		"e2e_test_recorded_at":      func(p *Product) { p.Mapping.EndToEndRecordedAt = nil },
		"commercially_approved_at":  func(p *Product) { p.Mapping.CommercialApprovedAt = nil },
		"internal_sku":              func(p *Product) { p.Mapping.InternalSKU = "" },
	}
	for f, mutate := range clear {
		p := goldenProduct()
		mutate(p)
		if got, _ := p.MappingFingerprint(); got == base {
			t.Errorf("clearing %s did not change the fingerprint", f)
		}
	}
}

func TestMappingFingerprintNormalization(t *testing.T) {
	base, _ := goldenProduct().MappingFingerprint()

	p := goldenProduct()
	// The same instants in other zones and with extra nanoseconds below a
	// microsecond, and the identifiers in another case.
	p.TenantID = strings.ToLower(p.TenantID)
	p.ProductID = strings.ToLower(p.ProductID)
	p.BrandID = strings.ToUpper(p.BrandID)
	p.Mapping.CarrierProofRecordedAt = fpTimeAt("2026-01-02T03:04:05.123456001Z")
	p.Mapping.VerifiedAt = fpTimeAt("2026-01-03T05:30:00+05:30")
	p.Mapping.CommercialApprovedAt = fpTimeAt("2026-01-05T00:00:00.000000999Z")
	if got, _ := p.MappingFingerprint(); got != base {
		t.Fatalf("equivalent facts gave a different fingerprint: %s != %s", got, base)
	}

	// Product status is not a mapping fact.
	p.Status = "RETIRED"
	if got, _ := p.MappingFingerprint(); got != base {
		t.Fatal("product status changed the fingerprint")
	}
}

// Re-verifying (new proof, then verification again) yields a new fingerprint.
func TestMappingFingerprintChangesOnReverification(t *testing.T) {
	p := goldenProduct()
	before, _ := p.MappingFingerprint()
	if _, err := p.RecordCarrierProof("proof-ref-1", "user-a", time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	if _, err := p.VerifyCarrierMapping("user-b", time.Date(2026, 2, 2, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	after, _ := p.MappingFingerprint()
	if after == before {
		t.Fatal("re-verification kept the fingerprint")
	}
}
