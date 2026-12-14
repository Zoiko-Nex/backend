package leakage

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"

	domain "zoikonex/revenue-assurance/internal/domain/leakage"
	recon "zoikonex/revenue-assurance/internal/domain/reconciliation"
	pgstore "zoikonex/revenue-assurance/internal/repository/postgres"
)

// LeakageCaseUsecase defines the application-level operations for leakage cases.
type LeakageCaseUsecase interface {
	OpenCase(ctx context.Context, tenantID, brandID, runID, leakageType, severity, description string, amountMinorUnits *int64, currencyCode, sourceAggType, sourceAggID, createdBy string) (*domain.LeakageCase, error)
	InvestigateCase(ctx context.Context, tenantID, caseID, assignedTo, updatedBy string) error
	ResolveCase(ctx context.Context, tenantID, caseID, resolutionNotes, updatedBy string) error
	WriteOffCase(ctx context.Context, tenantID, caseID, reason, updatedBy string) error
	MarkFalsePositive(ctx context.Context, tenantID, caseID, reason, updatedBy string) error
	GetCase(ctx context.Context, tenantID, caseID string) (*domain.LeakageCase, error)
	ListCases(ctx context.Context, tenantID, status, leakageType, severity string, limit int, cursor string) ([]domain.LeakageCase, string, error)
	ListByRun(ctx context.Context, tenantID, runID string, limit int) ([]domain.LeakageCase, error)
	GetDashboard(ctx context.Context, tenantID string) (map[string]any, error)
}

type leakageCaseUsecase struct {
	caseRepo   domain.LeakageCaseRepository
	outboxRepo recon.OutboxRepository
	txManager  pgstore.TxManager
}

func NewLeakageCaseUsecase(
	caseRepo domain.LeakageCaseRepository,
	outboxRepo recon.OutboxRepository,
	txManager pgstore.TxManager,
) LeakageCaseUsecase {
	return &leakageCaseUsecase{
		caseRepo:   caseRepo,
		outboxRepo: outboxRepo,
		txManager:  txManager,
	}
}

func (uc *leakageCaseUsecase) OpenCase(ctx context.Context, tenantID, brandID, runID, leakageType, severity, description string, amountMinorUnits *int64, currencyCode, sourceAggType, sourceAggID, createdBy string) (*domain.LeakageCase, error) {
	lc := &domain.LeakageCase{}
	id := generateUUID()

	// Auto-derive severity from amount if not provided
	if severity == "" {
		severity = domain.DeriveSeverity(amountMinorUnits)
	}

	event, err := lc.Open(id, tenantID, brandID, runID, leakageType, severity, description, amountMinorUnits, currencyCode, sourceAggType, sourceAggID, createdBy)
	if err != nil {
		return nil, err
	}

	err = uc.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		if err := uc.caseRepo.Create(txCtx, lc); err != nil {
			return err
		}

		payloadJSON, err := json.Marshal(event)
		if err != nil {
			return fmt.Errorf("failed to marshal leakage event: %w", err)
		}
		_ = payloadJSON

		eventName := "assurance.leakage_case.opened.v1"
		envelopeJSON, err := pgstore.WrapEvent(eventName, tenantID, "", event)
		if err != nil {
			return err
		}

		outbox := &recon.Outbox{
			AggregateType: "leakage_case",
			AggregateID:   lc.ID,
			EventType:     eventName,
			PayloadJSON:   envelopeJSON,
		}
		return uc.outboxRepo.Create(txCtx, outbox)
	})

	if err != nil {
		return nil, err
	}
	return lc, nil
}

func (uc *leakageCaseUsecase) InvestigateCase(ctx context.Context, tenantID, caseID, assignedTo, updatedBy string) error {
	return uc.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		lc, err := uc.caseRepo.GetByID(txCtx, tenantID, caseID)
		if err != nil {
			return err
		}
		if lc == nil {
			return domain.ErrCaseNotFound
		}

		event, err := lc.Investigate(assignedTo, updatedBy)
		if err != nil {
			return err
		}

		if err := uc.caseRepo.Update(txCtx, lc); err != nil {
			return err
		}

		eventName := "assurance.leakage_case.investigating.v1"
		envelopeJSON, err := pgstore.WrapEvent(eventName, tenantID, "", event)
		if err != nil {
			return err
		}

		outbox := &recon.Outbox{
			AggregateType: "leakage_case",
			AggregateID:   lc.ID,
			EventType:     eventName,
			PayloadJSON:   envelopeJSON,
		}
		return uc.outboxRepo.Create(txCtx, outbox)
	})
}

