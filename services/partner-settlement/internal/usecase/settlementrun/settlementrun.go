package settlementrun

import (
	"context"
	"crypto/rand"
	"fmt"
	"time"

	domain "zoikonex/partner-settlement/internal/domain/settlementrun"
	pgstore "zoikonex/partner-settlement/internal/repository/postgres"
)

type SettlementRunUsecase interface {
	CreateRun(ctx context.Context, tenantID, brandID, partnerID, partnerName, currencyCode string, periodStart, periodEnd time.Time, createdBy string) (*domain.SettlementRun, error)
	CalculateRun(ctx context.Context, tenantID, runID string, totalCost, totalRevenue, netSettlement int64, costLineCount int, statementRef, updatedBy string) error
	SubmitForReview(ctx context.Context, tenantID, runID, updatedBy string) error
	ApproveRun(ctx context.Context, tenantID, runID, updatedBy string) error
	SettleRun(ctx context.Context, tenantID, runID, updatedBy string) error
	DisputeRun(ctx context.Context, tenantID, runID, reason, updatedBy string) error
	GetRun(ctx context.Context, tenantID, runID string) (*domain.SettlementRun, error)
	ListRuns(ctx context.Context, tenantID, partnerID, status string, limit int, cursor string) ([]domain.SettlementRun, string, error)
	GetDashboard(ctx context.Context, tenantID string) (map[string]int, error)
}

type settlementRunUsecase struct {
	runRepo    domain.SettlementRunRepository
	outboxRepo domain.OutboxRepository
	txManager  pgstore.TxManager
}

func NewSettlementRunUsecase(
	runRepo domain.SettlementRunRepository,
	outboxRepo domain.OutboxRepository,
	txManager pgstore.TxManager,
) SettlementRunUsecase {
	return &settlementRunUsecase{runRepo: runRepo, outboxRepo: outboxRepo, txManager: txManager}
}

func (uc *settlementRunUsecase) CreateRun(ctx context.Context, tenantID, brandID, partnerID, partnerName, currencyCode string, periodStart, periodEnd time.Time, createdBy string) (*domain.SettlementRun, error) {
	run := &domain.SettlementRun{}
	id := generateUUID()

	event, err := run.Create(id, tenantID, brandID, partnerID, partnerName, currencyCode, periodStart, periodEnd, createdBy)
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
		return uc.outboxRepo.Create(txCtx, outbox)
	})
	if err != nil {
		return nil, err
	}
	return run, nil
}

func (uc *settlementRunUsecase) transitionRun(ctx context.Context, tenantID, runID string, transitionFn func(run *domain.SettlementRun) (*domain.RunEvent, error), eventName string) error {
	return uc.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		run, err := uc.runRepo.GetByID(txCtx, tenantID, runID)
		if err != nil {
			return err
		}
		if run == nil {
			return domain.ErrRunNotFound
		}

		event, err := transitionFn(run)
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
		return uc.outboxRepo.Create(txCtx, outbox)
	})
}

func (uc *settlementRunUsecase) CalculateRun(ctx context.Context, tenantID, runID string, totalCost, totalRevenue, netSettlement int64, costLineCount int, statementRef, updatedBy string) error {
	return uc.transitionRun(ctx, tenantID, runID, func(run *domain.SettlementRun) (*domain.RunEvent, error) {
		return run.Calculate(totalCost, totalRevenue, netSettlement, costLineCount, statementRef, updatedBy)
	}, "settlement.run.calculated.v1")
}

func (uc *settlementRunUsecase) SubmitForReview(ctx context.Context, tenantID, runID, updatedBy string) error {
	return uc.transitionRun(ctx, tenantID, runID, func(run *domain.SettlementRun) (*domain.RunEvent, error) {
		return run.SubmitForReview(updatedBy)
	}, "settlement.run.submitted_for_review.v1")
}

func (uc *settlementRunUsecase) ApproveRun(ctx context.Context, tenantID, runID, updatedBy string) error {
	return uc.transitionRun(ctx, tenantID, runID, func(run *domain.SettlementRun) (*domain.RunEvent, error) {
		return run.Approve(updatedBy)
	}, "settlement.run.approved.v1")
}

func (uc *settlementRunUsecase) SettleRun(ctx context.Context, tenantID, runID, updatedBy string) error {
	return uc.transitionRun(ctx, tenantID, runID, func(run *domain.SettlementRun) (*domain.RunEvent, error) {
		return run.Settle(updatedBy)
	}, "settlement.run.settled.v1")
}

func (uc *settlementRunUsecase) DisputeRun(ctx context.Context, tenantID, runID, reason, updatedBy string) error {
	return uc.transitionRun(ctx, tenantID, runID, func(run *domain.SettlementRun) (*domain.RunEvent, error) {
		return run.Dispute(reason, updatedBy)
	}, "settlement.run.disputed.v1")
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
