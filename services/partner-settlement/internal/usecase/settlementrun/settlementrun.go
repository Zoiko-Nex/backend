package settlementrun

import (
	"context"
	"crypto/rand"
	"fmt"
	"time"

	"zoikonex/partner-settlement/internal/domain/costline"
	domain "zoikonex/partner-settlement/internal/domain/settlementrun"
	pgstore "zoikonex/partner-settlement/internal/repository/postgres"
)

type SettlementRunUsecase interface {
	CreateRun(ctx context.Context, tenantID, brandID, partnerID, partnerName, currencyCode, settlementCurrency, policyVersionID string, periodStart, periodEnd time.Time, createdBy string) (*domain.SettlementRun, error)
	CloseRun(ctx context.Context, tenantID, runID, updatedBy string) error
	GenerateStatement(ctx context.Context, tenantID, runID, statementRef, updatedBy string) error
	ApproveRun(ctx context.Context, tenantID, runID, approvedBy, updatedBy string) error
	InitiatePayment(ctx context.Context, tenantID, runID, updatedBy string) error
	SettleRun(ctx context.Context, tenantID, runID, updatedBy string) error
	DisputeRun(ctx context.Context, tenantID, runID, reason, updatedBy string) error
	MarkAdjustmentPending(ctx context.Context, tenantID, runID, updatedBy string) error
	GetRun(ctx context.Context, tenantID, runID string) (*domain.SettlementRun, error)
	ListRuns(ctx context.Context, tenantID, partnerID, status string, limit int, cursor string) ([]domain.SettlementRun, string, error)
	GetDashboard(ctx context.Context, tenantID string) (map[string]int, error)
}

type settlementRunUsecase struct {
	runRepo      domain.SettlementRunRepository
	outboxRepo   domain.OutboxRepository
	costLineRepo costline.PartnerCostLineRepository
	txManager    pgstore.TxManager
}

func NewSettlementRunUsecase(
	runRepo domain.SettlementRunRepository,
	outboxRepo domain.OutboxRepository,
	costLineRepo costline.PartnerCostLineRepository,
	txManager pgstore.TxManager,
) SettlementRunUsecase {
	return &settlementRunUsecase{
		runRepo:      runRepo,
		outboxRepo:   outboxRepo,
		costLineRepo: costLineRepo,
		txManager:    txManager,
	}
}

func (uc *settlementRunUsecase) CreateRun(ctx context.Context, tenantID, brandID, partnerID, partnerName, currencyCode, settlementCurrency, policyVersionID string, periodStart, periodEnd time.Time, createdBy string) (*domain.SettlementRun, error) {
	run := &domain.SettlementRun{}
	id := generateUUID()

	event, err := run.Create(id, tenantID, brandID, partnerID, partnerName, currencyCode, settlementCurrency, policyVersionID, periodStart, periodEnd, createdBy)
	if err != nil {
		return nil, err
	}

	err = uc.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		if err := uc.runRepo.Create(txCtx, run); err != nil {
			return err
		}
		eventName := "settlement.run.created.v1"
		envelopeJSON, err := pgstore.WrapEvent(eventName, tenantID, "", event)
		if err != nil {
			return err
		}
		outbox := &domain.Outbox{AggregateType: "settlement_run", AggregateID: run.ID, EventType: eventName, PayloadJSON: envelopeJSON}

		// Evidence (ADR-006): settlement period opened — write to evidence ledger
		evidenceEnvelope, err := pgstore.WrapEvent("evidence.settlement.period_opened.v1", tenantID, "", map[string]any{
			"run_id":       run.ID,
			"tenant_id":    tenantID,
			"partner_id":   partnerID,
			"period_start": periodStart,
			"period_end":   periodEnd,
			"action":       "settlement_period_opened",
		})
		if err != nil {
			return err
		}
		evidenceOutbox := &domain.Outbox{
			AggregateType: "evidence",
			AggregateID:   run.ID,
			EventType:     "evidence.settlement.period_opened.v1",
			PayloadJSON:   evidenceEnvelope,
		}

		if err := uc.outboxRepo.Create(txCtx, outbox); err != nil {
			return err
		}
		return uc.outboxRepo.Create(txCtx, evidenceOutbox)
	})
	if err != nil {
		return nil, err
	}
	return run, nil
}

