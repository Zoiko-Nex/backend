package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/integration-ecosystem/internal/domain/docproposal"
)

// docProposalRepository scopes every read and write to the request's tenant
// (GetTenantID). Proposal IDs come from the URL; without the tenant filter one
// tenant could read another's supplier documentation or apply its proposal,
// registering operations on a connector it does not own.
type docProposalRepository struct {
	pool *pgxpool.Pool
}

func NewDocProposalRepository(pool *pgxpool.Pool) docproposal.Repository {
	return &docProposalRepository{pool: pool}
}

func (r *docProposalRepository) Create(ctx context.Context, p *docproposal.Proposal) error {
	db := GetQueryer(ctx, r.pool)

	err := db.QueryRow(ctx, `
		INSERT INTO integration.doc_proposals
			(connector_id, tenant_id, document_digest, document_bytes, model,
			 analysed_at, detected_auth, detected_base_url, summary, state, created_by)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8, $9, $10, $11)
		RETURNING proposal_id, created_at
	`, p.ConnectorID, p.TenantID, p.DocumentDigest, p.DocumentBytes, p.Model,
		p.AnalysedAt, p.DetectedAuth, p.DetectedBase, p.Summary, p.State, p.CreatedBy,
	).Scan(&p.ProposalID, &p.CreatedAt)
	if err != nil {
		return fmt.Errorf("failed to create documentation proposal: %w", err)
	}

	for i := range p.Operations {
		op := &p.Operations[i]
		err := db.QueryRow(ctx, `
			INSERT INTO integration.doc_proposal_operations
				(proposal_id, operation_name, http_method, path_template, effect,
				 is_retryable, description, evidence, confidence, concern)
			VALUES ($1::uuid, $2, $3, $4, $5, $6, $7, $8, $9, $10)
			RETURNING item_id
		`, p.ProposalID, op.OperationName, op.HTTPMethod, op.PathTemplate, op.Effect,
			op.IsRetryable, op.Description, op.Evidence, op.Confidence, op.Concern,
		).Scan(&op.ItemID)
		if err != nil {
			return fmt.Errorf("failed to store proposed operation %q: %w", op.OperationName, err)
		}
		op.ProposalID = p.ProposalID
	}
	return nil
}

func (r *docProposalRepository) GetByID(ctx context.Context, proposalID string) (*docproposal.Proposal, error) {
	db := GetQueryer(ctx, r.pool)

	var (
		p          docproposal.Proposal
		auth, base *string
		summary    *string
		reviewedBy *string
		reviewedAt *time.Time
	)
	err := db.QueryRow(ctx, `
		SELECT proposal_id, connector_id, tenant_id, document_digest, document_bytes,
		       model, analysed_at, detected_auth, detected_base_url, summary,
		       state, created_by, created_at, reviewed_by, reviewed_at, applied_count
		FROM integration.doc_proposals
		WHERE proposal_id = $1::uuid AND tenant_id = $2::uuid
	`, proposalID, GetTenantID(ctx)).Scan(&p.ProposalID, &p.ConnectorID, &p.TenantID, &p.DocumentDigest, &p.DocumentBytes,
		&p.Model, &p.AnalysedAt, &auth, &base, &summary,
		&p.State, &p.CreatedBy, &p.CreatedAt, &reviewedBy, &reviewedAt, &p.AppliedCount)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to read documentation proposal: %w", err)
	}
	if auth != nil {
		p.DetectedAuth = *auth
	}
	if base != nil {
		p.DetectedBase = *base
	}
	if summary != nil {
		p.Summary = *summary
	}
	if reviewedBy != nil {
		p.ReviewedBy = *reviewedBy
	}
	p.ReviewedAt = reviewedAt

	ops, err := r.operationsFor(ctx, db, p.ProposalID)
	if err != nil {
		return nil, err
	}
	p.Operations = ops
	return &p, nil
}