func (uc *leakageCaseUsecase) ResolveCase(ctx context.Context, tenantID, caseID, resolutionNotes, updatedBy string) error {
	return uc.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		lc, err := uc.caseRepo.GetByID(txCtx, tenantID, caseID)
		if err != nil {
			return err
		}
		if lc == nil {
			return domain.ErrCaseNotFound
		}

		event, err := lc.Resolve(resolutionNotes, updatedBy)
		if err != nil {
			return err
		}

		if err := uc.caseRepo.Update(txCtx, lc); err != nil {
			return err
		}

		eventName := "assurance.leakage_case.resolved.v1"
		envelopeJSON, err := pgstore.WrapEvent(eventName, tenantID, "", event)
		if err != nil {
			return err
		}

		outbox := &recon.Outbox{
			AggregateType: "leakage_case",
			AggregateID:   lc.ID,
			EventType:     eventName,
			PayloadJSON:   envelopeJSON,
		}
		return uc.outboxRepo.Create(txCtx, outbox)
	})
}

func (uc *leakageCaseUsecase) WriteOffCase(ctx context.Context, tenantID, caseID, reason, updatedBy string) error {
	return uc.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		lc, err := uc.caseRepo.GetByID(txCtx, tenantID, caseID)
		if err != nil {
			return err
		}
		if lc == nil {
			return domain.ErrCaseNotFound
		}

		event, err := lc.WriteOff(reason, updatedBy)
		if err != nil {
			return err
		}

		if err := uc.caseRepo.Update(txCtx, lc); err != nil {
			return err
		}

		eventName := "assurance.leakage_case.written_off.v1"
		envelopeJSON, err := pgstore.WrapEvent(eventName, tenantID, "", event)
		if err != nil {
			return err
		}

		outbox := &recon.Outbox{
			AggregateType: "leakage_case",
			AggregateID:   lc.ID,
			EventType:     eventName,
			PayloadJSON:   envelopeJSON,
		}
		return uc.outboxRepo.Create(txCtx, outbox)
	})
}

func (uc *leakageCaseUsecase) MarkFalsePositive(ctx context.Context, tenantID, caseID, reason, updatedBy string) error {
	return uc.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		lc, err := uc.caseRepo.GetByID(txCtx, tenantID, caseID)
		if err != nil {
			return err
		}
		if lc == nil {
			return domain.ErrCaseNotFound
		}

		event, err := lc.MarkFalsePositive(reason, updatedBy)
		if err != nil {
			return err
		}

		if err := uc.caseRepo.Update(txCtx, lc); err != nil {
			return err
		}

		eventName := "assurance.leakage_case.false_positive.v1"
		envelopeJSON, err := pgstore.WrapEvent(eventName, tenantID, "", event)
		if err != nil {
			return err
		}

		outbox := &recon.Outbox{
			AggregateType: "leakage_case",
			AggregateID:   lc.ID,
			EventType:     eventName,
			PayloadJSON:   envelopeJSON,
		}
		return uc.outboxRepo.Create(txCtx, outbox)
	})
}

func (uc *leakageCaseUsecase) GetCase(ctx context.Context, tenantID, caseID string) (*domain.LeakageCase, error) {
	lc, err := uc.caseRepo.GetByID(ctx, tenantID, caseID)
	if err != nil {
		return nil, err
	}
	if lc == nil {
		return nil, domain.ErrCaseNotFound
	}
	return lc, nil
}

func (uc *leakageCaseUsecase) ListCases(ctx context.Context, tenantID, status, leakageType, severity string, limit int, cursor string) ([]domain.LeakageCase, string, error) {
	return uc.caseRepo.ListByTenant(ctx, tenantID, status, leakageType, severity, limit, cursor)
}

func (uc *leakageCaseUsecase) ListByRun(ctx context.Context, tenantID, runID string, limit int) ([]domain.LeakageCase, error) {
	return uc.caseRepo.ListByRun(ctx, tenantID, runID, limit)
}

func (uc *leakageCaseUsecase) GetDashboard(ctx context.Context, tenantID string) (map[string]any, error) {
	severityCounts, err := uc.caseRepo.CountBySeverity(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	statusCounts, err := uc.caseRepo.CountByStatus(ctx, tenantID)
	if err != nil {
		return nil, err
	}

	return map[string]any{
		"severity_counts": severityCounts,
		"status_counts":   statusCounts,
	}, nil
}

func generateUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}
