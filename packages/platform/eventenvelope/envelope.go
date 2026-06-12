// Package eventenvelope defines the canonical event envelope for all ZoikoNex
// Kafka events, as specified in ZN-ADR-010.
//
// Every event published through the transactional outbox MUST be wrapped in
// this envelope before serialisation. Consumers MUST validate the envelope
// before processing the payload.
package eventenvelope

import (
	"errors"
	"time"

	"github.com/google/uuid"
)

// Envelope is the standard event wrapper for all ZoikoNex domain events.
// Fields marked "mandatory" must be non-empty; the outbox writer will reject
// an envelope that fails Validate().
type Envelope struct {
	// Mandatory identity fields
	EventID   string `json:"event_id"`   // UUID v4 — unique per event instance
	EventName string `json:"event_name"` // format: domain.entity.action.v{N}

	// Version of the event schema, must match Schema Registry entry
	EventVersion  string `json:"event_version"`   // e.g. "v1"
	SchemaVersion string `json:"schema_version"`  // e.g. "v1" (same as EventVersion unless multi-versioned)

	// Timing
	OccurredAt  time.Time `json:"occurred_at"`  // mandatory — when the domain event occurred
	PublishedAt time.Time `json:"published_at"` // set by relay when publishing to Kafka

	// Producer identification
	ProducerService string `json:"producer_service"` // service directory name, e.g. "billing-invoice"

	// Tenant context — mandatory for all tenant-scoped events
	TenantID string `json:"tenant_id"` // UUID
	BrandID  string `json:"brand_id"`  // UUID — empty string if not brand-scoped

	// Jurisdiction — mandatory when the event is jurisdiction-sensitive
	JurisdictionCode string `json:"jurisdiction_code,omitempty"`

	// Tracing — mandatory at external boundaries; generated at gateway edge
	CorrelationID  string `json:"correlation_id"`            // UUID
	CausationID    string `json:"causation_id,omitempty"`    // UUID of the event that caused this one
	TraceID        string `json:"trace_id,omitempty"`        // OpenTelemetry trace ID
	IdempotencyKey string `json:"idempotency_key,omitempty"` // client-supplied dedup key

	// Evidence — mandatory for financial, legal, and compliance events
	EvidenceID string `json:"evidence_id,omitempty"` // UUID returned by Evidence Ledger

	// Payload — the domain-specific event body
	Payload interface{} `json:"payload"`
}

// Validate checks that all mandatory fields are present and correctly formatted.
// Returns a joined error listing all violations.
func (e *Envelope) Validate() error {
	var errs []error

	if e.EventID == "" {
		errs = append(errs, errors.New("event_id is required"))
	} else if _, err := uuid.Parse(e.EventID); err != nil {
		errs = append(errs, errors.New("event_id must be a valid UUID"))
	}

	if e.EventName == "" {
		errs = append(errs, errors.New("event_name is required"))
	}

	if e.EventVersion == "" {
		errs = append(errs, errors.New("event_version is required"))
	}

	if e.OccurredAt.IsZero() {
		errs = append(errs, errors.New("occurred_at is required"))
	}

	if e.ProducerService == "" {
		errs = append(errs, errors.New("producer_service is required"))
	}

	if e.TenantID == "" {
		errs = append(errs, errors.New("tenant_id is required"))
	} else if _, err := uuid.Parse(e.TenantID); err != nil {
		errs = append(errs, errors.New("tenant_id must be a valid UUID"))
	}

	if e.CorrelationID == "" {
		errs = append(errs, errors.New("correlation_id is required"))
	} else if _, err := uuid.Parse(e.CorrelationID); err != nil {
		errs = append(errs, errors.New("correlation_id must be a valid UUID"))
	}

	if e.Payload == nil {
		errs = append(errs, errors.New("payload must not be nil"))
	}

	return errors.Join(errs...)
}

// NewEventID generates a new random UUID v4 for use as an event_id.
func NewEventID() string {
	return uuid.New().String()
}
