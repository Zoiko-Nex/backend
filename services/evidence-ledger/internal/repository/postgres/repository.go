package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"zoikonex/evidence-ledger/internal/domain/evidence"
)

type evidenceRepository struct {
	pool *pgxpool.Pool
}

// NewEvidenceRepository creates a new PostgreSQL implementation of evidence.Repository.
func NewEvidenceRepository(pool *pgxpool.Pool) evidence.Repository {
	return &evidenceRepository{pool: pool}
}

func (r *evidenceRepository) Append(ctx context.Context, rec *evidence.Record) error {
	queryer := GetQueryer(ctx, r.pool)

	_, err := queryer.Exec(ctx, `
		INSERT INTO evidence.records (
			evidence_id, tenant_id, brand_id, chain_sequence,
			aggregate_type, aggregate_id, producer_service, event_id,
			occurred_at, recorded_at, jurisdiction_code, data_residency_region,
			correlation_id, causation_id, policy_version_id, payload_json,
			payload_hash, previous_hash, merkle_root, signing_key_id,
			signing_algorithm, signature, source_system, created_by
		) VALUES (
			$1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16,
			$17, $18, $19, $20, $21, $22, $23, $24
		)
	`,
		rec.EvidenceID, rec.TenantID, rec.BrandID, rec.ChainSequence,
		rec.AggregateType, rec.AggregateID, rec.ProducerService, nullUUID(rec.EventID),
		rec.OccurredAt, rec.RecordedAt, rec.JurisdictionCode, rec.DataResidencyRegion,
		nullUUID(rec.CorrelationID), nullUUID(rec.CausationID), rec.PolicyVersionID, rec.PayloadJSON,
		rec.PayloadHash, rec.PreviousHash, nullString(rec.MerkleRoot), rec.SigningKeyID,
		rec.SigningAlgorithm, rec.Signature, rec.SourceSystem, rec.CreatedBy,
	)
	if err != nil {
		return fmt.Errorf("postgres.Append: %w", err)
	}
	return nil
}

func (r *evidenceRepository) GetByID(ctx context.Context, tenantID, evidenceID string) (*evidence.Record, error) {
	row := r.pool.QueryRow(ctx, `
		SELECT
			evidence_id, tenant_id, brand_id, chain_sequence,
			aggregate_type, aggregate_id, producer_service, event_id,
			occurred_at, recorded_at, jurisdiction_code, data_residency_region,
			correlation_id, causation_id, policy_version_id, payload_json,
			payload_hash, previous_hash, merkle_root, signing_key_id,
			signing_algorithm, signature, source_system, created_by
		FROM evidence.records
		WHERE tenant_id = $1 AND evidence_id = $2
	`, tenantID, evidenceID)

	return scanRecord(row)
}

func (r *evidenceRepository) GetByEventID(ctx context.Context, tenantID, producerService, eventID string) (*evidence.Record, error) {
	row := GetQueryer(ctx, r.pool).QueryRow(ctx, `
		SELECT
			evidence_id, tenant_id, brand_id, chain_sequence,
			aggregate_type, aggregate_id, producer_service, event_id,
			occurred_at, recorded_at, jurisdiction_code, data_residency_region,
			correlation_id, causation_id, policy_version_id, payload_json,
			payload_hash, previous_hash, merkle_root, signing_key_id,
			signing_algorithm, signature, source_system, created_by
		FROM evidence.records
		WHERE tenant_id = $1 AND producer_service = $2 AND event_id = $3
	`, tenantID, producerService, eventID)

	return scanRecord(row)
}

func (r *evidenceRepository) GetByChainSequence(ctx context.Context, seq int64) (*evidence.Record, error) {
	row := r.pool.QueryRow(ctx, `
		SELECT
			evidence_id, tenant_id, brand_id, chain_sequence,
			aggregate_type, aggregate_id, producer_service, event_id,
			occurred_at, recorded_at, jurisdiction_code, data_residency_region,
			correlation_id, causation_id, policy_version_id, payload_json,
			payload_hash, previous_hash, merkle_root, signing_key_id,
			signing_algorithm, signature, source_system, created_by
		FROM evidence.records
		WHERE chain_sequence = $1
	`, seq)

	return scanRecord(row)
}

