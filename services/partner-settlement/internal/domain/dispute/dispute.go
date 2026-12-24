package dispute

import (
	"errors"
	"time"
)

// ─── Settlement Dispute Aggregate ───────────────────────────────────────────
// Domain 11: Partner Settlement — Class B (Operational Truth)
// State-machine controlled. Soft delete only.
//
// Disputes arise when a partner challenges a settlement statement.
// Resolution creates evidence and may trigger cost line reversals.

var (
	ErrInvalidDisputeState = errors.New("invalid dispute state transition")
	ErrDisputeNotFound     = errors.New("settlement dispute not found")
	ErrMissingTenantID     = errors.New("tenant ID is required")
	ErrMissingRunID        = errors.New("settlement run ID is required")
	ErrMissingReason       = errors.New("dispute reason is required")
	ErrDeletedDispute      = errors.New("operation not permitted on a deleted dispute")
)

// State machine: OPEN → UNDER_INVESTIGATION → RESOLVED / REJECTED / ESCALATED
const (
	StatusOpen               = "OPEN"
	StatusUnderInvestigation = "UNDER_INVESTIGATION"
	StatusResolved           = "RESOLVED"
	StatusRejected           = "REJECTED"
	StatusEscalated          = "ESCALATED"
)

var allowedTransitions = map[string][]string{
	StatusOpen:               {StatusUnderInvestigation, StatusResolved, StatusRejected},
	StatusUnderInvestigation: {StatusResolved, StatusRejected, StatusEscalated},
	StatusEscalated:          {StatusResolved, StatusRejected},
}

type DisputeEvent struct {
	DisputeID     string    `json:"dispute_id"`
	TenantID      string    `json:"tenant_id"`
	EventType     string    `json:"event_type"`
	PreviousState string    `json:"previous_state,omitempty"`
	NewState      string    `json:"new_state"`
	RunID         string    `json:"run_id"`
	PartnerID     string    `json:"partner_id"`
	Timestamp     time.Time `json:"timestamp"`
	EvidenceID    string    `json:"evidence_id,omitempty"`
}

