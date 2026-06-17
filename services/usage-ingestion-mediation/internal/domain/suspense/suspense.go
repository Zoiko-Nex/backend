package suspense

import (
	"errors"
	"time"
)

var (
	ErrNotFound          = errors.New("suspense record not found")
	ErrInvalidTransition = errors.New("invalid suspense state transition")
	ErrAlreadyClosed     = errors.New("suspense record is already closed")
)

const (
	StatusOpen        = "OPEN"
	StatusUnderReview = "UNDER_REVIEW"
	StatusRecycled    = "RECYCLED"
	StatusWrittenOff  = "WRITTEN_OFF"
)

var allowedTransitions = map[string][]string{
	StatusOpen:        {StatusUnderReview, StatusRecycled, StatusWrittenOff},
	StatusUnderReview: {StatusRecycled, StatusWrittenOff},
}

type SuspenseEntry struct {
	ID              string     `json:"id"`
	RawRecordID     string     `json:"raw_record_id"`
	TenantID        string     `json:"tenant_id"`
	FailureReason   string     `json:"failure_reason"`
	FailureCode     string     `json:"failure_code"`
	Status          string     `json:"status"`
	AssignedTo      string     `json:"assigned_to,omitempty"`
	ResolutionNotes string     `json:"resolution_notes,omitempty"`
	CorrelationID   string     `json:"correlation_id,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
}

func New(rawRecordID, tenantID, failureReason, failureCode, correlationID string) *SuspenseEntry {
	return &SuspenseEntry{
		RawRecordID:   rawRecordID,
		TenantID:      tenantID,
		FailureReason: failureReason,
		FailureCode:   failureCode,
		Status:        StatusOpen,
		CorrelationID: correlationID,
	}
}

func (s *SuspenseEntry) AssignForReview(assignedTo string) error {
	if !canTransition(s.Status, StatusUnderReview) {
		return ErrInvalidTransition
	}
	s.Status = StatusUnderReview
	s.AssignedTo = assignedTo
	return nil
}

func (s *SuspenseEntry) Recycle(notes string) error {
	if !canTransition(s.Status, StatusRecycled) {
		return ErrInvalidTransition
	}
	s.Status = StatusRecycled
	s.ResolutionNotes = notes
	return nil
}

func (s *SuspenseEntry) WriteOff(notes string) error {
	if !canTransition(s.Status, StatusWrittenOff) {
		return ErrInvalidTransition
	}
	s.Status = StatusWrittenOff
	s.ResolutionNotes = notes
	return nil
}

func canTransition(from, to string) bool {
	for _, t := range allowedTransitions[from] {
		if t == to {
			return true
		}
	}
	return false
}
