package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/integration-ecosystem/internal/domain/callback"
)

// CallbackRepository backs provider callback endpoints and received
// notifications (ZN-INT-IDD-001 §7).
type CallbackRepository struct {
	pool *pgxpool.Pool
	tx   TxManager
}

// NewCallbackRepository builds the repository over the given pool.
func NewCallbackRepository(pool *pgxpool.Pool) *CallbackRepository {
	return &CallbackRepository{pool: pool, tx: NewTxManager(pool)}
}

const endpointColumns = `callback_endpoint_id, tenant_id, connector_id,
	       ARRAY(SELECT host(c) || '/' || masklen(c) FROM unnest(allowed_source_cidrs) c),
	       enforce_source_allowlist, port_out_unavailable_code, redelivery_window_seconds, token_hash,
	       created_at, created_by, updated_at`

func scanEndpoint(row pgx.Row) (*callback.Endpoint, error) {
	var e callback.Endpoint
	var hash string
	var windowSeconds int
	err := row.Scan(&e.CallbackEndpointID, &e.TenantID, &e.ConnectorID, &e.AllowedSourceCIDRs,
		&e.EnforceSourceAllowlist, &e.PortOutUnavailableCode, &windowSeconds, &hash, &e.CreatedAt, &e.CreatedBy, &e.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, callback.ErrEndpointNotFound
	}
	if err != nil {
		return nil, err
	}
	e.WithTokenHash(hash)
	e.RedeliveryWindow = time.Duration(windowSeconds) * time.Second
	return &e, nil
}

// EndpointByID is the one lookup without a tenant predicate: the caller is the
// provider, which has no ZoikoNex identity, and the endpoint row is what
// establishes the tenant for everything after it.
func (r *CallbackRepository) EndpointByID(ctx context.Context, endpointID string) (*callback.Endpoint, error) {
	return scanEndpoint(GetQueryer(ctx, r.pool).QueryRow(ctx, `
		SELECT `+endpointColumns+`
		  FROM integration.provider_callback_endpoints
		 WHERE callback_endpoint_id = $1::uuid AND is_active`, endpointID))
}

func (r *CallbackRepository) ActiveEndpoint(ctx context.Context, connectorID string) (*callback.Endpoint, error) {
	return scanEndpoint(GetQueryer(ctx, r.pool).QueryRow(ctx, `
		SELECT `+endpointColumns+`
		  FROM integration.provider_callback_endpoints
		 WHERE tenant_id = $1::uuid AND connector_id = $2::uuid AND is_active`,
		GetTenantID(ctx), connectorID))
}

