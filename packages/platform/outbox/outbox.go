// Package outbox provides the canonical outbox row writer for ZoikoNex services.
//
// Every domain event MUST be written through this package within the same
// database transaction as the aggregate state change. Direct Kafka publishing
// from handlers is prohibited by ZN-ADR-010.
//
// Usage (inside a usecase transaction):
//
//	err = outbox.Write(ctx, tx, outbox.Entry{
//	    AggregateType: "Invoice",
//	    AggregateID:   invoice.InvoiceID,
//	    EventType:     "billing.invoice.issued.v1",
//	    Envelope:      env,
//	    SchemaVersion: "v1",
//	    TenantID:      tenantID,
//	    BrandID:       brandID,
//	})
package outbox

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/zoiko/zoikonex/packages/platform/eventenvelope"
)

// Querier is the minimal DB interface required by the outbox writer.
// Implemented by *sql.Tx, pgx Tx, and testable via mock.
type Querier interface {
	ExecContext(ctx context.Context, query string, args ...interface{}) (interface{}, error)
}

// Entry holds the data for a single outbox row.
type Entry struct {
	// Schema is the PostgreSQL schema name that owns this outbox table.
	// e.g. "billing", "ordering", "rating".
	Schema string

	// AggregateType identifies the domain entity type. e.g. "Invoice", "Order".
	AggregateType string

	// AggregateID is the UUID of the aggregate instance.
	AggregateID string

	// EventType is the full event name. e.g. "billing.invoice.issued.v1".
	EventType string

	// Envelope is the complete, validated event envelope.
	Envelope eventenvelope.Envelope

	// SchemaVersion is the registered schema version string. e.g. "v1".
	SchemaVersion string

	// TenantID is the tenant scope for the event. Must not be empty.
	TenantID string

	// BrandID is the brand scope. May be empty for tenant-level events.
	BrandID string
}

// Write inserts an outbox row within the provided transaction.
// The caller MUST have called Envelope.Validate() before invoking Write.
// Returns an error if serialisation fails or the insert fails.
func Write(ctx context.Context, tx Querier, e Entry) error {
	if e.TenantID == "" {
		return fmt.Errorf("outbox.Write: tenant_id must not be empty for event %q", e.EventType)
	}
	if e.AggregateType == "" || e.AggregateID == "" {
		return fmt.Errorf("outbox.Write: aggregate_type and aggregate_id are required")
	}
	if e.Schema == "" {
		return fmt.Errorf("outbox.Write: schema must not be empty")
	}

	// Set published_at to now so the relay can measure latency
	e.Envelope.PublishedAt = time.Now().UTC()

	payload, err := json.Marshal(e.Envelope)
	if err != nil {
		return fmt.Errorf("outbox.Write: marshal envelope: %w", err)
	}

	query := fmt.Sprintf(`
		INSERT INTO %s.outbox
			(aggregate_type, aggregate_id, event_type, payload_json, status,
			 schema_version, tenant_id, brand_id, created_at)
		VALUES
			($1, $2, $3, $4, 'PENDING', $5, $6, $7, NOW())
	`, e.Schema)

	_, err = tx.ExecContext(ctx, query,
		e.AggregateType,
		e.AggregateID,
		e.EventType,
		payload,
		e.SchemaVersion,
		e.TenantID,
		e.BrandID,
	)
	if err != nil {
		return fmt.Errorf("outbox.Write: insert outbox row: %w", err)
	}
	return nil
}