func (r *evidenceRepository) GetByAggregate(ctx context.Context, tenantID, aggregateType, aggregateID string) ([]*evidence.Record, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT
			evidence_id, tenant_id, brand_id, chain_sequence,
			aggregate_type, aggregate_id, producer_service, event_id,
			occurred_at, recorded_at, jurisdiction_code, data_residency_region,
			correlation_id, causation_id, policy_version_id, payload_json,
			payload_hash, previous_hash, merkle_root, signing_key_id,
			signing_algorithm, signature, source_system, created_by
		FROM evidence.records
		WHERE tenant_id = $1 AND aggregate_type = $2 AND aggregate_id = $3
		ORDER BY chain_sequence ASC
	`, tenantID, aggregateType, aggregateID)
	if err != nil {
		return nil, fmt.Errorf("postgres.GetByAggregate: %w", err)
	}
	defer rows.Close()

	var records []*evidence.Record
	for rows.Next() {
		rec, err := scanRecord(rows)
		if err != nil {
			return nil, err
		}
		records = append(records, rec)
	}
	return records, nil
}

func (r *evidenceRepository) GetChainRange(ctx context.Context, tenantID string, fromSeq, toSeq int64) ([]*evidence.Record, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT
			evidence_id, tenant_id, brand_id, chain_sequence,
			aggregate_type, aggregate_id, producer_service, event_id,
			occurred_at, recorded_at, jurisdiction_code, data_residency_region,
			correlation_id, causation_id, policy_version_id, payload_json,
			payload_hash, previous_hash, merkle_root, signing_key_id,
			signing_algorithm, signature, source_system, created_by
		FROM evidence.records
		WHERE tenant_id = $1 AND chain_sequence BETWEEN $2 AND $3
		ORDER BY chain_sequence ASC
	`, tenantID, fromSeq, toSeq)
	if err != nil {
		return nil, fmt.Errorf("postgres.GetChainRange: %w", err)
	}
	defer rows.Close()

	var records []*evidence.Record
	for rows.Next() {
		rec, err := scanRecord(rows)
		if err != nil {
			return nil, err
		}
		records = append(records, rec)
	}
	return records, nil
}

func (r *evidenceRepository) NextSequence(ctx context.Context) (int64, error) {
	queryer := GetQueryer(ctx, r.pool)
	var seq int64
	err := queryer.QueryRow(ctx, "SELECT nextval('evidence.chain_sequence_seq')").Scan(&seq)
	if err != nil {
		return 0, fmt.Errorf("postgres.NextSequence: %w", err)
	}
	return seq, nil
}

func (r *evidenceRepository) LatestPayloadHash(ctx context.Context) (string, int64, error) {
	queryer := GetQueryer(ctx, r.pool)
	var hash string
	var seq int64
	err := queryer.QueryRow(ctx, `
		SELECT payload_hash, chain_sequence
		FROM evidence.records
		ORDER BY chain_sequence DESC
		LIMIT 1
	`).Scan(&hash, &seq)

	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) || err.Error() == "no rows in result set" {
			return evidence.GenesisHash, 0, nil
		}
		return "", 0, fmt.Errorf("postgres.LatestPayloadHash: %w", err)
	}
	return hash, seq, nil
}

func (r *evidenceRepository) LogVerification(ctx context.Context, entry *evidence.VerificationLogEntry) error {
	_, err := r.pool.Exec(ctx, `
		INSERT INTO evidence.verification_log (
			evidence_id, tenant_id, verified_by_service, verification_type,
			result, chain_from_seq, chain_to_seq, detail, correlation_id, verified_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, NOW())
	`,
		nullUUID(entry.EvidenceID), entry.TenantID, entry.VerifiedByService,
		entry.VerificationType, entry.Result,
		nullInt64(entry.ChainFromSeq), nullInt64(entry.ChainToSeq),
		nullString(entry.Detail), nullUUID(entry.CorrelationID),
	)
	if err != nil {
		return fmt.Errorf("postgres.LogVerification: %w", err)
	}
	return nil
}

// ─── Helpers ────────────────────────────────────────────────────────────────

type rowScanner interface {
	Scan(dest ...any) error
}

func scanRecord(row rowScanner) (*evidence.Record, error) {
	var rec evidence.Record
	var eventID, correlationID, causationID sql.NullString
	var merkleRoot sql.NullString

	err := row.Scan(
		&rec.EvidenceID, &rec.TenantID, &rec.BrandID, &rec.ChainSequence,
		&rec.AggregateType, &rec.AggregateID, &rec.ProducerService, &eventID,
		&rec.OccurredAt, &rec.RecordedAt, &rec.JurisdictionCode, &rec.DataResidencyRegion,
		&correlationID, &causationID, &rec.PolicyVersionID, &rec.PayloadJSON,
		&rec.PayloadHash, &rec.PreviousHash, &merkleRoot, &rec.SigningKeyID,
		&rec.SigningAlgorithm, &rec.Signature, &rec.SourceSystem, &rec.CreatedBy,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) || err.Error() == "no rows in result set" {
			return nil, nil
		}
		return nil, fmt.Errorf("postgres.scanRecord: %w", err)
	}

	rec.EventID = eventID.String
	rec.CorrelationID = correlationID.String
	rec.CausationID = causationID.String
	rec.MerkleRoot = merkleRoot.String

	return &rec, nil
}

func nullUUID(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func nullString(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func nullInt64(n int64) any {
	if n == 0 {
		return nil
	}
	return n
}