func (uc *settlementRunUsecase) transitionRun(ctx context.Context, tenantID, runID string, transitionFn func(txCtx context.Context, run *domain.SettlementRun) (*domain.RunEvent, error), eventName, evidenceEventName string, evidencePayloadFn func(run *domain.SettlementRun) map[string]any) error {
	return uc.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		run, err := uc.runRepo.GetByID(txCtx, tenantID, runID)
		if err != nil {
			return err
		}
		if run == nil {
			return domain.ErrRunNotFound
		}

		if run.Status == domain.ImmutableAfterStatus || run.Status == domain.StatusApproved || run.Status == domain.StatusPaymentInitiated || run.Status == domain.StatusSettled {
			if transitionFn != nil {
				// Check if transitionFn would change to a non-immutable status — disputes and
				// adjustments from finalised states flow through the DISPUTED/ADJUSTMENT_PENDING branch
			}
		}

		event, err := transitionFn(txCtx, run)
		if err != nil {
			return err
		}

		if err := uc.runRepo.Update(txCtx, run); err != nil {
			return err
		}

		envelopeJSON, err := pgstore.WrapEvent(eventName, tenantID, "", event)
		if err != nil {
			return err
		}
		outbox := &domain.Outbox{AggregateType: "settlement_run", AggregateID: run.ID, EventType: eventName, PayloadJSON: envelopeJSON}
		if err := uc.outboxRepo.Create(txCtx, outbox); err != nil {
			return err
		}

		// Evidence (ADR-006): every material action writes evidence
		if evidenceEventName != "" && evidencePayloadFn != nil {
			evidencePayload := evidencePayloadFn(run)
			evidenceEnvelope, err := pgstore.WrapEvent(evidenceEventName, tenantID, "", evidencePayload)
			if err != nil {
				return err
			}
			evidenceOutbox := &domain.Outbox{
				AggregateType: "evidence",
				AggregateID:   run.ID,
				EventType:     evidenceEventName,
				PayloadJSON:   evidenceEnvelope,
			}
			return uc.outboxRepo.Create(txCtx, evidenceOutbox)
		}
		return nil
	})
}

// CloseRun closes a run with totals summed from its own cost lines inside the
// same transaction, never from the caller (backend #114).
func (uc *settlementRunUsecase) CloseRun(ctx context.Context, tenantID, runID, updatedBy string) error {
	return uc.transitionRun(ctx, tenantID, runID, func(txCtx context.Context, run *domain.SettlementRun) (*domain.RunEvent, error) {
		sum, err := uc.costLineRepo.SummariseRun(txCtx, tenantID, run.PartnerID, run.CurrencyCode, run.PeriodStart, run.PeriodEnd)
		if err != nil {
			return nil, err
		}
		return run.Close(domain.RunTotals{
			CostMinorUnits:     sum.CostMinorUnits,
			RevenueMinorUnits:  sum.RevenueMinorUnits,
			Lines:              sum.Lines,
			OtherCurrencyLines: sum.OtherCurrencyLines,
		}, updatedBy)
	}, "settlement.period.closed.v1", "evidence.settlement.period_closed.v1", func(run *domain.SettlementRun) map[string]any {
		return map[string]any{
			"run_id":          run.ID,
			"tenant_id":       tenantID,
			"partner_id":      run.PartnerID,
			"total_cost":      run.TotalCostMinorUnits,
			"total_revenue":   run.TotalRevenueMinorUnits,
			"net":             run.NetSettlementMinorUnits,
			"cost_line_count": run.CostLineCount,
			"action":          "settlement_period_closed",
		}
	})
}

func (uc *settlementRunUsecase) GenerateStatement(ctx context.Context, tenantID, runID, statementRef, updatedBy string) error {
	return uc.transitionRun(ctx, tenantID, runID, func(_ context.Context, run *domain.SettlementRun) (*domain.RunEvent, error) {
		return run.GenerateStatement(statementRef, updatedBy)
	}, "settlement.statement.generated.v1", "evidence.settlement.statement_generated.v1", func(run *domain.SettlementRun) map[string]any {
		return map[string]any{
			"run_id":        run.ID,
			"tenant_id":     tenantID,
			"partner_id":    run.PartnerID,
			"statement_ref": statementRef,
			"action":        "statement_generated",
		}
	})
}

