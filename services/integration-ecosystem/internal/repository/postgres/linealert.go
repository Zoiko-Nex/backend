package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/integration-ecosystem/internal/domain/linealert"
)

type lineAlertRepository struct{ pool *pgxpool.Pool }

// NewLineAlertRepository stores port-out and SIM-change customer alerts and
// each connector's alert settings (000038).
func NewLineAlertRepository(pool *pgxpool.Pool) linealert.Repository {
	return &lineAlertRepository{pool: pool}
}

const zeroBrandSQL = `'00000000-0000-0000-0000-000000000000'::uuid`

// Enqueue joins the caller's transaction when there is one, so a port-out
// answer and its alert are stored together.
func (r *lineAlertRepository) Enqueue(ctx context.Context, a *linealert.Alert) (bool, error) {
	err := GetQueryer(ctx, r.pool).QueryRow(ctx, `INSERT INTO integration.line_alerts
		(tenant_id, brand_id, connector_id, request_type, source_ref, decision, msisdn, iccid, msisdn_last4,
		 correlation_id, created_by, updated_by, source_system)
		VALUES ($1::uuid, COALESCE(NULLIF($2,'')::uuid, `+zeroBrandSQL+`), $3::uuid, $4, $5, NULLIF($6,''), $7, $8, $9,
		        NULLIF($10,''), 'integration-ecosystem', 'integration-ecosystem', 'LINE_PROTECTION')
		ON CONFLICT (connector_id, request_type, source_ref) DO NOTHING
		RETURNING alert_id::text, status, created_at`,
		a.TenantID, a.BrandID, a.ConnectorID, a.RequestType, a.SourceRef, a.Decision, a.MSISDN, a.ICCID,
		a.MSISDNLast4, a.CorrelationID).Scan(&a.AlertID, &a.Status, &a.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("queue line alert: %w", err)
	}
	return true, nil
}

const lineAlertColumns = `alert_id::text, tenant_id::text, brand_id::text, connector_id::text, request_type, source_ref,
	COALESCE(decision,''), COALESCE(msisdn,''), COALESCE(iccid,''), msisdn_last4, status,
	COALESCE(invocation_id::text,''), COALESCE(detail,''), COALESCE(correlation_id,''), created_at, sent_at, overdue_raised,
	COALESCE(fallback_status,''), COALESCE(fallback_detail,''), fallback_at`

