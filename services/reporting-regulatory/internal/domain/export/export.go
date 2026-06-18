package export

import (
	"encoding/json"
	"errors"
	"time"
)

var (
	ErrInvalidExportType  = errors.New("unsupported export type")
	ErrInvalidTransition  = errors.New("invalid export status transition")
	ErrAlreadySubmitted   = errors.New("export has already been submitted")
)

// Lifecycle statuses — map directly to the DB CHECK constraint.
const (
	StatusGenerating   = "GENERATING"
	StatusReady        = "READY"
	StatusSubmitted    = "SUBMITTED"
	StatusAcknowledged = "ACKNOWLEDGED"
	StatusFailed       = "FAILED"
)

var validExportTypes = map[string]bool{
	"TELECOM_REG_REPORT": true,
	"TAX_FILING":         true,
	"KYC_REGISTER":       true,
	"REVENUE_REPORT":     true,
	"FRAUD_REPORT":       true,
	"INTERCONNECT_REPORT": true,
	"ROAMING_REPORT":     true,
	"AML_REPORT":         true,
}

// ExportEvent is the domain event emitted on every state change.
type ExportEvent struct {
	ExportID  string    `json:"export_id"`
	TenantID  string    `json:"tenant_id"`
	EventType string    `json:"event_type"`
	OccuredAt time.Time `json:"occurred_at"`
}

// RegulatoryExport is the aggregate root for Domain 19.
// It is Class-C data — derived and rebuildable, NOT source of truth.
type RegulatoryExport struct {
	ExportID             string          `json:"export_id"`
	TenantID             string          `json:"tenant_id"`
	BrandID              string          `json:"brand_id"`
	DataResidencyRegion  string          `json:"data_residency_region"`
	JurisdictionCode     string          `json:"jurisdiction_code"`
	ExportType           string          `json:"export_type"`
	ReportPeriod         string          `json:"report_period"`
	Status               string          `json:"status"`
	StorageRef           string          `json:"storage_ref,omitempty"`
	SigningKeyID         string          `json:"signing_key_id,omitempty"`
	Signature            string          `json:"signature,omitempty"`
	EvidenceID           string          `json:"evidence_id,omitempty"`
	PolicyVersionID      string          `json:"policy_version_id,omitempty"`
	SourceIDs            json.RawMessage `json:"source_ids,omitempty"`
	SubmittedAt          *time.Time      `json:"submitted_at,omitempty"`
	CorrelationID        string          `json:"correlation_id,omitempty"`
	CreatedAt            time.Time       `json:"created_at"`
	UpdatedAt            time.Time       `json:"updated_at"`
	Version              int             `json:"version"`
}

func (e *RegulatoryExport) Validate() error {
	if !validExportTypes[e.ExportType] {
		return ErrInvalidExportType
	}
	return nil
}

// Create initialises a new export in GENERATING state.
func (e *RegulatoryExport) Create(
	id, tenantID, brandID, region, jurisdictionCode, exportType, reportPeriod, correlationID string,
	sourceIDs json.RawMessage,
) (*ExportEvent, error) {
	if !validExportTypes[exportType] {
		return nil, ErrInvalidExportType
	}
	now := time.Now().UTC()
	e.ExportID = id
	e.TenantID = tenantID
	e.BrandID = brandID
	e.DataResidencyRegion = region
	e.JurisdictionCode = jurisdictionCode
	e.ExportType = exportType
	e.ReportPeriod = reportPeriod
	e.Status = StatusGenerating
	e.SourceIDs = sourceIDs
	e.CorrelationID = correlationID
	e.CreatedAt = now
	e.UpdatedAt = now
	e.Version = 1
	return &ExportEvent{ExportID: id, TenantID: tenantID, EventType: "reporting.export.created.v1", OccuredAt: now}, nil
}

// MarkReady transitions a GENERATING export to READY and records the storage ref.
func (e *RegulatoryExport) MarkReady(storageRef, signingKeyID, signature, evidenceID, policyVersionID string) (*ExportEvent, error) {
	if e.Status != StatusGenerating {
		return nil, ErrInvalidTransition
	}
	now := time.Now().UTC()
	e.Status = StatusReady
	e.StorageRef = storageRef
	e.SigningKeyID = signingKeyID
	e.Signature = signature
	e.EvidenceID = evidenceID
	e.PolicyVersionID = policyVersionID
	e.UpdatedAt = now
	e.Version++
	return &ExportEvent{ExportID: e.ExportID, TenantID: e.TenantID, EventType: "reporting.export.ready.v1", OccuredAt: now}, nil
}

// Submit marks a READY export as submitted to the regulatory body.
func (e *RegulatoryExport) Submit() (*ExportEvent, error) {
	if e.Status != StatusReady {
		return nil, ErrInvalidTransition
	}
	now := time.Now().UTC()
	e.Status = StatusSubmitted
	e.SubmittedAt = &now
	e.UpdatedAt = now
	e.Version++
	return &ExportEvent{ExportID: e.ExportID, TenantID: e.TenantID, EventType: "reporting.export.submitted.v1", OccuredAt: now}, nil
}

// Acknowledge marks a SUBMITTED export as acknowledged by the regulatory body.
func (e *RegulatoryExport) Acknowledge() (*ExportEvent, error) {
	if e.Status != StatusSubmitted {
		return nil, ErrInvalidTransition
	}
	now := time.Now().UTC()
	e.Status = StatusAcknowledged
	e.UpdatedAt = now
	e.Version++
	return &ExportEvent{ExportID: e.ExportID, TenantID: e.TenantID, EventType: "reporting.export.acknowledged.v1", OccuredAt: now}, nil
}

// Fail marks an export as FAILED at any non-terminal state.
func (e *RegulatoryExport) Fail() (*ExportEvent, error) {
	if e.Status == StatusAcknowledged || e.Status == StatusFailed {
		return nil, ErrInvalidTransition
	}
	now := time.Now().UTC()
	e.Status = StatusFailed
	e.UpdatedAt = now
	e.Version++
	return &ExportEvent{ExportID: e.ExportID, TenantID: e.TenantID, EventType: "reporting.export.failed.v1", OccuredAt: now}, nil
}
