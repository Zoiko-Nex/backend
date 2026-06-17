package postgres

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/dunning-collections-disputes/internal/domain/evidence"
)

type evidenceRepository struct{ pool *pgxpool.Pool }

func NewEvidenceRepository(pool *pgxpool.Pool) evidence.Repository {
	return &evidenceRepository{pool: pool}
}

func (r *evidenceRepository) Create(ctx context.Context, item *evidence.EvidenceItem) error {
	db := GetQueryer(ctx, r.pool)
	now := time.Now().UTC()
	item.CreatedAt = now

	return db.QueryRow(ctx, `
		INSERT INTO dunning.evidence_items (
			dispute_id, tenant_id, evidence_type, description, file_ref, added_by, created_at
		) VALUES (
			$1::uuid, $2::uuid, $3, NULLIF($4,''), NULLIF($5,''), $6, $7
		) RETURNING evidence_item_id`,
		item.DisputeID, item.TenantID,
		item.EvidenceType, item.Description, item.FileRef,
		item.AddedBy, now,
	).Scan(&item.ID)
}

func (r *evidenceRepository) ListByDisputeID(ctx context.Context, tenantID, disputeID string) ([]evidence.EvidenceItem, error) {
	db := GetQueryer(ctx, r.pool)

	rows, err := db.Query(ctx, `
		SELECT evidence_item_id, dispute_id, tenant_id, evidence_type,
		       description, file_ref, added_by, created_at
		FROM dunning.evidence_items
		WHERE dispute_id = $1::uuid AND tenant_id = $2::uuid
		ORDER BY created_at ASC`,
		disputeID, tenantID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []evidence.EvidenceItem
	for rows.Next() {
		var item evidence.EvidenceItem
		var description, fileRef *string
		if err := rows.Scan(
			&item.ID, &item.DisputeID, &item.TenantID, &item.EvidenceType,
			&description, &fileRef, &item.AddedBy, &item.CreatedAt,
		); err != nil {
			return nil, err
		}
		if description != nil {
			item.Description = *description
		}
		if fileRef != nil {
			item.FileRef = *fileRef
		}
		out = append(out, item)
	}
	if out == nil {
		out = []evidence.EvidenceItem{}
	}
	return out, rows.Err()
}
