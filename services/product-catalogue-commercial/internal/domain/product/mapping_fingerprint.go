package product

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"
)

// Mapping fingerprint (issue #230).
//
// Order Management stores, with every retail activation it verifies, the exact
// carrier mapping the activation was verified against. The catalogue has no
// mapping version column, so the mapping is identified by a fingerprint over
// every fact that establishes its sellability. Changing any of those facts
// (and changing a code or the SKU forces every fact to be recorded again, see
// migration 000004) produces a different fingerprint.
//
// Serialization, version 1:
//
//   - a compact JSON array of [name, value] pairs, in MappingFingerprintFields
//     order, encoded with HTML escaping disabled and no trailing newline;
//   - identifiers lower-cased;
//   - strings exactly as stored; a field with no recorded value is JSON null
//     (the database refuses blank values, so "" and NULL are the same fact);
//   - timestamps in UTC, truncated to microseconds (PostgreSQL's precision) and
//     formatted 2006-01-02T15:04:05.000000Z;
//   - the hash is SHA-256 over those bytes, written "sha256:" + lower-case hex.
//
// Product status is deliberately not part of it: the fingerprint identifies
// the carrier mapping, not the product's lifecycle.

// MappingFingerprintVersion is the serialization version above.
const MappingFingerprintVersion = 1

// MappingFingerprintFields are the fingerprinted fields, in serialization order.
var MappingFingerprintFields = []string{
	"fingerprint_version",
	"tenant_id", "brand_id", "product_id",
	"internal_sku", "carrier_code", "billing_code",
	"carrier_mapping_state",
	"carrier_proof_ref", "carrier_proof_recorded_at", "carrier_proof_recorded_by",
	"mapping_verified_at", "mapping_verified_by",
	"e2e_test_result", "e2e_test_ref", "e2e_test_recorded_at", "e2e_test_recorded_by",
	"commercial_approval_ref", "commercially_approved_at", "commercially_approved_by",
}

const fingerprintTimeLayout = "2006-01-02T15:04:05.000000Z"

func fpString(v string) any {
	if v == "" {
		return nil
	}
	return v
}

func fpID(v string) any {
	return fpString(strings.ToLower(strings.TrimSpace(v)))
}

func fpTime(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.UTC().Truncate(time.Microsecond).Format(fingerprintTimeLayout)
}

// MappingFingerprintBytes returns the exact bytes the fingerprint hashes.
func (p *Product) MappingFingerprintBytes() ([]byte, error) {
	m := p.Mapping
	values := []any{
		MappingFingerprintVersion,
		fpID(p.TenantID), fpID(p.BrandID), fpID(p.ProductID),
		fpString(m.InternalSKU), fpString(m.CarrierCode), fpString(m.BillingCode),
		fpString(m.State),
		fpString(m.CarrierProofRef), fpTime(m.CarrierProofRecordedAt), fpString(m.CarrierProofRecordedBy),
		fpTime(m.VerifiedAt), fpString(m.VerifiedBy),
		fpString(m.EndToEndResult), fpString(m.EndToEndRef), fpTime(m.EndToEndRecordedAt), fpString(m.EndToEndRecordedBy),
		fpString(m.CommercialApprovalRef), fpTime(m.CommercialApprovedAt), fpString(m.CommercialApprovedBy),
	}
	pairs := make([][2]any, len(MappingFingerprintFields))
	for i, name := range MappingFingerprintFields {
		pairs[i] = [2]any{name, values[i]}
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(pairs); err != nil {
		return nil, err
	}
	// Encode always ends with a newline; it is not part of the serialization.
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// MappingFingerprint returns "sha256:" + the lower-case hex SHA-256 of
// MappingFingerprintBytes.
func (p *Product) MappingFingerprint() (string, error) {
	b, err := p.MappingFingerprintBytes()
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}
