package evidence

import (
	"errors"
	"time"
)

var (
	ErrInvalidType = errors.New("invalid evidence_type")
)

const (
	TypeDocument         = "DOCUMENT"
	TypeScreenshot       = "SCREENSHOT"
	TypeEmail            = "EMAIL"
	TypeTransactionRecord = "TRANSACTION_RECORD"
	TypeCommunicationLog = "COMMUNICATION_LOG"
	TypeOther            = "OTHER"
)

var validTypes = map[string]bool{
	TypeDocument:          true,
	TypeScreenshot:        true,
	TypeEmail:             true,
	TypeTransactionRecord: true,
	TypeCommunicationLog:  true,
	TypeOther:             true,
}

// EvidenceItem is a single piece of evidence attached to a dispute.
// Multiple items form the evidence pack for the dispute.
type EvidenceItem struct {
	ID           string    `json:"id"`
	DisputeID    string    `json:"dispute_id"`
	TenantID     string    `json:"tenant_id"`
	EvidenceType string    `json:"evidence_type"`
	Description  string    `json:"description,omitempty"`
	FileRef      string    `json:"file_ref,omitempty"` // S3 key / URL / document ID
	AddedBy      string    `json:"added_by"`
	CreatedAt    time.Time `json:"created_at"`
}

func NewItem(disputeID, tenantID, evidenceType, description, fileRef, addedBy string) (*EvidenceItem, error) {
	if !validTypes[evidenceType] {
		return nil, ErrInvalidType
	}
	return &EvidenceItem{
		DisputeID:    disputeID,
		TenantID:     tenantID,
		EvidenceType: evidenceType,
		Description:  description,
		FileRef:      fileRef,
		AddedBy:      addedBy,
	}, nil
}