func scanLineAlerts(rows pgx.Rows) ([]linealert.Alert, error) {
	defer rows.Close()
	var out []linealert.Alert
	for rows.Next() {
		var a linealert.Alert
		if err := rows.Scan(&a.AlertID, &a.TenantID, &a.BrandID, &a.ConnectorID, &a.RequestType, &a.SourceRef,
			&a.Decision, &a.MSISDN, &a.ICCID, &a.MSISDNLast4, &a.Status, &a.InvocationID, &a.Detail,
			&a.CorrelationID, &a.CreatedAt, &a.SentAt, &a.OverdueRaised,
			&a.FallbackStatus, &a.FallbackDetail, &a.FallbackAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (r *lineAlertRepository) Claim(ctx context.Context, limit int) ([]linealert.Alert, error) {
	rows, err := r.pool.Query(ctx, `UPDATE integration.line_alerts a
		SET status = 'SENDING', version = a.version + 1, updated_at = now(), updated_by = 'line-alert-sender'
		WHERE a.alert_id IN (
			SELECT alert_id FROM integration.line_alerts
			WHERE status = 'PENDING' AND deleted_at IS NULL
			ORDER BY created_at
			LIMIT $1
			FOR UPDATE SKIP LOCKED)
		RETURNING `+lineAlertColumns, limit)
	if err != nil {
		return nil, fmt.Errorf("claim line alerts: %w", err)
	}
	return scanLineAlerts(rows)
}

func (r *lineAlertRepository) Finish(ctx context.Context, alertID, status, invocationID, detail string, at time.Time) error {
	detail = cut500(detail)
	tag, err := r.pool.Exec(ctx, `UPDATE integration.line_alerts
		SET status = $2::varchar, invocation_id = NULLIF($3,'')::uuid, detail = NULLIF($4,''),
		    sent_at = CASE WHEN $2::varchar = 'SENT' THEN $5 ELSE sent_at END,
		    msisdn = NULL, iccid = NULL,
		    version = version + 1, updated_at = now(), updated_by = 'line-alert-sender'
		WHERE alert_id = $1::uuid AND status = 'SENDING'`,
		alertID, status, invocationID, detail, at)
	if err != nil {
		return fmt.Errorf("finish line alert: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return linealert.ErrNotFound
	}
	return nil
}

func (r *lineAlertRepository) Abandoned(ctx context.Context, before time.Time) ([]linealert.Alert, error) {
	rows, err := r.pool.Query(ctx, `UPDATE integration.line_alerts
		SET status = 'UNKNOWN', msisdn = NULL, iccid = NULL,
		    detail = 'the sender stopped during the carrier call; the SMS may or may not have been sent, so it is not resent',
		    version = version + 1, updated_at = now(), updated_by = 'line-alert-sender'
		WHERE status = 'SENDING' AND updated_at < $1 AND deleted_at IS NULL
		RETURNING `+lineAlertColumns, before)
	if err != nil {
		return nil, fmt.Errorf("finish abandoned line alerts: %w", err)
	}
	return scanLineAlerts(rows)
}

func (r *lineAlertRepository) Overdue(ctx context.Context, before time.Time) ([]linealert.Alert, error) {
	rows, err := r.pool.Query(ctx, `UPDATE integration.line_alerts
		SET overdue_raised = TRUE, version = version + 1, updated_at = now(), updated_by = 'line-alert-sender'
		WHERE status = 'PENDING' AND NOT overdue_raised AND created_at < $1 AND deleted_at IS NULL
		RETURNING `+lineAlertColumns, before)
	if err != nil {
		return nil, fmt.Errorf("read overdue line alerts: %w", err)
	}
	return scanLineAlerts(rows)
}

func (r *lineAlertRepository) List(ctx context.Context, tenantID, connectorID string, limit int) ([]linealert.Alert, error) {
	rows, err := r.pool.Query(ctx, `SELECT `+lineAlertColumns+` FROM integration.line_alerts
		WHERE tenant_id = $1::uuid AND ($2 = '' OR connector_id = NULLIF($2,'')::uuid) AND deleted_at IS NULL
		ORDER BY created_at DESC LIMIT $3`, tenantID, connectorID, limit)
	if err != nil {
		return nil, fmt.Errorf("list line alerts: %w", err)
	}
	return scanLineAlerts(rows)
}

func (r *lineAlertRepository) GetSettings(ctx context.Context, connectorID string) (*linealert.Settings, error) {
	var s linealert.Settings
	err := r.pool.QueryRow(ctx, `SELECT connector_id::text, tenant_id::text, service_grade, language,
		port_out_message, sim_change_message, version, COALESCE(updated_by,''), updated_at
		FROM integration.line_alert_settings WHERE connector_id = $1::uuid AND deleted_at IS NULL`, connectorID).
		Scan(&s.ConnectorID, &s.TenantID, &s.ServiceGrade, &s.Language, &s.PortOutMessage, &s.SIMChangeMessage,
			&s.Version, &s.UpdatedBy, &s.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, linealert.ErrNoSettings
	}
	if err != nil {
		return nil, fmt.Errorf("read line alert settings: %w", err)
	}
	return &s, nil
}

func (r *lineAlertRepository) PutSettings(ctx context.Context, s *linealert.Settings) error {
	var row pgx.Row
	if s.Version == 0 {
		row = r.pool.QueryRow(ctx, `INSERT INTO integration.line_alert_settings
			(connector_id, tenant_id, service_grade, language, port_out_message, sim_change_message, created_by, updated_by)
			VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $7)
			ON CONFLICT (connector_id) DO NOTHING
			RETURNING version, updated_at`,
			s.ConnectorID, s.TenantID, s.ServiceGrade, s.Language, s.PortOutMessage, s.SIMChangeMessage, s.UpdatedBy)
	} else {
		row = r.pool.QueryRow(ctx, `UPDATE integration.line_alert_settings
			SET service_grade = $3, language = $4, port_out_message = $5, sim_change_message = $6,
			    updated_by = $7, updated_at = now(), version = version + 1
			WHERE connector_id = $1::uuid AND tenant_id = $2::uuid AND version = $8 AND deleted_at IS NULL
			RETURNING version, updated_at`,
			s.ConnectorID, s.TenantID, s.ServiceGrade, s.Language, s.PortOutMessage, s.SIMChangeMessage, s.UpdatedBy, s.Version)
	}
	err := row.Scan(&s.Version, &s.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return linealert.ErrSettingsConflict
	}
	if err != nil {
		return fmt.Errorf("store line alert settings: %w", err)
	}
	return nil
}

// ClaimFallback takes the email fallback of an alert being sent, once.
func (r *lineAlertRepository) ClaimFallback(ctx context.Context, alertID string, at time.Time) (bool, error) {
	tag, err := r.pool.Exec(ctx, `UPDATE integration.line_alerts
		SET fallback_status = 'SENDING', fallback_at = $2, updated_at = now(), updated_by = 'line-alert-sender'
		WHERE alert_id = $1::uuid AND status = 'SENDING' AND fallback_status IS NULL`, alertID, at)
	if err != nil {
		return false, fmt.Errorf("claim line alert email fallback: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// FinishFallback records the email fallback result. NOT_AVAILABLE needs no
// claim (no email was tried); SENT and FAILED finish a claimed one.
func (r *lineAlertRepository) FinishFallback(ctx context.Context, alertID, status, detail string, at time.Time) error {
	detail = cut500(detail)
	tag, err := r.pool.Exec(ctx, `UPDATE integration.line_alerts
		SET fallback_status = $2::varchar, fallback_detail = NULLIF($3,''), fallback_at = $4,
		    updated_at = now(), updated_by = 'line-alert-sender'
		WHERE alert_id = $1::uuid
		  AND ((fallback_status = 'SENDING' AND $2::varchar IN ('SENT','FAILED'))
		    OR (fallback_status IS NULL AND $2::varchar = 'NOT_AVAILABLE'))`,
		alertID, status, detail, at)
	if err != nil {
		return fmt.Errorf("finish line alert email fallback: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return linealert.ErrNotFound
	}
	return nil
}

func (r *lineAlertRepository) GetEmailSettings(ctx context.Context, connectorID string) (*linealert.EmailSettings, error) {
	var s linealert.EmailSettings
	err := r.pool.QueryRow(ctx, `SELECT connector_id::text, tenant_id::text, port_out_subject, port_out_body,
		sim_change_subject, sim_change_body, version, COALESCE(updated_by,''), updated_at
		FROM integration.line_alert_email_settings WHERE connector_id = $1::uuid AND deleted_at IS NULL`, connectorID).
		Scan(&s.ConnectorID, &s.TenantID, &s.PortOutSubject, &s.PortOutBody, &s.SIMChangeSubject, &s.SIMChangeBody,
			&s.Version, &s.UpdatedBy, &s.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, linealert.ErrNoEmailSettings
	}
	if err != nil {
		return nil, fmt.Errorf("read line alert email settings: %w", err)
	}
	return &s, nil
}

func (r *lineAlertRepository) PutEmailSettings(ctx context.Context, s *linealert.EmailSettings) error {
	var row pgx.Row
	if s.Version == 0 {
		row = r.pool.QueryRow(ctx, `INSERT INTO integration.line_alert_email_settings
			(connector_id, tenant_id, port_out_subject, port_out_body, sim_change_subject, sim_change_body, created_by, updated_by)
			VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $7)
			ON CONFLICT (connector_id) DO NOTHING
			RETURNING version, updated_at`,
			s.ConnectorID, s.TenantID, s.PortOutSubject, s.PortOutBody, s.SIMChangeSubject, s.SIMChangeBody, s.UpdatedBy)
	} else {
		row = r.pool.QueryRow(ctx, `UPDATE integration.line_alert_email_settings
			SET port_out_subject = $3, port_out_body = $4, sim_change_subject = $5, sim_change_body = $6,
			    updated_by = $7, updated_at = now(), version = version + 1
			WHERE connector_id = $1::uuid AND tenant_id = $2::uuid AND version = $8 AND deleted_at IS NULL
			RETURNING version, updated_at`,
			s.ConnectorID, s.TenantID, s.PortOutSubject, s.PortOutBody, s.SIMChangeSubject, s.SIMChangeBody, s.UpdatedBy, s.Version)
	}
	err := row.Scan(&s.Version, &s.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return linealert.ErrSettingsConflict
	}
	if err != nil {
		return fmt.Errorf("store line alert email settings: %w", err)
	}
	return nil
}

// cut500 fits a detail into its VARCHAR(500) column, cutting on a character,
// never inside one.
func cut500(s string) string {
	if r := []rune(s); len(r) > 500 {
		return string(r[:500])
	}
	return s
}