func (r *docProposalRepository) operationsFor(ctx context.Context, db Queryer, proposalID string) ([]docproposal.ProposedOperation, error) {
	rows, err := db.Query(ctx, `
		SELECT item_id, proposal_id, operation_name, http_method, path_template, effect,
		       is_retryable, COALESCE(description, ''), COALESCE(evidence, ''),
		       COALESCE(confidence, ''), COALESCE(concern, ''), selected, applied,
		       COALESCE(skip_note, '')
		FROM integration.doc_proposal_operations
		WHERE proposal_id = $1::uuid
		ORDER BY created_at, operation_name
	`, proposalID)
	if err != nil {
		return nil, fmt.Errorf("failed to read proposed operations: %w", err)
	}
	defer rows.Close()

	var out []docproposal.ProposedOperation
	for rows.Next() {
		var o docproposal.ProposedOperation
		if err := rows.Scan(&o.ItemID, &o.ProposalID, &o.OperationName, &o.HTTPMethod, &o.PathTemplate,
			&o.Effect, &o.IsRetryable, &o.Description, &o.Evidence, &o.Confidence, &o.Concern,
			&o.Selected, &o.Applied, &o.SkipNote); err != nil {
			return nil, fmt.Errorf("failed to scan proposed operation: %w", err)
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

func (r *docProposalRepository) ListByConnector(ctx context.Context, connectorID string) ([]docproposal.Proposal, error) {
	db := GetQueryer(ctx, r.pool)

	rows, err := db.Query(ctx, `
		SELECT proposal_id, connector_id, model, analysed_at, COALESCE(summary, ''),
		       state, created_by, created_at, applied_count
		FROM integration.doc_proposals
		WHERE connector_id = $1::uuid AND tenant_id = $2::uuid
		ORDER BY created_at DESC
	`, connectorID, GetTenantID(ctx))
	if err != nil {
		return nil, fmt.Errorf("failed to list documentation proposals: %w", err)
	}
	defer rows.Close()

	var out []docproposal.Proposal
	for rows.Next() {
		var p docproposal.Proposal
		if err := rows.Scan(&p.ProposalID, &p.ConnectorID, &p.Model, &p.AnalysedAt, &p.Summary,
			&p.State, &p.CreatedBy, &p.CreatedAt, &p.AppliedCount); err != nil {
			return nil, fmt.Errorf("failed to scan documentation proposal: %w", err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// MarkApplied records which items a reviewer accepted. Items not named are left
// selected=false and applied=false, so the record shows what was declined as
// well as what was taken — a proposal where half the operations were rejected
// is a useful signal about that document and that provider.
func (r *docProposalRepository) MarkApplied(ctx context.Context, proposalID, reviewedBy string, appliedItemIDs []string, at time.Time) error {
	db := GetQueryer(ctx, r.pool)

	if _, err := db.Exec(ctx, `
		UPDATE integration.doc_proposal_operations
		SET selected = TRUE, applied = TRUE
		WHERE proposal_id = $1::uuid AND item_id = ANY($2::uuid[])
		  AND proposal_id IN (SELECT proposal_id FROM integration.doc_proposals WHERE tenant_id = $3::uuid)
	`, proposalID, appliedItemIDs, GetTenantID(ctx)); err != nil {
		return fmt.Errorf("failed to record applied operations: %w", err)
	}

	if _, err := db.Exec(ctx, `
		UPDATE integration.doc_proposals
		SET state = 'APPLIED', reviewed_by = $2, reviewed_at = $3, applied_count = $4
		WHERE proposal_id = $1::uuid AND tenant_id = $5::uuid
	`, proposalID, reviewedBy, at, len(appliedItemIDs), GetTenantID(ctx)); err != nil {
		return fmt.Errorf("failed to close documentation proposal: %w", err)
	}
	return nil
}

func (r *docProposalRepository) MarkDiscarded(ctx context.Context, proposalID, reviewedBy string, at time.Time) error {
	db := GetQueryer(ctx, r.pool)

	if _, err := db.Exec(ctx, `
		UPDATE integration.doc_proposals
		SET state = 'DISCARDED', reviewed_by = $2, reviewed_at = $3
		WHERE proposal_id = $1::uuid AND tenant_id = $4::uuid
	`, proposalID, reviewedBy, at, GetTenantID(ctx)); err != nil {
		return fmt.Errorf("failed to discard documentation proposal: %w", err)
	}
	return nil
}
