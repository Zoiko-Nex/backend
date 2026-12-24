package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"
)

// EvidenceIDRepository stamps the Evidence Ledger id on the row it is about.
type EvidenceIDRepository struct{ pool *pgxpool.Pool }

func NewEvidenceIDRepository(pool *pgxpool.Pool) *EvidenceIDRepository {
	return &EvidenceIDRepository{pool: pool}
}

// evidenceTables maps a ledger aggregate type to its table and key column.
var evidenceTables = map[string][2]string{
	"SettlementRun":     {"settlement.settlement_runs", "run_id"},
	"PartnerCostLine":   {"settlement.partner_cost_lines", "cost_line_id"},
	"SettlementDispute": {"settlement.settlement_disputes", "dispute_id"},
}

func (r *EvidenceIDRepository) SetEvidenceID(ctx context.Context, aggregateType, tenantID, aggregateID, evidenceID string) error {
	t, ok := evidenceTables[aggregateType]
	if !ok {
		return fmt.Errorf("set evidence id: unknown aggregate type %q", aggregateType)
	}
	cmd, err := GetQueryer(ctx, r.pool).Exec(ctx,
		`UPDATE `+t[0]+` SET evidence_id = $1 WHERE `+t[1]+` = $2::uuid AND tenant_id = $3::uuid`,
		evidenceID, aggregateID, tenantID)
	if err != nil {
		return fmt.Errorf("set evidence id: %w", err)
	}
	if cmd.RowsAffected() != 1 {
		return fmt.Errorf("set evidence id: %s %s not found", aggregateType, aggregateID)
	}
	return nil
}
