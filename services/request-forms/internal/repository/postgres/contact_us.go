package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	domain "zoikonex/request-forms/internal/domain/contactus"
)

type contactUsRepository struct {
	pool *pgxpool.Pool
}

// NewContactUsRepository returns a Postgres-backed ContactInquiry repository.
func NewContactUsRepository(pool *pgxpool.Pool) domain.Repository {
	return &contactUsRepository{pool: pool}
}

func (r *contactUsRepository) Create(ctx context.Context, c *domain.ContactInquiry) error {
	db := GetQueryer(ctx, r.pool)
	_, err := db.Exec(ctx, `
		INSERT INTO request_forms.contact_us (
			contact_us_id, inquiry_type, full_name, work_email,
			country, message, consent, source_page, correlation_id,
			mail_status, mail_error, mailed_at,
			created_at, updated_at
		) VALUES (
			$1::uuid, $2, $3, $4,
			$5, $6, $7, NULLIF($8,''), NULLIF($9,''),
			$10, NULLIF($11,''), $12,
			$13, $14
		)`,
		c.ContactUsID, c.InquiryType, c.FullName, c.WorkEmail,
		c.Country, c.Message, c.Consent, c.SourcePage, c.CorrelationID,
		c.MailStatus, c.MailError, c.MailedAt,
		c.CreatedAt, c.UpdatedAt,
	)
	return err
}

func (r *contactUsRepository) UpdateMailStatus(ctx context.Context, c *domain.ContactInquiry) error {
	db := GetQueryer(ctx, r.pool)
	tag, err := db.Exec(ctx, `
		UPDATE request_forms.contact_us SET
			mail_status = $1,
			mail_error  = NULLIF($2,''),
			mailed_at   = $3,
			updated_at  = $4
		WHERE contact_us_id = $5::uuid`,
		c.MailStatus, c.MailError, c.MailedAt, time.Now().UTC(), c.ContactUsID,
	)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errors.New("contact inquiry not found for mail-status update")
	}
	return nil
}

func (r *contactUsRepository) GetByID(ctx context.Context, id string) (*domain.ContactInquiry, error) {
	db := GetQueryer(ctx, r.pool)
	row := db.QueryRow(ctx, contactUsSelectColumns+` WHERE contact_us_id = $1::uuid`, id)
	return scanContactInquiry(row)
}

func (r *contactUsRepository) List(ctx context.Context, mailStatus string, limit int) ([]domain.ContactInquiry, error) {
	db := GetQueryer(ctx, r.pool)

	var (
		query = contactUsSelectColumns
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

	var out []domain.ContactInquiry
	for rows.Next() {
		c, err := scanContactInquiry(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *c)
	}
	return out, rows.Err()
}

const contactUsSelectColumns = `
	SELECT
		contact_us_id, inquiry_type, full_name, work_email,
		country, message, consent, COALESCE(source_page,''), COALESCE(correlation_id,''),
		mail_status, COALESCE(mail_error,''), mailed_at,
		created_at, updated_at
	FROM request_forms.contact_us`

func scanContactInquiry(s scanner) (*domain.ContactInquiry, error) {
	c := &domain.ContactInquiry{}
	err := s.Scan(
		&c.ContactUsID, &c.InquiryType, &c.FullName, &c.WorkEmail,
		&c.Country, &c.Message, &c.Consent, &c.SourcePage, &c.CorrelationID,
		&c.MailStatus, &c.MailError, &c.MailedAt,
		&c.CreatedAt, &c.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return c, nil
}
