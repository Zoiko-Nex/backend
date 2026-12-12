package dispute

import (
	"context"
	"crypto/rand"
	"fmt"

	domain "zoikonex/partner-settlement/internal/domain/dispute"
	srun "zoikonex/partner-settlement/internal/domain/settlementrun"
	pgstore "zoikonex/partner-settlement/internal/repository/postgres"
)

type DisputeUsecase interface {
	OpenDispute(ctx context.Context, tenantID, brandID, runID, partnerID, reason, createdBy string) (*domain.SettlementDispute, error)
	InvestigateDispute(ctx context.Context, tenantID, disputeID, assignedTo, updatedBy string) error
	ResolveDispute(ctx context.Context, tenantID, disputeID, resolutionNotes string, adjustmentMinorUnits *int64, currencyCode, updatedBy string) error
	RejectDispute(ctx context.Context, tenantID, disputeID, resolutionNotes, updatedBy string) error
	EscalateDispute(ctx context.Context, tenantID, disputeID, updatedBy string) error
	GetDispute(ctx context.Context, tenantID, disputeID string) (*domain.SettlementDispute, error)
	ListDisputes(ctx context.Context, tenantID, status string, limit int, cursor string) ([]domain.SettlementDispute, string, error)
	ListByRun(ctx context.Context, tenantID, runID string, limit int) ([]domain.SettlementDispute, error)
	GetDashboard(ctx context.Context, tenantID string) (map[string]int, error)
}

type disputeUsecase struct {
	disputeRepo domain.SettlementDisputeRepository
	outboxRepo  srun.OutboxRepository
	txManager   pgstore.TxManager
}

func NewDisputeUsecase(
	disputeRepo domain.SettlementDisputeRepository,
	outboxRepo srun.OutboxRepository,
	txManager pgstore.TxManager,
) DisputeUsecase {
	return &disputeUsecase{disputeRepo: disputeRepo, outboxRepo: outboxRepo, txManager: txManager}
}

func (uc *disputeUsecase) OpenDispute(ctx context.Context, tenantID, brandID, runID, partnerID, reason, createdBy string) (*domain.SettlementDispute, error) {
	d := &domain.SettlementDispute{}
	id := generateUUID()

	event, err := d.Open(id, tenantID, brandID, runID, partnerID, reason, createdBy)
	if err != nil {
		return nil, err
	}

	err = uc.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		if err := uc.disputeRepo.Create(txCtx, d); err != nil {
			return err
		}
		eventName := "settlement.dispute.opened.v1"
		envelopeJSON, err := pgstore.WrapEvent(eventName, tenantID, "", event)
		if err != nil {
			return err
		}
		outbox := &srun.Outbox{AggregateType: "settlement_dispute", AggregateID: d.ID, EventType: eventName, PayloadJSON: envelopeJSON}
		return uc.outboxRepo.Create(txCtx, outbox)
	})
	if err != nil {
		return nil, err
	}
	return d, nil
}

func (uc *disputeUsecase) transitionDispute(ctx context.Context, tenantID, disputeID string, fn func(d *domain.SettlementDispute) (*domain.DisputeEvent, error), eventName string) error {
	return uc.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		d, err := uc.disputeRepo.GetByID(txCtx, tenantID, disputeID)
		if err != nil {
			return err
		}
		if d == nil {
			return domain.ErrDisputeNotFound
		}
		event, err := fn(d)
		if err != nil {
			return err
		}
		if err := uc.disputeRepo.Update(txCtx, d); err != nil {
			return err
		}
		envelopeJSON, err := pgstore.WrapEvent(eventName, tenantID, "", event)
		if err != nil {
			return err
		}
		outbox := &srun.Outbox{AggregateType: "settlement_dispute", AggregateID: d.ID, EventType: eventName, PayloadJSON: envelopeJSON}
		return uc.outboxRepo.Create(txCtx, outbox)
	})
}

func (uc *disputeUsecase) InvestigateDispute(ctx context.Context, tenantID, disputeID, assignedTo, updatedBy string) error {
	return uc.transitionDispute(ctx, tenantID, disputeID, func(d *domain.SettlementDispute) (*domain.DisputeEvent, error) {
		return d.Investigate(assignedTo, updatedBy)
	}, "settlement.dispute.investigating.v1")
}

func (uc *disputeUsecase) ResolveDispute(ctx context.Context, tenantID, disputeID, resolutionNotes string, adjustmentMinorUnits *int64, currencyCode, updatedBy string) error {
	return uc.transitionDispute(ctx, tenantID, disputeID, func(d *domain.SettlementDispute) (*domain.DisputeEvent, error) {
		return d.Resolve(resolutionNotes, adjustmentMinorUnits, currencyCode, updatedBy)
	}, "settlement.dispute.resolved.v1")
}

func (uc *disputeUsecase) RejectDispute(ctx context.Context, tenantID, disputeID, resolutionNotes, updatedBy string) error {
	return uc.transitionDispute(ctx, tenantID, disputeID, func(d *domain.SettlementDispute) (*domain.DisputeEvent, error) {
		return d.Reject(resolutionNotes, updatedBy)
	}, "settlement.dispute.rejected.v1")
}

func (uc *disputeUsecase) EscalateDispute(ctx context.Context, tenantID, disputeID, updatedBy string) error {
	return uc.transitionDispute(ctx, tenantID, disputeID, func(d *domain.SettlementDispute) (*domain.DisputeEvent, error) {
		return d.Escalate(updatedBy)
	}, "settlement.dispute.escalated.v1")
}

func (uc *disputeUsecase) GetDispute(ctx context.Context, tenantID, disputeID string) (*domain.SettlementDispute, error) {
	d, err := uc.disputeRepo.GetByID(ctx, tenantID, disputeID)
	if err != nil {
		return nil, err
	}
	if d == nil {
		return nil, domain.ErrDisputeNotFound
	}
	return d, nil
}

func (uc *disputeUsecase) ListDisputes(ctx context.Context, tenantID, status string, limit int, cursor string) ([]domain.SettlementDispute, string, error) {
	return uc.disputeRepo.ListByTenant(ctx, tenantID, status, limit, cursor)
}

func (uc *disputeUsecase) ListByRun(ctx context.Context, tenantID, runID string, limit int) ([]domain.SettlementDispute, error) {
	return uc.disputeRepo.ListByRun(ctx, tenantID, runID, limit)
}

func (uc *disputeUsecase) GetDashboard(ctx context.Context, tenantID string) (map[string]int, error) {
	return uc.disputeRepo.CountByStatus(ctx, tenantID)
}

func generateUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}