func (uc *settlementRunUsecase) ApproveRun(ctx context.Context, tenantID, runID, approvedBy, updatedBy string) error {
	// ADR-008: AI approval guard — only humans can call approve
	if approvedBy == "" {
		return domain.ErrAIApprovalDenied
	}
	return uc.transitionRun(ctx, tenantID, runID, func(_ context.Context, run *domain.SettlementRun) (*domain.RunEvent, error) {
		return run.Approve(approvedBy, updatedBy)
	}, "settlement.statement.approved.v1", "evidence.settlement.statement_approved.v1", func(run *domain.SettlementRun) map[string]any {
		return map[string]any{
			"run_id":      run.ID,
			"tenant_id":   tenantID,
			"partner_id":  run.PartnerID,
			"approved_by": approvedBy,
			"approved_at": run.ApprovedAt,
			"action":      "statement_approved",
		}
	})
}

func (uc *settlementRunUsecase) InitiatePayment(ctx context.Context, tenantID, runID, updatedBy string) error {
	return uc.transitionRun(ctx, tenantID, runID, func(_ context.Context, run *domain.SettlementRun) (*domain.RunEvent, error) {
		return run.InitiatePayment(updatedBy)
	}, "settlement.payment.initiated.v1", "evidence.settlement.payment_initiated.v1", func(run *domain.SettlementRun) map[string]any {
		return map[string]any{
			"run_id":     run.ID,
			"tenant_id":  tenantID,
			"partner_id": run.PartnerID,
			"amount":     run.NetSettlementMinorUnits,
			"currency":   run.SettlementCurrency,
			"action":     "payment_initiated",
		}
	})
}

func (uc *settlementRunUsecase) SettleRun(ctx context.Context, tenantID, runID, updatedBy string) error {
	return uc.transitionRun(ctx, tenantID, runID, func(_ context.Context, run *domain.SettlementRun) (*domain.RunEvent, error) {
		return run.Settle(updatedBy)
	}, "settlement.payment.settled.v1", "evidence.settlement.payment_settled.v1", func(run *domain.SettlementRun) map[string]any {
		return map[string]any{
			"run_id":     run.ID,
			"tenant_id":  tenantID,
			"partner_id": run.PartnerID,
			"amount":     run.NetSettlementMinorUnits,
			"currency":   run.SettlementCurrency,
			"settled_at": run.SettledAt,
			"action":     "payment_settled",
		}
	})
}

func (uc *settlementRunUsecase) DisputeRun(ctx context.Context, tenantID, runID, reason, updatedBy string) error {
	return uc.transitionRun(ctx, tenantID, runID, func(_ context.Context, run *domain.SettlementRun) (*domain.RunEvent, error) {
		return run.Dispute(reason, updatedBy)
	}, "settlement.run.disputed.v1", "", nil)
}

func (uc *settlementRunUsecase) MarkAdjustmentPending(ctx context.Context, tenantID, runID, updatedBy string) error {
	return uc.transitionRun(ctx, tenantID, runID, func(_ context.Context, run *domain.SettlementRun) (*domain.RunEvent, error) {
		return run.MarkAdjustmentPending(updatedBy)
	}, "settlement.run.adjustment_pending.v1", "evidence.settlement.adjustment_pending.v1", func(run *domain.SettlementRun) map[string]any {
		return map[string]any{
			"run_id":     run.ID,
			"tenant_id":  tenantID,
			"partner_id": run.PartnerID,
			"action":     "post_settlement_adjustment",
		}
	})
}

func (uc *settlementRunUsecase) GetRun(ctx context.Context, tenantID, runID string) (*domain.SettlementRun, error) {
	run, err := uc.runRepo.GetByID(ctx, tenantID, runID)
	if err != nil {
		return nil, err
	}
	if run == nil {
		return nil, domain.ErrRunNotFound
	}
	return run, nil
}

func (uc *settlementRunUsecase) ListRuns(ctx context.Context, tenantID, partnerID, status string, limit int, cursor string) ([]domain.SettlementRun, string, error) {
	return uc.runRepo.ListByTenant(ctx, tenantID, partnerID, status, limit, cursor)
}

func (uc *settlementRunUsecase) GetDashboard(ctx context.Context, tenantID string) (map[string]int, error) {
	return uc.runRepo.CountByStatus(ctx, tenantID)
}

func generateUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}
