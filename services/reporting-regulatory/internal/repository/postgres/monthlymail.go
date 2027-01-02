package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	dom "zoikonex/reporting-regulatory/internal/domain/monthlymail"
)

type MonthlyMailRepository struct{ pool *pgxpool.Pool }

func NewMonthlyMailRepository(pool *pgxpool.Pool) *MonthlyMailRepository {
	return &MonthlyMailRepository{pool: pool}
}

var _ dom.Repository = (*MonthlyMailRepository)(nil)

const mailSettings = `SELECT tenant_id::text, brand_id::text, brand_name, recipients, enabled, updated_by, updated_at FROM reporting.monthly_mail_settings`

func scanMailSettings(row pgx.CollectableRow) (s dom.Settings, err error) {
	err = row.Scan(&s.TenantID, &s.BrandID, &s.BrandName, &s.Recipients, &s.Enabled, &s.UpdatedBy, &s.UpdatedAt)
	return s, err
}

func (r *MonthlyMailRepository) Scope(ctx context.Context, tenantID, brandID string) context.Context {
	return context.WithValue(context.WithValue(ctx, TenantIDKey, tenantID), BrandIDKey, brandID)
}

func (r *MonthlyMailRepository) Settings(ctx context.Context, tenantID, brandID string) (*dom.Settings, error) {
	rows, err := GetQueryer(ctx, r.pool).Query(ctx, mailSettings+` WHERE tenant_id = $1 AND brand_id = $2`, tenantID, brandID)
	if err != nil {
		return nil, fmt.Errorf("read monthly email settings: %w", err)
	}
	s, err := pgx.CollectExactlyOneRow(rows, scanMailSettings)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read monthly email settings: %w", err)
	}
	return &s, nil
}

func (r *MonthlyMailRepository) SaveSettings(ctx context.Context, s *dom.Settings) error {
	err := GetQueryer(ctx, r.pool).QueryRow(ctx, `
		INSERT INTO reporting.monthly_mail_settings AS m (tenant_id, brand_id, brand_name, recipients, enabled, created_by, updated_by, correlation_id)
		VALUES ($1, $2, $3, $4, $5, $6, $6, $7)
		ON CONFLICT (tenant_id, brand_id) DO UPDATE SET brand_name = EXCLUDED.brand_name, recipients = EXCLUDED.recipients, enabled = EXCLUDED.enabled,
			updated_by = EXCLUDED.updated_by, updated_at = NOW(), correlation_id = EXCLUDED.correlation_id, version = m.version + 1
		RETURNING updated_at`, s.TenantID, s.BrandID, s.BrandName, s.Recipients, s.Enabled, s.UpdatedBy, s.CorrelationID).Scan(&s.UpdatedAt)
	if err != nil {
		return fmt.Errorf("save monthly email settings: %w", err)
	}
	return nil
}

func (r *MonthlyMailRepository) Enabled(ctx context.Context) ([]dom.Settings, error) {
	rows, err := GetQueryer(ctx, r.pool).Query(ctx, mailSettings+` WHERE enabled ORDER BY tenant_id, brand_id`)
	if err != nil {
		return nil, fmt.Errorf("list monthly emails: %w", err)
	}
	return pgx.CollectRows(rows, scanMailSettings)
}

func (r *MonthlyMailRepository) Due(ctx context.Context, s *dom.Settings, month string, now time.Time) ([]string, error) {
	rows, err := GetQueryer(ctx, r.pool).Query(ctx, `
		SELECT a FROM UNNEST($4::text[]) AS a WHERE NOT EXISTS (SELECT 1 FROM reporting.monthly_mails m
			WHERE m.tenant_id = $1 AND m.brand_id = $2 AND m.month = $3 AND m.recipient = a
			  AND NOT (m.status = 'FAILED' AND m.attempts < $5 AND m.last_attempt_at <= $6))`,
		s.TenantID, s.BrandID, month, s.Recipients, dom.MaxAttempts, now.Add(-dom.RetryAfter))
	if err != nil {
		return nil, fmt.Errorf("list due monthly emails: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func (r *MonthlyMailRepository) Claim(ctx context.Context, s *dom.Settings, month, recipient string, now time.Time) (bool, error) {
	tag, err := GetQueryer(ctx, r.pool).Exec(ctx, `
		INSERT INTO reporting.monthly_mails AS m (tenant_id, brand_id, month, recipient, status, last_attempt_at, created_by, updated_by)
		VALUES ($1, $2, $3, $4, 'SENDING', $5, $6, $6)
		ON CONFLICT (tenant_id, brand_id, month, recipient) DO UPDATE SET status = 'SENDING', attempts = m.attempts + 1,
			last_attempt_at = EXCLUDED.last_attempt_at, updated_at = NOW(), version = m.version + 1
		WHERE m.status = 'FAILED' AND m.attempts < $7 AND m.last_attempt_at <= $8`,
		s.TenantID, s.BrandID, month, recipient, now, actor, dom.MaxAttempts, now.Add(-dom.RetryAfter))
	if err != nil {
		return false, fmt.Errorf("claim a monthly email: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

const actor = "service:reporting-regulatory"

func (r *MonthlyMailRepository) Finish(ctx context.Context, s *dom.Settings, month, recipient, status string) error {
	tag, err := GetQueryer(ctx, r.pool).Exec(ctx, `UPDATE reporting.monthly_mails SET status = $5, updated_at = NOW(), version = version + 1
		WHERE tenant_id = $1 AND brand_id = $2 AND month = $3 AND recipient = $4 AND status = 'SENDING'`, s.TenantID, s.BrandID, month, recipient, status)
	if err != nil {
		return fmt.Errorf("record a monthly email: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return errors.New("record a monthly email: it is not being sent")
	}
	return nil
}

// Recent shows a mail whose sender stopped halfway as unknown: it may have
// arrived.
func (r *MonthlyMailRepository) Recent(ctx context.Context, tenantID, brandID string) ([]dom.Mail, error) {
	rows, err := GetQueryer(ctx, r.pool).Query(ctx, `
		SELECT month, recipient, CASE WHEN status = 'SENDING' AND last_attempt_at < NOW() - INTERVAL '10 minutes' THEN 'UNKNOWN' ELSE status END, attempts, last_attempt_at
		FROM reporting.monthly_mails WHERE tenant_id = $1 AND brand_id = $2 ORDER BY month DESC, recipient LIMIT 30`, tenantID, brandID)
	if err != nil {
		return nil, fmt.Errorf("list monthly emails: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (m dom.Mail, err error) {
		err = row.Scan(&m.Month, &m.Recipient, &m.Status, &m.Attempts, &m.LastAttemptAt)
		return m, err
	})
}
