package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/integration-ecosystem/internal/domain/resultcode"
)

// ResultCodeRepository backs the ZN-INT-IDD-001 §8 result-code registry.
type ResultCodeRepository struct {
	pool *pgxpool.Pool
	tx   TxManager
}

// NewResultCodeRepository builds the repository over the given pool.
func NewResultCodeRepository(pool *pgxpool.Pool) *ResultCodeRepository {
	return &ResultCodeRepository{pool: pool, tx: NewTxManager(pool)}
}

const resultCodeColumns = `result_code_id, tenant_id, connector_id, code, COALESCE(message_match, ''),
	       code_family, severity, outcome_class, provider_resubmittable, requires_escalation,
	       message, COALESCE(reason, ''), COALESCE(action_to_fix, ''), source_document,
	       COALESCE(source_version, ''), is_active, version, created_at, created_by,
	       updated_at, updated_by`

func scanResultCode(row pgx.Row) (resultcode.Entry, error) {
	var e resultcode.Entry
	var severity, class string
	err := row.Scan(&e.ResultCodeID, &e.TenantID, &e.ConnectorID, &e.Code, &e.MessageMatch,
		&e.CodeFamily, &severity, &class, &e.ProviderResubmittable, &e.RequiresEscalation,
		&e.Message, &e.Reason, &e.ActionToFix, &e.SourceDocument,
		&e.SourceVersion, &e.IsActive, &e.Version, &e.CreatedAt, &e.CreatedBy,
		&e.UpdatedAt, &e.UpdatedBy)
	e.Severity = resultcode.Severity(severity)
	e.Class = resultcode.Class(class)
	return e, err
}

func (r *ResultCodeRepository) query(ctx context.Context, sql string, args ...any) ([]resultcode.Entry, error) {
	rows, err := GetQueryer(ctx, r.pool).Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]resultcode.Entry, 0)
	for rows.Next() {
		e, err := scanResultCode(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// List returns a connector's active rows, ordered for display.
func (r *ResultCodeRepository) List(ctx context.Context, connectorID string) ([]resultcode.Entry, error) {
	out, err := r.query(ctx, `
		SELECT `+resultCodeColumns+`
		  FROM integration.provider_result_codes
		 WHERE tenant_id = $1::uuid AND connector_id = $2::uuid AND is_active
		 ORDER BY code_family, code, COALESCE(message_match, '')`,
		GetTenantID(ctx), connectorID)
	if err != nil {
		return nil, fmt.Errorf("list result codes: %w", err)
	}
	return out, nil
}

// ForCode returns the active rows for one code.
func (r *ResultCodeRepository) ForCode(ctx context.Context, connectorID, code string) ([]resultcode.Entry, error) {
	out, err := r.query(ctx, `
		SELECT `+resultCodeColumns+`
		  FROM integration.provider_result_codes
		 WHERE tenant_id = $1::uuid AND connector_id = $2::uuid AND code = $3 AND is_active`,
		GetTenantID(ctx), connectorID, code)
	if err != nil {
		return nil, fmt.Errorf("look up result code %q: %w", code, err)
	}
	return out, nil
}

// Import upserts rows atomically: either the whole document is applied or none
// of it is, so a malformed row 150 cannot leave rows 1–149 half-imported.
//
// A row whose content is unchanged is not rewritten, so its version and
// updated_at keep meaning "when this code's meaning last changed".
func (r *ResultCodeRepository) Import(ctx context.Context, connectorID, actor string, entries []resultcode.Entry) (resultcode.ImportResult, error) {
	var result resultcode.ImportResult
	if err := resultcode.ValidateBatch(entries); err != nil {
		return result, err
	}
	tenantID := GetTenantID(ctx)

	err := r.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		db := GetQueryer(ctx, r.pool)

		var exists bool
		if err := db.QueryRow(ctx, `
			SELECT EXISTS (SELECT 1 FROM integration.connectors
			                WHERE connector_id = $1::uuid AND tenant_id = $2::uuid)`,
			connectorID, tenantID).Scan(&exists); err != nil {
			return fmt.Errorf("check connector: %w", err)
		}
		if !exists {
			return resultcode.ErrConnectorUnknown
		}

		for _, e := range entries {
			var inserted bool
			err := db.QueryRow(ctx, `
				INSERT INTO integration.provider_result_codes AS p
				    (tenant_id, connector_id, code, message_match, code_family, severity,
				     outcome_class, provider_resubmittable, requires_escalation, message,
				     reason, action_to_fix, source_document, source_version,
				     created_by, updated_by, correlation_id)
				VALUES ($1::uuid, $2::uuid, $3, NULLIF($4,''), $5, $6,
				        $7, $8, $9, $10,
				        NULLIF($11,''), NULLIF($12,''), $13, NULLIF($14,''),
				        $15, $15, $16)
				ON CONFLICT (connector_id, code, COALESCE(message_match, '')) DO UPDATE SET
				    code_family            = EXCLUDED.code_family,
				    severity               = EXCLUDED.severity,
				    outcome_class          = EXCLUDED.outcome_class,
				    provider_resubmittable = EXCLUDED.provider_resubmittable,
				    requires_escalation    = EXCLUDED.requires_escalation,
				    message                = EXCLUDED.message,
				    reason                 = EXCLUDED.reason,
				    action_to_fix          = EXCLUDED.action_to_fix,
				    source_document        = EXCLUDED.source_document,
				    source_version         = EXCLUDED.source_version,
				    is_active              = TRUE,
				    deleted_at             = NULL,
				    deleted_by             = NULL,
				    version                = p.version + 1,
				    updated_at             = NOW(),
				    updated_by             = EXCLUDED.updated_by,
				    correlation_id         = EXCLUDED.correlation_id
				 WHERE p.tenant_id = EXCLUDED.tenant_id
				   AND (p.code_family, p.severity, p.outcome_class, p.provider_resubmittable,
				        p.requires_escalation, p.message, p.reason, p.action_to_fix,
				        p.source_document, p.source_version, p.is_active)
				       IS DISTINCT FROM
				       (EXCLUDED.code_family, EXCLUDED.severity, EXCLUDED.outcome_class,
				        EXCLUDED.provider_resubmittable, EXCLUDED.requires_escalation,
				        EXCLUDED.message, EXCLUDED.reason, EXCLUDED.action_to_fix,
				        EXCLUDED.source_document, EXCLUDED.source_version, TRUE)
				RETURNING (xmax = 0)`,
				tenantID, connectorID, e.Code, e.MessageMatch, e.CodeFamily, string(e.Severity),
				string(e.Class), e.ProviderResubmittable, e.RequiresEscalation, e.Message,
				e.Reason, e.ActionToFix, e.SourceDocument, e.SourceVersion,
				actor, nullIfEmpty(GetCorrelationID(ctx)),
			).Scan(&inserted)

			switch {
			case errors.Is(err, pgx.ErrNoRows):
				// The WHERE on DO UPDATE suppressed a no-op rewrite.
				result.Unchanged++
			case err != nil:
				return fmt.Errorf("import result code %q: %w", e.Code, err)
			case inserted:
				result.Created++
				result.ChangedCodes = append(result.ChangedCodes, e.Code)
			default:
				result.Updated++
				result.ChangedCodes = append(result.ChangedCodes, e.Code)
			}
		}
		return nil
	})
	if err != nil {
		return resultcode.ImportResult{}, err
	}
	return result, nil
}