type SettlementDispute struct {
	ID                  string    `json:"id"`
	TenantID            string    `json:"tenant_id"`
	BrandID             string    `json:"brand_id"`
	DataResidencyRegion string    `json:"data_residency_region"`

	RunID     string `json:"run_id"`
	PartnerID string `json:"partner_id"`
	Status    string `json:"status"`

	Reason          string `json:"reason"`
	ResolutionNotes string `json:"resolution_notes,omitempty"`
	AssignedTo      string `json:"assigned_to,omitempty"`

	// Financial impact of dispute resolution (amount adjusted)
	AdjustmentAmountMinorUnits *int64 `json:"adjustment_amount_minor_units,omitempty"`
	CurrencyCode               string `json:"currency_code,omitempty"`

	CorrelationID string `json:"correlation_id,omitempty"`
	EvidenceID    string `json:"evidence_id,omitempty"`

	Version    int        `json:"version"`
	OpenedAt   time.Time  `json:"opened_at"`
	ResolvedAt *time.Time `json:"resolved_at,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	CreatedBy  string     `json:"created_by,omitempty"`
	UpdatedAt  time.Time  `json:"updated_at"`
	UpdatedBy  string     `json:"updated_by,omitempty"`
	DeletedAt  *time.Time `json:"deleted_at,omitempty"`
	DeletedBy  string     `json:"deleted_by,omitempty"`
}

func (d *SettlementDispute) Validate() error {
	if d.TenantID == "" {
		return ErrMissingTenantID
	}
	if d.RunID == "" {
		return ErrMissingRunID
	}
	if d.Reason == "" {
		return ErrMissingReason
	}
	return nil
}

func canTransition(from, to string) bool {
	targets, ok := allowedTransitions[from]
	if !ok {
		return false
	}
	for _, t := range targets {
		if t == to {
			return true
		}
	}
	return false
}

func (d *SettlementDispute) Open(id, tenantID, brandID, runID, partnerID, reason, createdBy string) (*DisputeEvent, error) {
	d.ID = id
	d.TenantID = tenantID
	d.BrandID = brandID
	d.RunID = runID
	d.PartnerID = partnerID
	d.Reason = reason
	d.Status = StatusOpen
	d.Version = 1
	now := time.Now().UTC()
	d.OpenedAt = now
	d.CreatedAt = now
	d.CreatedBy = createdBy
	d.UpdatedAt = now
	d.UpdatedBy = createdBy
	d.DataResidencyRegion = "us-east-1"

	if err := d.Validate(); err != nil {
		return nil, err
	}

	return &DisputeEvent{
		DisputeID: d.ID,
		TenantID:  d.TenantID,
		EventType: "SettlementDisputeOpened",
		NewState:  StatusOpen,
		RunID:     d.RunID,
		PartnerID: d.PartnerID,
		Timestamp: d.CreatedAt,
	}, nil
}

func (d *SettlementDispute) Investigate(assignedTo, updatedBy string) (*DisputeEvent, error) {
	if d.DeletedAt != nil {
		return nil, ErrDeletedDispute
	}
	if !canTransition(d.Status, StatusUnderInvestigation) {
		return nil, ErrInvalidDisputeState
	}

	previousState := d.Status
	d.Status = StatusUnderInvestigation
	d.AssignedTo = assignedTo
	d.UpdatedBy = updatedBy
	d.UpdatedAt = time.Now().UTC()

	return &DisputeEvent{
		DisputeID:     d.ID,
		TenantID:      d.TenantID,
		EventType:     "SettlementDisputeInvestigating",
		PreviousState: previousState,
		NewState:      StatusUnderInvestigation,
		RunID:         d.RunID,
		PartnerID:     d.PartnerID,
		Timestamp:     d.UpdatedAt,
	}, nil
}

func (d *SettlementDispute) Resolve(resolutionNotes string, adjustmentMinorUnits *int64, currencyCode, updatedBy string) (*DisputeEvent, error) {
	if d.DeletedAt != nil {
		return nil, ErrDeletedDispute
	}
	if !canTransition(d.Status, StatusResolved) {
		return nil, ErrInvalidDisputeState
	}

	previousState := d.Status
	d.Status = StatusResolved
	d.ResolutionNotes = resolutionNotes
	d.AdjustmentAmountMinorUnits = adjustmentMinorUnits
	d.CurrencyCode = currencyCode
	d.UpdatedBy = updatedBy
	now := time.Now().UTC()
	d.UpdatedAt = now
	d.ResolvedAt = &now

	return &DisputeEvent{
		DisputeID:     d.ID,
		TenantID:      d.TenantID,
		EventType:     "SettlementDisputeResolved",
		PreviousState: previousState,
		NewState:      StatusResolved,
		RunID:         d.RunID,
		PartnerID:     d.PartnerID,
		Timestamp:     d.UpdatedAt,
	}, nil
}

func (d *SettlementDispute) Reject(resolutionNotes, updatedBy string) (*DisputeEvent, error) {
	if d.DeletedAt != nil {
		return nil, ErrDeletedDispute
	}
	if !canTransition(d.Status, StatusRejected) {
		return nil, ErrInvalidDisputeState
	}

	previousState := d.Status
	d.Status = StatusRejected
	d.ResolutionNotes = resolutionNotes
	d.UpdatedBy = updatedBy
	now := time.Now().UTC()
	d.UpdatedAt = now
	d.ResolvedAt = &now

	return &DisputeEvent{
		DisputeID:     d.ID,
		TenantID:      d.TenantID,
		EventType:     "SettlementDisputeRejected",
		PreviousState: previousState,
		NewState:      StatusRejected,
		RunID:         d.RunID,
		PartnerID:     d.PartnerID,
		Timestamp:     d.UpdatedAt,
	}, nil
}

func (d *SettlementDispute) Escalate(updatedBy string) (*DisputeEvent, error) {
	if d.DeletedAt != nil {
		return nil, ErrDeletedDispute
	}
	if !canTransition(d.Status, StatusEscalated) {
		return nil, ErrInvalidDisputeState
	}

	previousState := d.Status
	d.Status = StatusEscalated
	d.UpdatedBy = updatedBy
	d.UpdatedAt = time.Now().UTC()

	return &DisputeEvent{
		DisputeID:     d.ID,
		TenantID:      d.TenantID,
		EventType:     "SettlementDisputeEscalated",
		PreviousState: previousState,
		NewState:      StatusEscalated,
		RunID:         d.RunID,
		PartnerID:     d.PartnerID,
		Timestamp:     d.UpdatedAt,
	}, nil
}
