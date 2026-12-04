package postgres

import (
	"context"
	"fmt"
	"time"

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
		       COUNT(*) FILTER (WHERE i.provider_result_class = 'UNMAPPED')
		  FROM integration.connector_invocations i
		  LEFT JOIN integration.connectors c
		    ON c.connector_id = i.connector_id AND c.tenant_id = i.tenant_id
		 WHERE i.created_at >= $1 AND i.created_at < $2
		 GROUP BY i.tenant_id, i.connector_id, c.connector_name, c.provider_name, i.provider_name
		HAVING COUNT(*) FILTER (WHERE i.outcome = 'RATE_LIMITED'
		                           OR i.provider_result_class IN ('RATE_LIMITED', 'AUTH_FAILURE', 'UNMAPPED')
		                           OR i.response_status IN (401, 429)
		                           OR (i.outcome = 'REJECTED' AND i.error_summary LIKE $3)) > 0`,
		from, to, invocation.LoginFailedPattern)
	if err != nil {
		return nil, fmt.Errorf("read connector signals: %w", err)
	}
	defer rows.Close()

	var out []scheduler.ConnectorSignals
	for rows.Next() {
		var s scheduler.ConnectorSignals
		if err := rows.Scan(&s.TenantID, &s.ConnectorID, &s.ConnectorName, &s.ProviderName,
			&s.LimiterRefusals, &s.ProviderThrottled, &s.AuthFailures, &s.Unmapped); err != nil {
			return nil, fmt.Errorf("scan connector signals: %w", err)
		}
		out = append(out, s)
	}
	return out, rows.Err()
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
	tag, err := tx.Exec(ctx, `
		INSERT INTO integration.incidents
		    (tenant_id, partner_name, severity, title, description, status)
		SELECT $1::uuid, $2, $3, $4, $5, 'OPEN'
		 WHERE NOT EXISTS (
		       SELECT 1 FROM integration.incidents
		        WHERE tenant_id = $1::uuid AND partner_name = $2 AND title = $4
		          AND status IN ('OPEN', 'INVESTIGATING'))`,
		tenantID, partnerName, severity, title, description)
	if err != nil {
		return false, fmt.Errorf("raise incident: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("raise incident: commit: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

var (
	_ scheduler.ConnectorSignalSource = (*ExtRepository)(nil)
	_ scheduler.OnceIncidentRaiser    = (*ExtRepository)(nil)
)
