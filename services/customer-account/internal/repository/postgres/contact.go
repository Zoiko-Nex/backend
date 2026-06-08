package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"zoikonex/customer-account/internal/domain/contact"
)

type contactRepository struct {
	pool *pgxpool.Pool
}

func NewContactRepository(pool *pgxpool.Pool) contact.ContactRepository {
	return &contactRepository{pool: pool}
}

func (r *contactRepository) Create(ctx context.Context, c *contact.ContactMethod) error {
	db := GetQueryer(ctx, r.pool)
	now := time.Now().UTC()
	if c.CreatedAt.IsZero() {
		c.CreatedAt = now
	}
	if c.UpdatedAt.IsZero() {
		c.UpdatedAt = now
	}

	query := `
		INSERT INTO customer.contact_methods
			(contact_method_id, party_id, contact_type, contact_value, is_primary, is_verified, created_at, updated_at)
		VALUES
			(COALESCE(NULLIF($1,'')::uuid, gen_random_uuid()), $2::uuid, $3, $4, $5, $6, $7, $8)
		RETURNING contact_method_id, created_at, updated_at
	`
	return db.QueryRow(ctx, query,
		c.ContactMethodID, c.PartyID, c.ContactType, c.ContactValue, c.IsPrimary, c.IsVerified, c.CreatedAt, c.UpdatedAt,
	).Scan(&c.ContactMethodID, &c.CreatedAt, &c.UpdatedAt)
}

func (r *contactRepository) GetByParty(ctx context.Context, partyID string) ([]contact.ContactMethod, error) {
	db := GetQueryer(ctx, r.pool)
	rows, err := db.Query(ctx, `
		SELECT contact_method_id, party_id, contact_type, contact_value, is_primary, is_verified, verification_timestamp, created_at, updated_at
		FROM customer.contact_methods WHERE party_id=$1::uuid ORDER BY is_primary DESC, created_at ASC
	`, partyID)
	if err != nil {
		return nil, fmt.Errorf("contact list: %w", err)
	}
	defer rows.Close()

	var methods []contact.ContactMethod
	for rows.Next() {
		var c contact.ContactMethod
		if err := rows.Scan(
			&c.ContactMethodID, &c.PartyID, &c.ContactType, &c.ContactValue,
			&c.IsPrimary, &c.IsVerified, &c.VerificationTimestamp, &c.CreatedAt, &c.UpdatedAt,
		); err != nil {
			return nil, err
		}
		methods = append(methods, c)
	}
	return methods, rows.Err()
}

func (r *contactRepository) Update(ctx context.Context, c *contact.ContactMethod) error {
	db := GetQueryer(ctx, r.pool)
	c.UpdatedAt = time.Now().UTC()
	_, err := db.Exec(ctx, `
		UPDATE customer.contact_methods
		SET contact_value=$1, is_primary=$2, is_verified=$3, verification_timestamp=$4, updated_at=$5
		WHERE contact_method_id=$6::uuid AND party_id=$7::uuid
	`, c.ContactValue, c.IsPrimary, c.IsVerified, c.VerificationTimestamp, c.UpdatedAt, c.ContactMethodID, c.PartyID)
	return err
}
