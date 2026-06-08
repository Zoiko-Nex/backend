package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"zoikonex/customer-account/internal/domain/address"
)

type addressRepository struct {
	pool *pgxpool.Pool
}

func NewAddressRepository(pool *pgxpool.Pool) address.AddressRepository {
	return &addressRepository{pool: pool}
}

func (r *addressRepository) Create(ctx context.Context, a *address.Address) error {
	db := GetQueryer(ctx, r.pool)
	now := time.Now().UTC()
	if a.CreatedAt.IsZero() {
		a.CreatedAt = now
	}
	if a.UpdatedAt.IsZero() {
		a.UpdatedAt = now
	}

	query := `
		INSERT INTO customer.addresses
			(address_id, party_id, address_type, country_code, state, city, postal_code,
			 address_line_1, address_line_2, is_primary, created_at, updated_at)
		VALUES
			(COALESCE(NULLIF($1,'')::uuid, gen_random_uuid()), $2::uuid, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
		RETURNING address_id, created_at, updated_at
	`
	return db.QueryRow(ctx, query,
		a.AddressID, a.PartyID, a.AddressType, a.CountryCode, a.State, a.City, a.PostalCode,
		a.AddressLine1, a.AddressLine2, a.IsPrimary, a.CreatedAt, a.UpdatedAt,
	).Scan(&a.AddressID, &a.CreatedAt, &a.UpdatedAt)
}

func (r *addressRepository) GetByParty(ctx context.Context, partyID string) ([]address.Address, error) {
	db := GetQueryer(ctx, r.pool)
	rows, err := db.Query(ctx, `
		SELECT address_id, party_id, address_type, country_code, state, city, postal_code,
		       address_line_1, address_line_2, is_primary, created_at, updated_at
		FROM customer.addresses WHERE party_id=$1::uuid ORDER BY is_primary DESC, created_at ASC
	`, partyID)
	if err != nil {
		return nil, fmt.Errorf("address list: %w", err)
	}
	defer rows.Close()

	var addresses []address.Address
	for rows.Next() {
		var a address.Address
		if err := rows.Scan(
			&a.AddressID, &a.PartyID, &a.AddressType, &a.CountryCode, &a.State, &a.City, &a.PostalCode,
			&a.AddressLine1, &a.AddressLine2, &a.IsPrimary, &a.CreatedAt, &a.UpdatedAt,
		); err != nil {
			return nil, err
		}
		addresses = append(addresses, a)
	}
	return addresses, rows.Err()
}

func (r *addressRepository) Update(ctx context.Context, a *address.Address) error {
	db := GetQueryer(ctx, r.pool)
	a.UpdatedAt = time.Now().UTC()
	_, err := db.Exec(ctx, `
		UPDATE customer.addresses
		SET address_type=$1, country_code=$2, state=$3, city=$4, postal_code=$5,
		    address_line_1=$6, address_line_2=$7, is_primary=$8, updated_at=$9
		WHERE address_id=$10::uuid AND party_id=$11::uuid
	`, a.AddressType, a.CountryCode, a.State, a.City, a.PostalCode,
		a.AddressLine1, a.AddressLine2, a.IsPrimary, a.UpdatedAt, a.AddressID, a.PartyID)
	return err
}
