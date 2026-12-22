package reconciliation

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"time"

	domain "zoikonex/revenue-assurance/internal/domain/reconciliation"
	pgstore "zoikonex/revenue-assurance/internal/repository/postgres"
)

// ReconciliationUsecase defines the application-level operations for reconciliation runs.
type ReconciliationUsecase interface {
	StartRun(ctx context.Context, tenantID, brandID, runType string, periodStart, periodEnd time.Time, createdBy string) (*domain.ReconciliationRun, error)
	CompleteRun(ctx context.Context, tenantID, runID string, checked, matched, mismatched, missing int64, leakageCases int, notes, evidenceID, updatedBy string) error
	FailRun(ctx context.Context, tenantID, runID, errorDetails, updatedBy string) error
	PartialRun(ctx context.Context, tenantID, runID string, checked, matched, mismatched, missing int64, leakageCases int, notes, errorDetails, evidenceID, updatedBy string) error
	GetRun(ctx context.Context, tenantID, runID string) (*domain.ReconciliationRun, error)
	ListRuns(ctx context.Context, tenantID, status, runType string, limit int, cursor string) ([]domain.ReconciliationRun, string, error)
	GetDashboard(ctx context.Context, tenantID string) (map[string]int, error)
}

type reconciliationUsecase struct {
	runRepo    domain.ReconciliationRunRepository
	outboxRepo domain.OutboxRepository
	txManager  pgstore.TxManager
}

func NewReconciliationUsecase(
	runRepo domain.ReconciliationRunRepository,
	outboxRepo domain.OutboxRepository,
	txManager pgstore.TxManager,
) ReconciliationUsecase {
	return &reconciliationUsecase{
		runRepo:    runRepo,
		outboxRepo: outboxRepo,
		txManager:  txManager,
	}
}

func (uc *reconciliationUsecase) StartRun(ctx context.Context, tenantID, brandID, runType string, periodStart, periodEnd time.Time, createdBy string) (*domain.ReconciliationRun, error) {
	run := &domain.ReconciliationRun{}
	id := generateUUID()

	event, err := run.Start(id, tenantID, brandID, runType, periodStart, periodEnd, createdBy)
	if err != nil {
		return nil, err
	}

	err = uc.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		if err := uc.runRepo.Create(txCtx, run); err != nil {
			return err
		}

		payloadJSON, err := json.Marshal(event)
		if err != nil {
			return fmt.Errorf("failed to marshal run event: %w", err)
		}
		eventName := "assurance.reconciliation_run.started.v1"
		envelopeJSON, err := pgstore.WrapEvent(eventName, tenantID, "", event)
		if err != nil {
			return err
		}
		_ = payloadJSON // envelopeJSON already contains the payload

		outbox := &domain.Outbox{
			AggregateType: "reconciliation_run",
			AggregateID:   run.ID,
			EventType:     eventName,
			PayloadJSON:   envelopeJSON,
		}
		return uc.outboxRepo.Create(txCtx, outbox)
	})

	if err != nil {
		return nil, err
	}
	return run, nil
}

func (uc *reconciliationUsecase) CompleteRun(ctx context.Context, tenantID, runID string, checked, matched, mismatched, missing int64, leakageCases int, notes, evidenceID, updatedBy string) error {
	return uc.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		run, err := uc.runRepo.GetByID(txCtx, tenantID, runID)
		if err != nil {
			return err
		}
		if run == nil {
			return domain.ErrRunNotFound
		}

		event, err := run.Complete(checked, matched, mismatched, missing, leakageCases, notes, evidenceID, updatedBy)
		if err != nil {
			return err
		}

		if err := uc.runRepo.Update(txCtx, run); err != nil {
			return err
		}

		eventName := "assurance.reconciliation_run.completed.v1"
		envelopeJSON, err := pgstore.WrapEvent(eventName, tenantID, "", event)
		if err != nil {
			return err
		}

		outbox := &domain.Outbox{
			AggregateType: "reconciliation_run",
			AggregateID:   run.ID,
			EventType:     eventName,
			PayloadJSON:   envelopeJSON,
		}
		return uc.outboxRepo.Create(txCtx, outbox)
	})
}

func (uc *reconciliationUsecase) FailRun(ctx context.Context, tenantID, runID, errorDetails, updatedBy string) error {
	return uc.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		run, err := uc.runRepo.GetByID(txCtx, tenantID, runID)
		if err != nil {
			return err
		}
		if run == nil {
			return domain.ErrRunNotFound
		}

		event, err := run.Fail(errorDetails, updatedBy)
		if err != nil {
			return err
		}

		if err := uc.runRepo.Update(txCtx, run); err != nil {
			return err
		}

		eventName := "assurance.reconciliation_run.failed.v1"
		envelopeJSON, err := pgstore.WrapEvent(eventName, tenantID, "", event)
		if err != nil {
			return err
		}

		outbox := &domain.Outbox{
			AggregateType: "reconciliation_run",
			AggregateID:   run.ID,
			EventType:     eventName,
			PayloadJSON:   envelopeJSON,
		}
		return uc.outboxRepo.Create(txCtx, outbox)
	})
}

func (uc *reconciliationUsecase) PartialRun(ctx context.Context, tenantID, runID string, checked, matched, mismatched, missing int64, leakageCases int, notes, errorDetails, evidenceID, updatedBy string) error {
	return uc.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		run, err := uc.runRepo.GetByID(txCtx, tenantID, runID)
		if err != nil {
			return err
		}
		if run == nil {
			return domain.ErrRunNotFound
		}

		event, err := run.Partial(checked, matched, mismatched, missing, leakageCases, notes, errorDetails, evidenceID, updatedBy)
		if err != nil {
			return err
		}

		if err := uc.runRepo.Update(txCtx, run); err != nil {
			return err
		}

		eventName := "assurance.reconciliation_run.partial.v1"
		envelopeJSON, err := pgstore.WrapEvent(eventName, tenantID, "", event)
		if err != nil {
			return err
		}

		outbox := &domain.Outbox{
			AggregateType: "reconciliation_run",
			AggregateID:   run.ID,
			EventType:     eventName,
			PayloadJSON:   envelopeJSON,
		}
		return uc.outboxRepo.Create(txCtx, outbox)
	})
}

func (uc *reconciliationUsecase) GetRun(ctx context.Context, tenantID, runID string) (*domain.ReconciliationRun, error) {
	run, err := uc.runRepo.GetByID(ctx, tenantID, runID)
	if err != nil {
		return nil, err
	}
	if run == nil {
		return nil, domain.ErrRunNotFound
	}
	return run, nil
}

func (uc *reconciliationUsecase) ListRuns(ctx context.Context, tenantID, status, runType string, limit int, cursor string) ([]domain.ReconciliationRun, string, error) {
	return uc.runRepo.ListByTenant(ctx, tenantID, status, runType, limit, cursor)
}

func (uc *reconciliationUsecase) GetDashboard(ctx context.Context, tenantID string) (map[string]int, error) {
	return uc.runRepo.CountByStatus(ctx, tenantID)
}

func generateUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}
