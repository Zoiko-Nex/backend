package postgres

import (
	"context"
	"fmt"
	"time"

	"zoikonex/integration-ecosystem/internal/domain/connector"
	"zoikonex/integration-ecosystem/internal/domain/invocation"
	"zoikonex/integration-ecosystem/internal/scheduler"
)

// ConnectorSignals counts alert signals per connector from the invocation
// ledger for [from, to).
//
// Not tenant-filtered, like ListActiveReconciliationProfiles: the alert runner is
// a platform process acting for every tenant, and the tenant read from each row
// scopes the incident it raises (INT-ARC-016). Connectors with no signal are not
// returned.
func (r *ExtRepository) ConnectorSignals(ctx context.Context, from, to time.Time) ([]scheduler.ConnectorSignals, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT i.tenant_id::text, i.connector_id::text,
		       COALESCE(c.connector_name, ''), COALESCE(c.provider_name, i.provider_name, ''),
		       COUNT(*) FILTER (WHERE i.outcome = 'RATE_LIMITED'),
		       COUNT(*) FILTER (WHERE i.provider_result_class = 'RATE_LIMITED'
		                           OR (i.outcome <> 'RATE_LIMITED' AND i.response_status = 429)),
		       COUNT(*) FILTER (WHERE i.provider_result_class = 'AUTH_FAILURE'
		                           OR i.response_status = 401
		                           OR (i.outcome = 'REJECTED' AND i.error_summary LIKE $3)),
		       COUNT(*) FILTER (WHERE i.provider_result_class = 'UNMAPPED'),
		       COUNT(*) FILTER (WHERE i.outcome = 'REJECTED' AND i.error_summary LIKE $4),
		       COUNT(*) FILTER (WHERE i.outcome = 'REJECTED' AND i.error_summary LIKE $5)
		  FROM integration.connector_invocations i
		  LEFT JOIN integration.connectors c
		    ON c.connector_id = i.connector_id AND c.tenant_id = i.tenant_id
		 WHERE i.created_at >= $1 AND i.created_at < $2
		 GROUP BY i.tenant_id, i.connector_id, c.connector_name, c.provider_name, i.provider_name
		HAVING COUNT(*) FILTER (WHERE i.outcome = 'RATE_LIMITED'
		                           OR i.provider_result_class IN ('RATE_LIMITED', 'AUTH_FAILURE', 'UNMAPPED')
		                           OR i.response_status IN (401, 429)
		                           OR (i.outcome = 'REJECTED' AND (i.error_summary LIKE $3
		                                OR i.error_summary LIKE $4 OR i.error_summary LIKE $5))) > 0`,
		from, to, invocation.LoginFailedPattern, invocation.BreakerOpenPattern, invocation.BulkheadFullPattern)
	if err != nil {
		return nil, fmt.Errorf("read connector signals: %w", err)
	}
	defer rows.Close()

	var out []scheduler.ConnectorSignals
	for rows.Next() {
		var s scheduler.ConnectorSignals
		if err := rows.Scan(&s.TenantID, &s.ConnectorID, &s.ConnectorName, &s.ProviderName,
			&s.LimiterRefusals, &s.ProviderThrottled, &s.AuthFailures, &s.Unmapped,
			&s.BreakerOpen, &s.BulkheadFull); err != nil {
			return nil, fmt.Errorf("scan connector signals: %w", err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	return r.withRefusedCallbacks(ctx, out, from, to)
}

// withRefusedCallbacks adds the callback sources refused in [from, to) to the
// signals, as a new entry for a connector with no invocation signal. A
// connector whose callbacks are all refused may make no failing call at all —
// its writes simply stay PENDING — so this cannot ride on the ledger query.
func (r *ExtRepository) withRefusedCallbacks(ctx context.Context, signals []scheduler.ConnectorSignals, from, to time.Time) ([]scheduler.ConnectorSignals, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT f.tenant_id::text, f.connector_id::text,
		       COALESCE(c.connector_name, ''), COALESCE(c.provider_name, ''),
		       array_agg(f.source_address ORDER BY f.source_address)
		  FROM integration.provider_callback_refusals f
		  LEFT JOIN integration.connectors c
		    ON c.connector_id = f.connector_id AND c.tenant_id = f.tenant_id
		 WHERE f.last_seen_at >= $1 AND f.last_seen_at < $2 AND f.deleted_at IS NULL
		 GROUP BY f.tenant_id, f.connector_id, c.connector_name, c.provider_name`, from, to)
	if err != nil {
		return nil, fmt.Errorf("read refused callbacks: %w", err)
	}
	defer rows.Close()

	index := map[string]int{}
	for i, s := range signals {
		index[s.TenantID+"/"+s.ConnectorID] = i
	}
	for rows.Next() {
		var s scheduler.ConnectorSignals
		if err := rows.Scan(&s.TenantID, &s.ConnectorID, &s.ConnectorName, &s.ProviderName,
			&s.RefusedCallbackSources); err != nil {
			return nil, fmt.Errorf("scan refused callbacks: %w", err)
		}
		if i, ok := index[s.TenantID+"/"+s.ConnectorID]; ok {
			signals[i].RefusedCallbackSources = s.RefusedCallbackSources
			continue
		}
		signals = append(signals, s)
	}
	return signals, rows.Err()
}

