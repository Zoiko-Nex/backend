package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/integration-ecosystem/internal/domain/inboundwebhook"
)

// InboundWebhookRepository backs the §17.1 receipt path.
type InboundWebhookRepository struct {
	pool *pgxpool.Pool
}

// NewInboundWebhookRepository builds the repository over the given pool.
func NewInboundWebhookRepository(pool *pgxpool.Pool) *InboundWebhookRepository {
	return &InboundWebhookRepository{pool: pool}
}

// FindEndpoint loads the endpoint together with the connection state the
// resolver needs.
//
// The connection's status is part of the join rather than a check afterwards,
// so INT-ARC-003 disablement takes effect on the receipt path directly: a
// connection in INBOUND_DISABLED, QUARANTINE or DISABLED has no endpoint to
// find, and the caller cannot forget to look.
func (r *InboundWebhookRepository) FindEndpoint(ctx context.Context, connectionID, environment string) (inboundwebhook.Endpoint, error) {
	var (
		e                inboundwebhook.Endpoint
		scheme, mode     string
		routingAttribute *string
	)
	err := r.pool.QueryRow(ctx, `
		SELECT ep.endpoint_id, ep.connection_id, ep.tenant_id, ep.provider_name,
		       ep.signature_scheme, ep.signature_header, ep.tolerance_seconds,
		       c.connection_mode,
		       (SELECT rk.routing_attribute
		          FROM integration.tenant_routing_keys rk
		         WHERE rk.connection_id = c.connection_id AND rk.is_active
		         LIMIT 1)
		  FROM integration.inbound_webhook_endpoints ep
		  JOIN integration.integration_connections c ON c.connection_id = ep.connection_id
		 WHERE ep.connection_id = $1::uuid
		   AND ep.environment = $2
		   AND ep.status = 'ACTIVE'
		   AND c.status NOT IN ('INBOUND_DISABLED','QUARANTINE','DISABLED')
		   AND c.kill_switched_at IS NULL`,
		connectionID, environment,
	).Scan(&e.EndpointID, &e.ConnectionID, &e.TenantID, &e.ProviderName,
		&scheme, &e.SignatureHeader, &e.ToleranceSeconds, &mode, &routingAttribute)
	if errors.Is(err, pgx.ErrNoRows) {
		return inboundwebhook.Endpoint{}, inboundwebhook.ErrEndpointNotFound
	}
	if err != nil {
		return inboundwebhook.Endpoint{}, fmt.Errorf("find inbound endpoint: %w", err)
	}

	e.Scheme = inboundwebhook.SignatureScheme(scheme)
	e.Mode = inboundwebhook.ConnectionMode(mode)
	if routingAttribute != nil {
		e.RoutingAttribute = *routingAttribute
	}
	return e, nil
}

// EndpointSecret returns the sealed verification secret for an endpoint. It is
// separate from FindEndpoint so the ciphertext is fetched only on the path that
// unseals it, and never travels with an endpoint being listed for the console.
func (r *InboundWebhookRepository) EndpointSecret(ctx context.Context, endpointID string) (string, error) {
	var ciphertext string
	err := r.pool.QueryRow(ctx,
		`SELECT secret_ciphertext FROM integration.inbound_webhook_endpoints WHERE endpoint_id = $1::uuid`,
		endpointID,
	).Scan(&ciphertext)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", inboundwebhook.ErrEndpointNotFound
	}
	if err != nil {
		return "", fmt.Errorf("load endpoint secret: %w", err)
	}
	return ciphertext, nil
}

// RoutingKeys returns the active routing keys for a connection (INT-TEN-003).
func (r *InboundWebhookRepository) RoutingKeys(ctx context.Context, connectionID string) ([]inboundwebhook.TenantRoute, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT routing_attribute, routing_value, tenant_id
		  FROM integration.tenant_routing_keys
		 WHERE connection_id = $1::uuid AND is_active`,
		connectionID)
	if err != nil {
		return nil, fmt.Errorf("load routing keys: %w", err)
	}
	defer rows.Close()

	out := make([]inboundwebhook.TenantRoute, 0)
	for rows.Next() {
		var route inboundwebhook.TenantRoute
		if err := rows.Scan(&route.RoutingAttribute, &route.RoutingValue, &route.TenantID); err != nil {
			return nil, fmt.Errorf("scan routing key: %w", err)
		}
		out = append(out, route)
	}
	return out, rows.Err()
}

// RecordEvent persists a verified receipt (INT-WHK-007: durable before the
// acknowledgement, so an ack never outruns the record it is acknowledging).
//
// Deduplication is the unique index on (connection_id, provider_event_id), not a
// SELECT-then-INSERT: two concurrent deliveries of the same provider event are
// exactly what a provider's own retry produces, and a check-then-write would let
// both through.
func (r *InboundWebhookRepository) RecordEvent(ctx context.Context, ev inboundwebhook.ReceivedEvent) (string, error) {
	var id string
	err := r.pool.QueryRow(ctx, `
		INSERT INTO integration.inbound_webhook_events
		    (endpoint_id, connection_id, tenant_id, provider_name,
		     provider_event_id, provider_event_type, payload_json, correlation_id)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5, $6, $7, $8)
		RETURNING inbound_event_id`,
		ev.EndpointID, ev.ConnectionID, ev.TenantID, ev.ProviderName,
		ev.ProviderEventID, ev.ProviderEventType, ev.Payload, nullIfEmpty(ev.CorrelationID),
	).Scan(&id)

	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return "", inboundwebhook.ErrDuplicateEvent
	}
	if err != nil {
		return "", fmt.Errorf("record inbound webhook event: %w", err)
	}
	return id, nil
}

// MarkPublished records that the receipt reached the outbox.
func (r *InboundWebhookRepository) MarkPublished(ctx context.Context, inboundEventID string) error {
	_, err := r.pool.Exec(ctx, `
		UPDATE integration.inbound_webhook_events
		   SET status = 'PUBLISHED', processed_at = NOW()
		 WHERE inbound_event_id = $1::uuid`,
		inboundEventID)
	if err != nil {
		return fmt.Errorf("mark inbound event published: %w", err)
	}
	return nil
}

// Quarantine records a refused message (INT-REL-004, INT-WHK-003, INT-TEN-004).
//
// This is the first writer this table has had. It was created by migration
// 000009 with a read endpoint and no insert path anywhere in the service, so
// every case the standard routes to quarantine had nowhere to go.
//
// The payload itself is deliberately not stored. It failed verification, so it
// is unauthenticated input of unknown provenance that may carry personal data
// (INT-DPR-003). PayloadRef carries a digest instead: enough to correlate a
// repeat of the same forged body, not enough to retain its contents.
func (r *InboundWebhookRepository) Quarantine(ctx context.Context, e inboundwebhook.QuarantineEntry) error {
	headers, err := json.Marshal(e.Headers)
	if err != nil {
		headers = []byte("{}")
	}
	_, err = r.pool.Exec(ctx, `
		INSERT INTO integration.quarantine_records
		    (tenant_id, connection_id, source_type, reason_code, description,
		     raw_payload_ref, headers_json, correlation_id, status)
		VALUES (NULLIF($1,'')::uuid, NULLIF($2,'')::uuid, $3, $4, $5, $6, $7, $8, 'QUARANTINED')`,
		e.TenantID, e.ConnectionID, e.SourceType, e.ReasonCode,
		truncate(e.Description, 500), truncate(e.PayloadRef, 255),
		headers, nullIfEmpty(e.CorrelationID))
	if err != nil {
		return fmt.Errorf("quarantine record: %w", err)
	}
	return nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
