package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	domain "zoikonex/request-forms/internal/domain/careers"
)

type careersRepository struct {
	pool *pgxpool.Pool
}

// NewCareersRepository returns a Postgres-backed CareerApplication repository.
func NewCareersRepository(pool *pgxpool.Pool) domain.Repository {
	return &careersRepository{pool: pool}
}

func (r *careersRepository) Create(ctx context.Context, c *domain.CareerApplication) error {
	db := GetQueryer(ctx, r.pool)
	_, err := db.Exec(ctx, `
		INSERT INTO request_forms.career_applications (
			career_application_id, full_name, email, phone,
			linkedin_url, portfolio_url, experience, motivation,
			resume_filename, resume_content_type, resume_size, resume_data,
			consent, source_page, correlation_id,
			mail_status, mail_error, mailed_at,
			created_at, updated_at, role
		) VALUES (
			$1::uuid, $2, $3, NULLIF($4,''),
			NULLIF($5,''), NULLIF($6,''), NULLIF($7,''), NULLIF($8,''),
			$9, $10, $11, $12,
			$13, NULLIF($14,''), NULLIF($15,''),
			$16, NULLIF($17,''), $18,
			$19, $20, NULLIF($21,'')
		)`,
		c.CareerApplicationID, c.FullName, c.Email, c.Phone,
		c.LinkedInURL, c.PortfolioURL, c.Experience, c.Motivation,
		c.ResumeFilename, c.ResumeContentType, c.ResumeSize, c.ResumeData,
		c.Consent, c.SourcePage, c.CorrelationID,
		c.MailStatus, c.MailError, c.MailedAt,
		c.CreatedAt, c.UpdatedAt, c.Role,
	)
	return err
}

func (r *careersRepository) UpdateMailStatus(ctx context.Context, c *domain.CareerApplication) error {
	db := GetQueryer(ctx, r.pool)
	tag, err := db.Exec(ctx, `
		UPDATE request_forms.career_applications SET
			mail_status = $1,
			mail_error  = NULLIF($2,''),
			mailed_at   = $3,
			updated_at  = $4
		WHERE career_application_id = $5::uuid`,
		c.MailStatus, c.MailError, c.MailedAt, time.Now().UTC(), c.CareerApplicationID,
	)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errors.New("career application not found for mail-status update")
	}
	return nil
}

func (r *careersRepository) GetByID(ctx context.Context, id string) (*domain.CareerApplication, error) {
	db := GetQueryer(ctx, r.pool)
	row := db.QueryRow(ctx, careersSelectColumns+` WHERE career_application_id = $1::uuid`, id)
	return scanCareerApplication(row)
}

// GetResume loads the résumé bytes for a single application. This is the only
// query that pulls resume_data out of the table — list/detail views omit it.
func (r *careersRepository) GetResume(ctx context.Context, id string) (data []byte, filename, contentType string, ok bool, err error) {
	db := GetQueryer(ctx, r.pool)
	row := db.QueryRow(ctx, `
		SELECT resume_data, resume_filename, resume_content_type
		FROM request_forms.career_applications
		WHERE career_application_id = $1::uuid`, id)
	err = row.Scan(&data, &filename, &contentType)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, "", "", false, nil
	}
	if err != nil {
		return nil, "", "", false, err
	}
	return data, filename, contentType, true, nil
}

func (r *careersRepository) List(ctx context.Context, mailStatus string, limit int) ([]domain.CareerApplication, error) {
	db := GetQueryer(ctx, r.pool)

	var (
		query = careersSelectColumns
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

	var out []domain.CareerApplication
	for rows.Next() {
		c, err := scanCareerApplication(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *c)
	}
	return out, rows.Err()
}

// careersSelectColumns deliberately omits resume_data — the résumé bytes are
// never loaded for list/detail views (only on an explicit download, if added).
const careersSelectColumns = `
	SELECT
		career_application_id, full_name, email, COALESCE(phone,''),
		COALESCE(linkedin_url,''), COALESCE(portfolio_url,''),
		COALESCE(experience,''), COALESCE(motivation,''),
		resume_filename, resume_content_type, resume_size,
		consent, COALESCE(source_page,''), COALESCE(correlation_id,''),
		mail_status, COALESCE(mail_error,''), mailed_at,
		created_at, updated_at, COALESCE(role,'')
	FROM request_forms.career_applications`

func scanCareerApplication(s scanner) (*domain.CareerApplication, error) {
	c := &domain.CareerApplication{}
	err := s.Scan(
		&c.CareerApplicationID, &c.FullName, &c.Email, &c.Phone,
		&c.LinkedInURL, &c.PortfolioURL,
		&c.Experience, &c.Motivation,
		&c.ResumeFilename, &c.ResumeContentType, &c.ResumeSize,
		&c.Consent, &c.SourcePage, &c.CorrelationID,
		&c.MailStatus, &c.MailError, &c.MailedAt,
		&c.CreatedAt, &c.UpdatedAt, &c.Role,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return c, nil
}
