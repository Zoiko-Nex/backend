package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	domain "zoikonex/request-forms/internal/domain/pressmedia"
)

type pressMediaRepository struct {
	pool *pgxpool.Pool
}

// NewPressMediaRepository returns a Postgres-backed PressInquiry repository.
func NewPressMediaRepository(pool *pgxpool.Pool) domain.Repository {
	return &pressMediaRepository{pool: pool}
}

func (r *pressMediaRepository) Create(ctx context.Context, p *domain.PressInquiry) error {
	db := GetQueryer(ctx, r.pool)
	_, err := db.Exec(ctx, `
		INSERT INTO request_forms.press_media_inquiries (
			press_inquiry_id, full_name, organization, inquiry_type,
			deadline, details, source_page, correlation_id,
			mail_status, mail_error, mailed_at,
			created_at, updated_at
		) VALUES (
			$1::uuid, $2, NULLIF($3,''), $4,
			$5, $6, NULLIF($7,''), NULLIF($8,''),
			$9, NULLIF($10,''), $11,
			$12, $13
		)`,
		p.PressInquiryID, p.FullName, p.Organization, p.InquiryType,
		p.Deadline, p.Details, p.SourcePage, p.CorrelationID,
		p.MailStatus, p.MailError, p.MailedAt,
		p.CreatedAt, p.UpdatedAt,
	)
	return err
}

func (r *pressMediaRepository) UpdateMailStatus(ctx context.Context, p *domain.PressInquiry) error {
	db := GetQueryer(ctx, r.pool)
	tag, err := db.Exec(ctx, `
		UPDATE request_forms.press_media_inquiries SET
			mail_status = $1,
			mail_error  = NULLIF($2,''),
			mailed_at   = $3,
			updated_at  = $4
		WHERE press_inquiry_id = $5::uuid`,
		p.MailStatus, p.MailError, p.MailedAt, time.Now().UTC(), p.PressInquiryID,
	)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errors.New("press media inquiry not found for mail-status update")
	}
	return nil
}

func (r *pressMediaRepository) GetByID(ctx context.Context, id string) (*domain.PressInquiry, error) {
	db := GetQueryer(ctx, r.pool)
	row := db.QueryRow(ctx, pressMediaSelectColumns+` WHERE press_inquiry_id = $1::uuid`, id)
	return scanPressInquiry(row)
}

func (r *pressMediaRepository) List(ctx context.Context, mailStatus string, limit int) ([]domain.PressInquiry, error) {
	db := GetQueryer(ctx, r.pool)

	var (
		query = pressMediaSelectColumns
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

	var out []domain.PressInquiry
	for rows.Next() {
		p, err := scanPressInquiry(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *p)
	}
	return out, rows.Err()
}

const pressMediaSelectColumns = `
	SELECT
		press_inquiry_id, full_name, COALESCE(organization,''), inquiry_type,
		deadline, details, COALESCE(source_page,''), COALESCE(correlation_id,''),
		mail_status, COALESCE(mail_error,''), mailed_at,
		created_at, updated_at
	FROM request_forms.press_media_inquiries`

func scanPressInquiry(s scanner) (*domain.PressInquiry, error) {
	p := &domain.PressInquiry{}
	err := s.Scan(
		&p.PressInquiryID, &p.FullName, &p.Organization, &p.InquiryType,
		&p.Deadline, &p.Details, &p.SourcePage, &p.CorrelationID,
		&p.MailStatus, &p.MailError, &p.MailedAt,
		&p.CreatedAt, &p.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return p, nil
}
