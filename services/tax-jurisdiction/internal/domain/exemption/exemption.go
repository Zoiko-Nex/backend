package exemption

import (
	"errors"
	"time"
)

// ─── Tax Exemption Aggregate ────────────────────────────────────────────────
// Domain 10: Tax & Jurisdiction — Class B (Operational Truth)
// State-machine controlled. An exemption certificate lets the Tax Engine
// zero-rate a customer for a jurisdiction (and optionally a tax category).

var (
	ErrInvalidState        = errors.New("invalid exemption state transition")
	ErrNotFound            = errors.New("tax exemption not found")
	ErrMissingTenantID     = errors.New("tenant ID is required")
	ErrMissingCustomer     = errors.New("customer_id is required")
	ErrMissingJurisdiction = errors.New("jurisdiction_code is required")
	ErrMissingCertificate  = errors.New("certificate_ref is required")
)

// ─── State Machine ──────────────────────────────────────────────────────────
//   ACTIVE → REVOKED
//   ACTIVE → EXPIRED   (set when valid_to has passed)

const (
	StatusActive  = "ACTIVE"
	StatusRevoked = "REVOKED"
	StatusExpired = "EXPIRED"
)

type Exemption struct {
	ID                  string `json:"exemption_id"`
	TenantID            string `json:"tenant_id"`
	BrandID             string `json:"brand_id"`
	DataResidencyRegion string `json:"data_residency_region"`

	CustomerID       string `json:"customer_id"`
	JurisdictionCode string `json:"jurisdiction_code"`
	TaxCategory      string `json:"tax_category,omitempty"` // empty = all categories

	CertificateRef  string `json:"certificate_ref"`
	ExemptionReason string `json:"exemption_reason,omitempty"`
	Status          string `json:"status"`

	ValidFrom time.Time  `json:"valid_from"`
	ValidTo   *time.Time `json:"valid_to,omitempty"`

	EvidenceID    string `json:"evidence_id,omitempty"`
	CorrelationID string `json:"correlation_id,omitempty"`

	Version   int        `json:"version"`
	CreatedAt time.Time  `json:"created_at"`
	CreatedBy string     `json:"created_by,omitempty"`
	UpdatedAt time.Time  `json:"updated_at"`
	UpdatedBy string     `json:"updated_by,omitempty"`
	DeletedAt *time.Time `json:"deleted_at,omitempty"`
	DeletedBy string     `json:"deleted_by,omitempty"`
}

func (e *Exemption) Validate() error {
	if e.TenantID == "" {
		return ErrMissingTenantID
	}
	if e.CustomerID == "" {
		return ErrMissingCustomer
	}
	if e.JurisdictionCode == "" {
		return ErrMissingJurisdiction
	}
	if e.CertificateRef == "" {
		return ErrMissingCertificate
	}
	return nil
}

func (e *Exemption) Create(id, tenantID, brandID, customerID, jurisdictionCode, taxCategory, certificateRef, reason, createdBy string, validTo *time.Time) error {
	e.ID = id
	e.TenantID = tenantID
	e.BrandID = brandID
	e.CustomerID = customerID
	e.JurisdictionCode = jurisdictionCode
	e.TaxCategory = taxCategory
	e.CertificateRef = certificateRef
	e.ExemptionReason = reason
	e.Status = StatusActive
	if e.DataResidencyRegion == "" {
		e.DataResidencyRegion = "us-east-1"
	}
	now := time.Now().UTC()
	e.ValidFrom = now
	e.ValidTo = validTo
	e.Version = 1
	e.CreatedAt = now
	e.CreatedBy = createdBy
	e.UpdatedAt = now
	e.UpdatedBy = createdBy
	return e.Validate()
}

func (e *Exemption) Revoke(updatedBy string) error {
	if e.Status != StatusActive {
		return ErrInvalidState
	}
	e.Status = StatusRevoked
	e.UpdatedBy = updatedBy
	e.UpdatedAt = time.Now().UTC()
	return nil
}

// IsValidFor reports whether this exemption applies to a determination for the
// given jurisdiction and tax category at instant `at`.
func (e *Exemption) IsValidFor(jurisdictionCode, taxCategory string, at time.Time) bool {
	if e.Status != StatusActive {
		return false
	}
	if e.JurisdictionCode != jurisdictionCode {
		return false
	}
	if e.TaxCategory != "" && e.TaxCategory != taxCategory {
		return false
	}
	if at.Before(e.ValidFrom) {
		return false
	}
	if e.ValidTo != nil && at.After(*e.ValidTo) {
		return false
	}
	return true
}