// ConnectorsOfProvider lists every tenant's usable connectors of one type and
// provider. Not tenant-filtered, for the same reason as ConnectorSignals; only
// the fields a background check needs are filled.
func (r *ExtRepository) ConnectorsOfProvider(ctx context.Context, connectorType, providerName string) ([]connector.Connector, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT tenant_id::text, connector_id::text, connector_name, provider_name
		  FROM integration.connectors
		 WHERE connector_type = $1 AND provider_name = $2 AND NOT (status = ANY($3::text[]))
		 ORDER BY tenant_id, connector_id`,
		connectorType, providerName, []string{connector.StatusSuspended, connector.StatusDecommissioning, connector.StatusArchived})
	if err != nil {
		return nil, fmt.Errorf("list connectors of provider: %w", err)
	}
	defer rows.Close()
	var out []connector.Connector
	for rows.Next() {
		var c connector.Connector
		if err := rows.Scan(&c.TenantID, &c.ConnectorID, &c.ConnectorName, &c.ProviderName); err != nil {
			return nil, fmt.Errorf("scan connector of provider: %w", err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// IncidentRecorded reports whether an incident with this title was ever opened
// for the tenant and partner, whatever its status now.
func (r *ExtRepository) IncidentRecorded(ctx context.Context, tenantID, partnerName, title string) (bool, error) {
	var found bool
	err := r.pool.QueryRow(ctx, `SELECT EXISTS (
		SELECT 1 FROM integration.incidents WHERE tenant_id = $1::uuid AND partner_name = $2 AND title = $3)`,
		tenantID, partnerName, title).Scan(&found)
	if err != nil {
		return false, fmt.Errorf("look up incident: %w", err)
	}
	return found, nil
}

// RaiseIncidentOnce opens an incident unless one with the same tenant, partner
// and title is still OPEN or INVESTIGATING.
//
// The check and the insert run under a transaction-scoped advisory lock on that
// key, so two replicas evaluating the same window open one incident, not two.
func (r *ExtRepository) RaiseIncidentOnce(ctx context.Context, tenantID, partnerName, severity, title, description string) (bool, error) {
	if partnerName == "" {
		partnerName = "unknown"
	}
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("raise incident: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`,
		"incident:"+tenantID+":"+partnerName+":"+title); err != nil {
		return false, fmt.Errorf("raise incident: lock: %w", err)
	}
	opened, err := insertIncident(ctx, tx, tenantID, partnerName, severity, title, description, true)
	if err != nil {
		return false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("raise incident: commit: %w", err)
	}
	return opened, nil
}

var (
	_ scheduler.ConnectorSignalSource = (*ExtRepository)(nil)
	_ scheduler.OnceIncidentRaiser    = (*ExtRepository)(nil)
)
