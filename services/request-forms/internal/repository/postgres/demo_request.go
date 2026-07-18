package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	domain "zoikonex/request-forms/internal/domain/demorequest"
)

type demoRequestRepository struct {
	pool *pgxpool.Pool
}

// NewDemoRequestRepository returns a Postgres-backed DemoRequest repository.
func NewDemoRequestRepository(pool *pgxpool.Pool) domain.Repository {
	return &demoRequestRepository{pool: pool}
}

func (r *demoRequestRepository) Create(ctx context.Context, d *domain.DemoRequest) error {
	db := GetQueryer(ctx, r.pool)
	_, err := db.Exec(ctx, `
		INSERT INTO request_forms.demo_requests (
			demo_request_id, full_name, work_email, organization, job_title,
			country, operator_type, project_requirements, source_page,
			correlation_id, mail_status, mail_error, mailed_at,
			created_at, updated_at
		) VALUES (
			$1::uuid, $2, $3, $4, NULLIF($5,''),
			$6, $7, NULLIF($8,''), NULLIF($9,''),
			NULLIF($10,''), $11, NULLIF($12,''), $13,
			$14, $15
		)`,
		d.DemoRequestID, d.FullName, d.WorkEmail, d.Organization, d.JobTitle,
		d.Country, d.OperatorType, d.ProjectRequirements, d.SourcePage,
		d.CorrelationID, d.MailStatus, d.MailError, d.MailedAt,
		d.CreatedAt, d.UpdatedAt,
	)
	return err
}

func (r *demoRequestRepository) UpdateMailStatus(ctx context.Context, d *domain.DemoRequest) error {
	db := GetQueryer(ctx, r.pool)
	tag, err := db.Exec(ctx, `
		UPDATE request_forms.demo_requests SET
			mail_status = $1,
			mail_error  = NULLIF($2,''),
			mailed_at   = $3,
			updated_at  = $4
		WHERE demo_request_id = $5::uuid`,
		d.MailStatus, d.MailError, d.MailedAt, time.Now().UTC(), d.DemoRequestID,
	)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errors.New("demo request not found for mail-status update")
	}
	return nil
}

func (r *demoRequestRepository) GetByID(ctx context.Context, id string) (*domain.DemoRequest, error) {
	db := GetQueryer(ctx, r.pool)
	row := db.QueryRow(ctx, selectColumns+` WHERE demo_request_id = $1::uuid`, id)
	return scanDemoRequest(row)
}

func (r *demoRequestRepository) List(ctx context.Context, mailStatus string, limit int) ([]domain.DemoRequest, error) {
	db := GetQueryer(ctx, r.pool)

	var (
		query = selectColumns
		args  []any
	)
	if mailStatus != "" {
		query += ` WHERE mail_status = $1 ORDER BY created_at DESC LIMIT $2`
		args = []any{mailStatus, limit}
	} else {
		query += ` ORDER BY created_at DESC LIMIT $1`
		args = []any{limit}
	}

	rows, err := db.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []domain.DemoRequest
	for rows.Next() {
		d, err := scanDemoRequest(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *d)
	}
	return out, rows.Err()
}

const selectColumns = `
	SELECT
		demo_request_id, full_name, work_email, organization,
		COALESCE(job_title,''), country, operator_type,
		COALESCE(project_requirements,''), COALESCE(source_page,''),
		COALESCE(correlation_id,''), mail_status, COALESCE(mail_error,''),
		mailed_at, created_at, updated_at
	FROM request_forms.demo_requests`

// scanner works for both pgx.Row and pgx.Rows via the common Scan interface.
type scanner interface {
	Scan(dest ...any) error
}

func scanDemoRequest(s scanner) (*domain.DemoRequest, error) {
	d := &domain.DemoRequest{}
	err := s.Scan(
		&d.DemoRequestID, &d.FullName, &d.WorkEmail, &d.Organization,
		&d.JobTitle, &d.Country, &d.OperatorType,
		&d.ProjectRequirements, &d.SourcePage,
		&d.CorrelationID, &d.MailStatus, &d.MailError,
		&d.MailedAt, &d.CreatedAt, &d.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return d, nil
}
