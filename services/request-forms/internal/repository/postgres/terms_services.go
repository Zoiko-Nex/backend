package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	domain "zoikonex/request-forms/internal/domain/termsservices"
)

type termsServicesRepository struct {
	pool *pgxpool.Pool
}

// NewTermsServicesRepository returns a Postgres-backed TermsRequest repository.
func NewTermsServicesRepository(pool *pgxpool.Pool) domain.Repository {
	return &termsServicesRepository{pool: pool}
}

func (r *termsServicesRepository) Create(ctx context.Context, t *domain.TermsRequest) error {
	db := GetQueryer(ctx, r.pool)
	_, err := db.Exec(ctx, `
		INSERT INTO request_forms.terms_services (
			terms_service_id, company, role, email,
			company_type, launch_market, review_need, timeline, message,
			consent, source_page, correlation_id,
			mail_status, mail_error, mailed_at,
			created_at, updated_at
		) VALUES (
			$1::uuid, $2, $3, $4,
			$5, NULLIF($6,''), $7, NULLIF($8,''), NULLIF($9,''),
			$10, NULLIF($11,''), NULLIF($12,''),
			$13, NULLIF($14,''), $15,
			$16, $17
		)`,
		t.TermsServiceID, t.Company, t.Role, t.Email,
		t.CompanyType, t.LaunchMarket, t.ReviewNeed, t.Timeline, t.Message,
		t.Consent, t.SourcePage, t.CorrelationID,
		t.MailStatus, t.MailError, t.MailedAt,
		t.CreatedAt, t.UpdatedAt,
	)
	return err
}

func (r *termsServicesRepository) UpdateMailStatus(ctx context.Context, t *domain.TermsRequest) error {
	db := GetQueryer(ctx, r.pool)
	tag, err := db.Exec(ctx, `
		UPDATE request_forms.terms_services SET
			mail_status = $1,
			mail_error  = NULLIF($2,''),
			mailed_at   = $3,
			updated_at  = $4
		WHERE terms_service_id = $5::uuid`,
		t.MailStatus, t.MailError, t.MailedAt, time.Now().UTC(), t.TermsServiceID,
	)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errors.New("terms request not found for mail-status update")
	}
	return nil
}

func (r *termsServicesRepository) GetByID(ctx context.Context, id string) (*domain.TermsRequest, error) {
	db := GetQueryer(ctx, r.pool)
	row := db.QueryRow(ctx, termsServicesSelectColumns+` WHERE terms_service_id = $1::uuid`, id)
	return scanTermsRequest(row)
}

func (r *termsServicesRepository) List(ctx context.Context, mailStatus string, limit int) ([]domain.TermsRequest, error) {
	db := GetQueryer(ctx, r.pool)

	var (
		query = termsServicesSelectColumns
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

	var out []domain.TermsRequest
	for rows.Next() {
		t, err := scanTermsRequest(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *t)
	}
	return out, rows.Err()
}

const termsServicesSelectColumns = `
	SELECT
		terms_service_id, company, role, email,
		company_type, COALESCE(launch_market,''), review_need, COALESCE(timeline,''), COALESCE(message,''),
		consent, COALESCE(source_page,''), COALESCE(correlation_id,''),
		mail_status, COALESCE(mail_error,''), mailed_at,
		created_at, updated_at
	FROM request_forms.terms_services`

func scanTermsRequest(s scanner) (*domain.TermsRequest, error) {
	t := &domain.TermsRequest{}
	err := s.Scan(
		&t.TermsServiceID, &t.Company, &t.Role, &t.Email,
		&t.CompanyType, &t.LaunchMarket, &t.ReviewNeed, &t.Timeline, &t.Message,
		&t.Consent, &t.SourcePage, &t.CorrelationID,
		&t.MailStatus, &t.MailError, &t.MailedAt,
		&t.CreatedAt, &t.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return t, nil
}