// CreateEndpoint creates the connector's endpoint. With rotate it first retires
// the active one — the old URL stops working the moment the new one exists,
// which is what rotation means. Without rotate an active endpoint is
// ErrEndpointExists: a retried create must not kill the URL the provider holds.
func (r *CallbackRepository) CreateEndpoint(ctx context.Context, connectorID, actor, tokenHash string, s callback.Settings, rotate bool) (*callback.Endpoint, error) {
	var out *callback.Endpoint
	err := r.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		db := GetQueryer(ctx, r.pool)
		// The connector row is locked so two creates cannot both see "none active".
		var brandID, region string
		err := db.QueryRow(ctx, `SELECT brand_id::text, data_residency_region FROM integration.connectors
		                          WHERE connector_id = $1::uuid AND tenant_id = $2::uuid FOR UPDATE`,
			connectorID, GetTenantID(ctx)).Scan(&brandID, &region)
		if errors.Is(err, pgx.ErrNoRows) {
			return callback.ErrEndpointNotFound
		}
		if err != nil {
			return err
		}
		tag, err := db.Exec(ctx, `
			UPDATE integration.provider_callback_endpoints
			   SET is_active = FALSE, deleted_at = NOW(), deleted_by = $3, updated_at = NOW(), updated_by = $3,
			       version = version + 1
			 WHERE tenant_id = $1::uuid AND connector_id = $2::uuid AND is_active AND $4`,
			GetTenantID(ctx), connectorID, actor, rotate)
		if err != nil {
			return fmt.Errorf("retire previous endpoint: %w", err)
		}
		if !rotate || tag.RowsAffected() == 0 {
			var active bool
			if err := db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM integration.provider_callback_endpoints
			                             WHERE tenant_id = $1::uuid AND connector_id = $2::uuid AND is_active)`,
				GetTenantID(ctx), connectorID).Scan(&active); err != nil {
				return err
			}
			if active {
				return callback.ErrEndpointExists
			}
		}
		out, err = scanEndpoint(db.QueryRow(ctx, `
			INSERT INTO integration.provider_callback_endpoints
			    (tenant_id, brand_id, data_residency_region, connector_id, token_hash, allowed_source_cidrs,
			     enforce_source_allowlist, port_out_unavailable_code, redelivery_window_seconds,
			     created_by, updated_by, correlation_id)
			VALUES ($1::uuid, $2::uuid, $3, $4::uuid, $5, $6::cidr[], $7, $8, $9, $10, $10, $11)
			RETURNING `+endpointColumns,
			GetTenantID(ctx), brandID, region, connectorID, tokenHash, s.AllowedSourceCIDRs, s.EnforceSourceAllowlist,
			s.PortOutUnavailableCode, int(s.RedeliveryWindow/time.Second), actor, nullIfEmpty(GetCorrelationID(ctx))))
		return err
	})
	return out, err
}

func (r *CallbackRepository) UpdateEndpoint(ctx context.Context, connectorID, endpointID, actor string, s callback.Settings) (*callback.Endpoint, error) {
	return scanEndpoint(GetQueryer(ctx, r.pool).QueryRow(ctx, `
		UPDATE integration.provider_callback_endpoints
		   SET allowed_source_cidrs = $4::cidr[], enforce_source_allowlist = $5,
		       port_out_unavailable_code = $6, redelivery_window_seconds = $7,
		       updated_at = NOW(), updated_by = $8, version = version + 1
		 WHERE tenant_id = $1::uuid AND connector_id = $2::uuid AND callback_endpoint_id = $3::uuid AND is_active
		RETURNING `+endpointColumns,
		GetTenantID(ctx), connectorID, endpointID, s.AllowedSourceCIDRs, s.EnforceSourceAllowlist,
		s.PortOutUnavailableCode, int(s.RedeliveryWindow/time.Second), actor))
}

// lockKey namespaces the advisory locks taken here.
func lockKey(parts ...string) string {
	key := "integration.provider_callbacks"
	for _, p := range parts {
		key += ":" + p
	}
	return key
}

// Record stores a notification, or counts a redelivery. The digest is locked
// for the rest of the transaction, so two replicas receiving the same
// redelivery at once cannot both store it.
func (r *CallbackRepository) Record(ctx context.Context, rec *callback.Received, d callback.Dedup) (*callback.Received, error) {
	db := GetQueryer(ctx, r.pool)
	if !d.Never {
		if _, err := db.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`,
			lockKey("digest", rec.ConnectorID, rec.PayloadDigest)); err != nil {
			return nil, fmt.Errorf("lock callback digest: %w", err)
		}
		var prior callback.Received
		err := db.QueryRow(ctx, `
			UPDATE integration.provider_callbacks
			   SET delivery_count = delivery_count + 1, last_delivered_at = clock_timestamp()
			 WHERE callback_id = (
			       SELECT callback_id FROM integration.provider_callbacks
			        WHERE tenant_id = $1::uuid AND connector_id = $2::uuid AND payload_digest = $3
			          AND ($4::bigint = 0 OR received_at > clock_timestamp() - make_interval(secs => $4::bigint))
			        ORDER BY received_at DESC LIMIT 1)
			RETURNING callback_id, status, COALESCE(provider_transaction_id,''), COALESCE(outcome,''),
			          outcome_final, COALESCE(result_code,''), request_type, delivery_count, received_at`,
			rec.TenantID, rec.ConnectorID, rec.PayloadDigest, int64(d.Within/time.Second),
		).Scan(&prior.CallbackID, &prior.Status, &prior.ProviderTransactionID, &prior.Outcome,
			&prior.OutcomeFinal, &prior.ResultCode, &prior.RequestType, &prior.DeliveryCount, &prior.ReceivedAt)
		switch {
		case err == nil:
			prior.TenantID, prior.ConnectorID = rec.TenantID, rec.ConnectorID
			return &prior, nil
		case !errors.Is(err, pgx.ErrNoRows):
			return nil, fmt.Errorf("find prior delivery: %w", err)
		}
	}
	err := db.QueryRow(ctx, `
		INSERT INTO integration.provider_callbacks
		    (callback_id, tenant_id, brand_id, data_residency_region, connector_id, callback_endpoint_id,
		     request_type, provider_transaction_id, batch_id, payload_digest, payload_json, result_code,
		     result_class, outcome, outcome_final, matched_invocation_id, status, answered_code, source_ip,
		     correlation_id, created_by, updated_by)
		SELECT COALESCE(NULLIF($1,'')::uuid, gen_random_uuid()), c.tenant_id, c.brand_id, c.data_residency_region,
		       c.connector_id, $3::uuid, $4, NULLIF($5,''), NULLIF($6,''), $7, $8::jsonb, NULLIF($9,''),
		       NULLIF($10,''), NULLIF($11,''), $12, NULLIF($13,'')::uuid, $14, NULLIF($15,''),
		       NULLIF($16,'')::inet, $17, $18, $18
		  FROM integration.connectors c
		 WHERE c.tenant_id = $2::uuid AND c.connector_id = $19::uuid
		RETURNING callback_id, received_at`,
		rec.CallbackID, rec.TenantID, rec.CallbackEndpointID, rec.RequestType, rec.ProviderTransactionID,
		rec.BatchID, rec.PayloadDigest, string(rec.PayloadJSON), rec.ResultCode, rec.ResultClass,
		rec.Outcome, rec.OutcomeFinal, rec.MatchedInvocationID, rec.Status, rec.AnsweredCode, rec.SourceIP,
		nullIfEmpty(GetCorrelationID(ctx)), "callback-endpoint:"+rec.CallbackEndpointID, rec.ConnectorID,
	).Scan(&rec.CallbackID, &rec.ReceivedAt)
	if err != nil {
		return nil, fmt.Errorf("record callback: %w", err)
	}
	rec.DeliveryCount = 1
	return nil, nil
}

