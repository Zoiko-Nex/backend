package audit

import (
	"context"
	"time"
)

type AuditTrail struct {
	ID           string    `json:"id"`
	TenantID     string    `json:"tenant_id"`
	EventType    string    `json:"event_type"`
	ActorID      string    `json:"actor_id"`
	ActorType    string    `json:"actor_type"`
	ClientIP     string    `json:"client_ip"`
	UserAgent    string    `json:"user_agent"`
	PayloadJSON  string    `json:"payload_json"`
	RowSignature string    `json:"row_signature"`
	Timestamp    time.Time `json:"timestamp"`
}

type Outbox struct {
	ID            string    `json:"id"`
	AggregateType string    `json:"aggregate_type"`
	AggregateID   string    `json:"aggregate_id"`
	EventType     string    `json:"event_type"`
	PayloadJSON   string    `json:"payload_json"`
	CreatedAt     time.Time `json:"created_at"`
	Status        string    `json:"status"`
}

type AuditTrailRepository interface {
	Create(ctx context.Context, log *AuditTrail) error
	List(ctx context.Context, tenantID, actorID, eventType string, startTime, endTime time.Time, limit int, cursor string) ([]AuditTrail, string, error)
	// CreateChained appends the next row in this tenant's evidence hash
	// chain atomically: it serializes concurrent callers for the same
	// tenant, reads the current last row's signature, calls build with it to
	// construct the new row (whose own signature chains off that value), and
	// inserts it — all within one transaction/lock. A plain "read last
	// signature, then insert" with no lock between the two lets two
	// concurrent writers read the same preceding signature and both insert,
	// forking the chain (and permanently breaking VerifySignature for both
	// branches). build returning an error aborts before any insert happens.
	CreateChained(ctx context.Context, tenantID string, build func(precedingSig string) (*AuditTrail, error)) (*AuditTrail, error)
}

type OutboxRepository interface {
	Create(ctx context.Context, msg *Outbox) error
	GetPending(ctx context.Context, limit int) ([]Outbox, error)
	MarkProcessed(ctx context.Context, id string) error
}
