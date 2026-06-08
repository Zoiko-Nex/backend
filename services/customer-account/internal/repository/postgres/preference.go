package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"zoikonex/customer-account/internal/domain/preference"
)

type preferenceRepository struct {
	pool *pgxpool.Pool
}

func NewPreferenceRepository(pool *pgxpool.Pool) preference.PreferenceRepository {
	return &preferenceRepository{pool: pool}
}

func (r *preferenceRepository) Upsert(ctx context.Context, p *preference.CustomerPreference) error {
	db := GetQueryer(ctx, r.pool)
	now := time.Now().UTC()
	if p.CreatedAt.IsZero() {
		p.CreatedAt = now
	}
	p.UpdatedAt = now

	query := `
		INSERT INTO customer.customer_preferences
			(preference_id, customer_id, preference_key, preference_value, created_at, updated_at)
		VALUES
			(COALESCE(NULLIF($1,'')::uuid, gen_random_uuid()), $2::uuid, $3, $4, $5, $6)
		ON CONFLICT (customer_id, preference_key)
		DO UPDATE SET preference_value=EXCLUDED.preference_value, updated_at=EXCLUDED.updated_at
		RETURNING preference_id, created_at, updated_at
	`
	return db.QueryRow(ctx, query,
		p.PreferenceID, p.CustomerID, p.PreferenceKey, p.PreferenceValue, p.CreatedAt, p.UpdatedAt,
	).Scan(&p.PreferenceID, &p.CreatedAt, &p.UpdatedAt)
}

func (r *preferenceRepository) GetByCustomer(ctx context.Context, customerID string) ([]preference.CustomerPreference, error) {
	db := GetQueryer(ctx, r.pool)
	rows, err := db.Query(ctx, `
		SELECT preference_id, customer_id, preference_key, preference_value, created_at, updated_at
		FROM customer.customer_preferences WHERE customer_id=$1::uuid ORDER BY preference_key ASC
	`, customerID)
	if err != nil {
		return nil, fmt.Errorf("preference list: %w", err)
	}
	defer rows.Close()

	var prefs []preference.CustomerPreference
	for rows.Next() {
		var p preference.CustomerPreference
		if err := rows.Scan(&p.PreferenceID, &p.CustomerID, &p.PreferenceKey, &p.PreferenceValue, &p.CreatedAt, &p.UpdatedAt); err != nil {
			return nil, err
		}
		prefs = append(prefs, p)
	}
	return prefs, rows.Err()
}
