package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"
	"zoikonex/customer-account/internal/domain/relationship"
)

type relationshipRepository struct {
	pool *pgxpool.Pool
}

func NewRelationshipRepository(pool *pgxpool.Pool) relationship.RelationshipRepository {
	return &relationshipRepository{pool: pool}
}

func (r *relationshipRepository) Create(ctx context.Context, rel *relationship.CustomerRelationship) error {
	db := GetQueryer(ctx, r.pool)
	query := `
		INSERT INTO customer.customer_relationships
			(relationship_id, source_customer_id, target_customer_id, relationship_type, created_at)
		VALUES
			(COALESCE(NULLIF($1,'')::uuid, gen_random_uuid()), $2::uuid, $3::uuid, $4, $5)
		RETURNING relationship_id, created_at
	`
	return db.QueryRow(ctx, query,
		rel.RelationshipID, rel.SourceCustomerID, rel.TargetCustomerID, rel.RelationshipType, rel.CreatedAt,
	).Scan(&rel.RelationshipID, &rel.CreatedAt)
}

func (r *relationshipRepository) GetByCustomer(ctx context.Context, customerID string) ([]relationship.CustomerRelationship, error) {
	db := GetQueryer(ctx, r.pool)
	rows, err := db.Query(ctx, `
		SELECT relationship_id, source_customer_id, target_customer_id, relationship_type, created_at
		FROM customer.customer_relationships
		WHERE source_customer_id=$1::uuid OR target_customer_id=$1::uuid
		ORDER BY created_at ASC
	`, customerID)
	if err != nil {
		return nil, fmt.Errorf("relationship list: %w", err)
	}
	defer rows.Close()

	var rels []relationship.CustomerRelationship
	for rows.Next() {
		var rel relationship.CustomerRelationship
		if err := rows.Scan(&rel.RelationshipID, &rel.SourceCustomerID, &rel.TargetCustomerID, &rel.RelationshipType, &rel.CreatedAt); err != nil {
			return nil, err
		}
		rels = append(rels, rel)
	}
	return rels, rows.Err()
}
