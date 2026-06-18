package dlq

import (
	"errors"
	"time"
)

// Domain errors
var (
	ErrInvalidDLQState = errors.New("invalid DLQ record state transition")
)

// DLQ record lifecycle states (maps directly to DB CHECK constraint)
const (
	StatusPending     = "PENDING"
	StatusReprocessed = "REPROCESSED"
	StatusWrittenOff  = "WRITTEN_OFF"
)

// DLQEvent carries the domain event emitted on every DLQ state transition.
type DLQEvent struct {
	DLQID     string    `json:"dlq_id"`
	TenantID  string    `json:"tenant_id"`
	EventType string    `json:"event_type"`
	Timestamp time.Time `json:"timestamp"`
}

// Validate checks structural invariants before any persistence operation.
func (r *DLQRecord) Validate() error {
	if r.ConnectorID == "" {
		return errors.New("connector ID is required")
	}
	if r.TenantID == "" {
		return errors.New("tenant ID is required")
	}
	if r.EventType == "" {
		return errors.New("event type is required")
	}
	if r.PayloadJSON == "" {
		return errors.New("payload JSON is required")
	}
	if r.FailureReason == "" {
		return errors.New("failure reason is required")
	}
	return nil
}

// Enqueue initialises a new DLQ record in PENDING state.
func (r *DLQRecord) Enqueue(id, connectorID, tenantID, region, eventType, payload, reason string) (*DLQEvent, error) {
	r.DLQID = id
	r.ConnectorID = connectorID
	r.TenantID = tenantID
	if region == "" {
		region = "us-east-1"
	}
	r.DataResidencyRegion = region
	r.EventType = eventType
	r.PayloadJSON = payload
	r.FailureReason = reason
	r.RetryCount = 0
	r.Status = StatusPending
	r.CreatedAt = time.Now().UTC()
	r.UpdatedAt = time.Now().UTC()

	if err := r.Validate(); err != nil {
		return nil, err
	}

	return &DLQEvent{
		DLQID:     r.DLQID,
		TenantID:  r.TenantID,
		EventType: "DLQRecordEnqueued",
		Timestamp: r.CreatedAt,
	}, nil
}

// Reprocess increments the retry counter and marks the record as REPROCESSED.
func (r *DLQRecord) Reprocess() (*DLQEvent, error) {
	if r.Status != StatusPending {
		return nil, ErrInvalidDLQState
	}
	r.RetryCount++
	r.Status = StatusReprocessed
	r.UpdatedAt = time.Now().UTC()
	return &DLQEvent{
		DLQID:     r.DLQID,
		TenantID:  r.TenantID,
		EventType: "DLQRecordReprocessed",
		Timestamp: r.UpdatedAt,
	}, nil
}

// WriteOff formally retires an unrecoverable PENDING DLQ record with an audit trail.
func (r *DLQRecord) WriteOff() (*DLQEvent, error) {
	if r.Status != StatusPending {
		return nil, ErrInvalidDLQState
	}
	r.Status = StatusWrittenOff
	r.UpdatedAt = time.Now().UTC()
	return &DLQEvent{
		DLQID:     r.DLQID,
		TenantID:  r.TenantID,
		EventType: "DLQRecordWrittenOff",
		Timestamp: r.UpdatedAt,
	}, nil
}
