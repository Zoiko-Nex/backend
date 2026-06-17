package dispute

import (
	"context"
	"encoding/json"

	"zoikonex/dunning-collections-disputes/internal/domain/dispute"
	"zoikonex/dunning-collections-disputes/internal/domain/outbox"
	pg "zoikonex/dunning-collections-disputes/internal/repository/postgres"
)

type Usecase interface {
	Open(ctx context.Context, tenantID, brandID, invoiceID, customerID, dunningCaseID, reason, description, currencyCode, correlationID, causationID, createdBy string, disputedAmount int64) (*dispute.Dispute, error)
	Get(ctx context.Context, tenantID, id string) (*dispute.Dispute, error)
	List(ctx context.Context, tenantID, status, invoiceID string, limit, offset int) ([]dispute.Dispute, error)
	Investigate(ctx context.Context, tenantID, id, assignedTo, updatedBy string) error
	ResolveInFavour(ctx context.Context, tenantID, id, notes, evidenceID, updatedBy string) error
	ResolveAgainst(ctx context.Context, tenantID, id, notes, updatedBy string) error
	PartiallyAdjust(ctx context.Context, tenantID, id string, adjustedAmount int64, notes, updatedBy string) error
	WriteOff(ctx context.Context, tenantID, id, notes, updatedBy string) error
	Close(ctx context.Context, tenantID, id, updatedBy string) error
}

type disputeUsecase struct {
	repo      dispute.Repository
	outbox    outbox.Repository
	txManager pg.TxManager
}

func New(repo dispute.Repository, outboxRepo outbox.Repository, tx pg.TxManager) Usecase {
	return &disputeUsecase{repo: repo, outbox: outboxRepo, txManager: tx}
}

func (u *disputeUsecase) outboxMsg(d *dispute.Dispute, event *dispute.DisputeEvent) *outbox.Message {
	payload, _ := json.Marshal(event)
	return &outbox.Message{
		AggregateType: "Dispute",
		AggregateID:   d.ID,
		EventType:     event.EventType,
		PayloadJSON:   string(payload),
		Status:        "PENDING",
		SchemaVersion: "v1",
		TenantID:      d.TenantID,
		BrandID:       d.BrandID,
	}
}

func (u *disputeUsecase) Open(ctx context.Context, tenantID, brandID, invoiceID, customerID, dunningCaseID, reason, description, currencyCode, correlationID, causationID, createdBy string, disputedAmount int64) (*dispute.Dispute, error) {
	var created *dispute.Dispute
	err := u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		d, event, err := dispute.Open(tenantID, brandID, invoiceID, customerID, dunningCaseID, reason, description, currencyCode, correlationID, causationID, createdBy, disputedAmount)
		if err != nil {
			return err
		}
		if err := u.repo.Create(ctx, d); err != nil {
			return err
		}
		event.DisputeID = d.ID
		if err := u.outbox.Create(ctx, u.outboxMsg(d, event)); err != nil {
			return err
		}
		created = d
		return nil
	})
	return created, err
}

func (u *disputeUsecase) Get(ctx context.Context, tenantID, id string) (*dispute.Dispute, error) {
	return u.repo.GetByID(ctx, tenantID, id)
}

func (u *disputeUsecase) List(ctx context.Context, tenantID, status, invoiceID string, limit, offset int) ([]dispute.Dispute, error) {
	return u.repo.List(ctx, tenantID, status, invoiceID, limit, offset)
}

func (u *disputeUsecase) mutate(ctx context.Context, tenantID, id string, fn func(*dispute.Dispute) (*dispute.DisputeEvent, error)) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		d, err := u.repo.GetByID(ctx, tenantID, id)
		if err != nil {
			return err
		}
		if d == nil {
			return dispute.ErrDisputeNotFound
		}
		event, err := fn(d)
		if err != nil {
			return err
		}
		if err := u.repo.Update(ctx, d); err != nil {
			return err
		}
		return u.outbox.Create(ctx, u.outboxMsg(d, event))
	})
}

func (u *disputeUsecase) Investigate(ctx context.Context, tenantID, id, assignedTo, updatedBy string) error {
	return u.mutate(ctx, tenantID, id, func(d *dispute.Dispute) (*dispute.DisputeEvent, error) {
		return d.Investigate(assignedTo, updatedBy)
	})
}

func (u *disputeUsecase) ResolveInFavour(ctx context.Context, tenantID, id, notes, evidenceID, updatedBy string) error {
	return u.mutate(ctx, tenantID, id, func(d *dispute.Dispute) (*dispute.DisputeEvent, error) {
		return d.ResolveInFavour(notes, evidenceID, updatedBy)
	})
}

func (u *disputeUsecase) ResolveAgainst(ctx context.Context, tenantID, id, notes, updatedBy string) error {
	return u.mutate(ctx, tenantID, id, func(d *dispute.Dispute) (*dispute.DisputeEvent, error) {
		return d.ResolveAgainst(notes, updatedBy)
	})
}

func (u *disputeUsecase) PartiallyAdjust(ctx context.Context, tenantID, id string, adjustedAmount int64, notes, updatedBy string) error {
	return u.mutate(ctx, tenantID, id, func(d *dispute.Dispute) (*dispute.DisputeEvent, error) {
		return d.PartiallyAdjust(adjustedAmount, notes, updatedBy)
	})
}

func (u *disputeUsecase) WriteOff(ctx context.Context, tenantID, id, notes, updatedBy string) error {
	return u.mutate(ctx, tenantID, id, func(d *dispute.Dispute) (*dispute.DisputeEvent, error) {
		return d.WriteOff(notes, updatedBy)
	})
}

func (u *disputeUsecase) Close(ctx context.Context, tenantID, id, updatedBy string) error {
	return u.mutate(ctx, tenantID, id, func(d *dispute.Dispute) (*dispute.DisputeEvent, error) {
		return d.Close(updatedBy)
	})
}