// LockTransaction takes the lock that the receiver and the late matcher share,
// so a notification and the invocation it answers cannot pass each other: one
// of them always sees the other committed.
func (r *CallbackRepository) LockTransaction(ctx context.Context, connectorID, providerTransactionID string) error {
	_, err := GetQueryer(ctx, r.pool).Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`,
		lockKey("txn", connectorID, providerTransactionID))
	if err != nil {
		return fmt.Errorf("lock transaction id: %w", err)
	}
	return nil
}

// Complete records the outcome a notification reports on the invocation that
// sent its transaction id. The newest such invocation is the one (ids are
// unique per request, so there is normally one). A final outcome is never
// overwritten; a hold — a port awaiting resolution — or a pending outcome is.
func (r *CallbackRepository) Complete(ctx context.Context, c callback.Completion) (callback.Completed, error) {
	db := GetQueryer(ctx, r.pool)
	var id string
	var final bool
	err := db.QueryRow(ctx, `
		SELECT invocation_id::text, completion_final FROM integration.connector_invocations
		 WHERE tenant_id = $1::uuid AND connector_id = $2::uuid AND provider_transaction_id = $3
		 ORDER BY created_at DESC LIMIT 1
		   FOR UPDATE`,
		GetTenantID(ctx), c.ConnectorID, c.ProviderTransactionID).Scan(&id, &final)
	if errors.Is(err, pgx.ErrNoRows) {
		return callback.Completed{}, nil
	}
	if err != nil {
		return callback.Completed{}, fmt.Errorf("find invocation: %w", err)
	}
	if final {
		return callback.Completed{InvocationID: id}, nil
	}
	if _, err := db.Exec(ctx, `
		UPDATE integration.connector_invocations
		   SET completed_outcome = $3, completed_result_code = NULLIF($4,''), completion_final = $5,
		       completed_at = NOW(), completion_callback_id = $6::uuid
		 WHERE tenant_id = $1::uuid AND invocation_id = $2::uuid`,
		GetTenantID(ctx), id, c.Outcome, c.ResultCode, c.Final, c.CallbackID); err != nil {
		return callback.Completed{}, fmt.Errorf("complete invocation: %w", err)
	}
	return callback.Completed{InvocationID: id, Applied: true}, nil
}

// Unmatched lists notifications still waiting for the invocation with this
// transaction id, oldest first, so applying them in order leaves the newest
// non-final word — or the first final one — in place.
func (r *CallbackRepository) Unmatched(ctx context.Context, connectorID, providerTransactionID string) ([]callback.Received, error) {
	rows, err := GetQueryer(ctx, r.pool).Query(ctx, `
		SELECT callback_id, request_type, COALESCE(outcome,''), outcome_final, COALESCE(result_code,''), received_at
		  FROM integration.provider_callbacks
		 WHERE tenant_id = $1::uuid AND connector_id = $2::uuid AND provider_transaction_id = $3
		   AND status = 'UNMATCHED'
		 ORDER BY received_at, callback_id
		   FOR UPDATE`,
		GetTenantID(ctx), connectorID, providerTransactionID)
	if err != nil {
		return nil, fmt.Errorf("list unmatched callbacks: %w", err)
	}
	defer rows.Close()
	out := make([]callback.Received, 0)
	for rows.Next() {
		c := callback.Received{TenantID: GetTenantID(ctx), ConnectorID: connectorID, ProviderTransactionID: providerTransactionID}
		if err := rows.Scan(&c.CallbackID, &c.RequestType, &c.Outcome, &c.OutcomeFinal, &c.ResultCode, &c.ReceivedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (r *CallbackRepository) Resolve(ctx context.Context, callbackID, status, matchedInvocationID string) error {
	_, err := GetQueryer(ctx, r.pool).Exec(ctx, `
		UPDATE integration.provider_callbacks
		   SET status = $3, matched_invocation_id = NULLIF($4,'')::uuid,
		       updated_at = NOW(), version = version + 1
		 WHERE tenant_id = $1::uuid AND callback_id = $2::uuid`,
		GetTenantID(ctx), callbackID, status, matchedInvocationID)
	if err != nil {
		return fmt.Errorf("resolve callback: %w", err)
	}
	return nil
}

func (r *CallbackRepository) ListReceived(ctx context.Context, connectorID string, limit int) ([]callback.Received, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := GetQueryer(ctx, r.pool).Query(ctx, `
		SELECT callback_id, connector_id, request_type, COALESCE(provider_transaction_id,''),
		       COALESCE(batch_id,''), COALESCE(result_code,''), COALESCE(result_class,''),
		       COALESCE(outcome,''), outcome_final, COALESCE(matched_invocation_id::text,''), status,
		       COALESCE(answered_code,''), received_at, delivery_count
		  FROM integration.provider_callbacks
		 WHERE tenant_id = $1::uuid AND connector_id = $2::uuid
		 ORDER BY received_at DESC
		 LIMIT $3`, GetTenantID(ctx), connectorID, limit)
	if err != nil {
		return nil, fmt.Errorf("list callbacks: %w", err)
	}
	defer rows.Close()
	out := make([]callback.Received, 0)
	for rows.Next() {
		var c callback.Received
		if err := rows.Scan(&c.CallbackID, &c.ConnectorID, &c.RequestType, &c.ProviderTransactionID,
			&c.BatchID, &c.ResultCode, &c.ResultClass, &c.Outcome, &c.OutcomeFinal, &c.MatchedInvocationID,
			&c.Status, &c.AnsweredCode, &c.ReceivedAt, &c.DeliveryCount); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// RecordRefusal upserts the endpoint's row for this source and reason. The
// tenant, brand and residency are the endpoint's own, read in the same
// statement, so a refusal can never be filed under another tenant.
func (r *CallbackRepository) RecordRefusal(ctx context.Context, ep callback.Endpoint, sourceAddress, reason string) error {
	_, err := GetQueryer(ctx, r.pool).Exec(ctx, `
		INSERT INTO integration.provider_callback_refusals
		       (tenant_id, brand_id, data_residency_region, connector_id, callback_endpoint_id,
		        source_address, reason)
		SELECT e.tenant_id, e.brand_id, e.data_residency_region, e.connector_id, e.callback_endpoint_id,
		       $2, $3
		  FROM integration.provider_callback_endpoints e
		 WHERE e.callback_endpoint_id = $1::uuid
		ON CONFLICT (callback_endpoint_id, source_address, reason) DO UPDATE
		   SET refusal_count = integration.provider_callback_refusals.refusal_count + 1,
		       last_seen_at  = NOW(),
		       updated_at    = NOW(),
		       version       = integration.provider_callback_refusals.version + 1`,
		ep.CallbackEndpointID, sourceAddress, reason)
	if err != nil {
		return fmt.Errorf("record callback refusal: %w", err)
	}
	return nil
}

// ListRefusals lists the connector's refused sources for the caller's tenant.
func (r *CallbackRepository) ListRefusals(ctx context.Context, connectorID string) ([]callback.Refusal, error) {
	rows, err := GetQueryer(ctx, r.pool).Query(ctx, `
		SELECT refusal_id::text, connector_id::text, callback_endpoint_id::text, source_address,
		       reason, refusal_count, first_seen_at, last_seen_at
		  FROM integration.provider_callback_refusals
		 WHERE tenant_id = $1::uuid AND connector_id = $2::uuid AND deleted_at IS NULL
		 ORDER BY last_seen_at DESC
		 LIMIT 200`, GetTenantID(ctx), connectorID)
	if err != nil {
		return nil, fmt.Errorf("list callback refusals: %w", err)
	}
	defer rows.Close()
	var out []callback.Refusal
	for rows.Next() {
		var f callback.Refusal
		if err := rows.Scan(&f.RefusalID, &f.ConnectorID, &f.CallbackEndpointID, &f.SourceAddress,
			&f.Reason, &f.Count, &f.FirstSeenAt, &f.LastSeenAt); err != nil {
			return nil, fmt.Errorf("scan callback refusal: %w", err)
		}
		out = append(out, f)
	}
	return out, rows.Err()
}
