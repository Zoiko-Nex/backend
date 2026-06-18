package dlq

import (
	"context"
	"time"
)

// DLQRecord is the aggregate root for the Dead Letter Queue bounded context.
// Failed outbound calls to external connectors land here instead of being lost.
type DLQRecord struct {
	DLQID               string    `json:"dlq_id"`
	ConnectorID         string    `json:"connector_id"`
	TenantID            string    `json:"tenant_id"`
	DataResidencyRegion string    `json:"data_residency_region"`
	EventType           string    `json:"event_type"`
	PayloadJSON         string    `json:"payload_json"`
	FailureReason       string    `json:"failure_reason"`
	RetryCount          int       `json:"retry_count"`
	Status              string    `json:"status"`
	CreatedAt           time.Time `json:"created_at"`
	UpdatedAt           time.Time `json:"updated_at"`
}

// DLQRepository is the persistence contract for the DLQRecord aggregate.
type DLQRepository interface {
	Create(ctx context.Context, r *DLQRecord) error
	GetByID(ctx context.Context, id string) (*DLQRecord, error)
	ListPending(ctx context.Context, tenantID string, limit int) ([]DLQRecord, error)
	Update(ctx context.Context, r *DLQRecord) error
}
