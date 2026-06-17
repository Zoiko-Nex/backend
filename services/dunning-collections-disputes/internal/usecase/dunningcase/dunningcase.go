package dunningcase

import (
	"context"
	"encoding/json"

	"zoikonex/dunning-collections-disputes/internal/domain/dunningcase"
	"zoikonex/dunning-collections-disputes/internal/domain/outbox"
	pg "zoikonex/dunning-collections-disputes/internal/repository/postgres"
)

type Usecase interface {
	Open(ctx context.Context, tenantID, brandID, jurisdictionCode, invoiceID, customerID, accountID, currencyCode, correlationID, causationID, createdBy string, overdueAmount int64) (*dunningcase.DunningCase, error)
	Get(ctx context.Context, tenantID, id string) (*dunningcase.DunningCase, error)
	List(ctx context.Context, tenantID, status, invoiceID string, limit, offset int) ([]dunningcase.DunningCase, error)
	StartGracePeriod(ctx context.Context, tenantID, id, updatedBy string) error
	IssueWarning(ctx context.Context, tenantID, id, updatedBy string) error
	SendFinalNotice(ctx context.Context, tenantID, id, updatedBy string) error
	RestrictService(ctx context.Context, tenantID, id, updatedBy string) error
	SuspendService(ctx context.Context, tenantID, id, updatedBy string) error
	HandToCollections(ctx context.Context, tenantID, id, collectionsRef, updatedBy string) error
	Resolve(ctx context.Context, tenantID, id, reason, updatedBy string) error
	WriteOff(ctx context.Context, tenantID, id, journalID, updatedBy string) error
	RetryPayment(ctx context.Context, tenantID, id, updatedBy string) error
}

type dunningCaseUsecase struct {
	repo      dunningcase.Repository
	outbox    outbox.Repository
	txManager pg.TxManager
}

func New(repo dunningcase.Repository, outboxRepo outbox.Repository, tx pg.TxManager) Usecase {
	return &dunningCaseUsecase{repo: repo, outbox: outboxRepo, txManager: tx}
}

func (u *dunningCaseUsecase) outboxMsg(dc *dunningcase.DunningCase, event *dunningcase.CaseEvent) *outbox.Message {
	payload, _ := json.Marshal(event)
	return &outbox.Message{
		AggregateType: "DunningCase",
		AggregateID:   dc.ID,
		EventType:     event.EventType,
		PayloadJSON:   string(payload),
		Status:        "PENDING",
		SchemaVersion: "v1",
		TenantID:      dc.TenantID,
		BrandID:       dc.BrandID,
	}
}

func (u *dunningCaseUsecase) Open(ctx context.Context, tenantID, brandID, jurisdictionCode, invoiceID, customerID, accountID, currencyCode, correlationID, causationID, createdBy string, overdueAmount int64) (*dunningcase.DunningCase, error) {
	var created *dunningcase.DunningCase
	err := u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		dc, event, err := dunningcase.Open(tenantID, brandID, jurisdictionCode, invoiceID, customerID, accountID, currencyCode, correlationID, causationID, createdBy, overdueAmount)
		if err != nil {
			return err
		}
		if err := u.repo.Create(ctx, dc); err != nil {
			return err
		}
		event.CaseID = dc.ID
		if err := u.outbox.Create(ctx, u.outboxMsg(dc, event)); err != nil {
			return err
		}
		created = dc
		return nil
	})
	return created, err
}

func (u *dunningCaseUsecase) Get(ctx context.Context, tenantID, id string) (*dunningcase.DunningCase, error) {
	return u.repo.GetByID(ctx, tenantID, id)
}

func (u *dunningCaseUsecase) List(ctx context.Context, tenantID, status, invoiceID string, limit, offset int) ([]dunningcase.DunningCase, error) {
	return u.repo.List(ctx, tenantID, status, invoiceID, limit, offset)
}

func (u *dunningCaseUsecase) mutate(ctx context.Context, tenantID, id string, fn func(*dunningcase.DunningCase) (*dunningcase.CaseEvent, error)) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		dc, err := u.repo.GetByID(ctx, tenantID, id)
		if err != nil {
			return err
		}
		if dc == nil {
			return dunningcase.ErrCaseNotFound
		}
		event, err := fn(dc)
		if err != nil {
			return err
		}
		if err := u.repo.Update(ctx, dc); err != nil {
			return err
		}
		return u.outbox.Create(ctx, u.outboxMsg(dc, event))
	})
}

func (u *dunningCaseUsecase) StartGracePeriod(ctx context.Context, tenantID, id, updatedBy string) error {
	return u.mutate(ctx, tenantID, id, func(dc *dunningcase.DunningCase) (*dunningcase.CaseEvent, error) {
		return dc.StartGracePeriod(updatedBy)
	})
}

func (u *dunningCaseUsecase) IssueWarning(ctx context.Context, tenantID, id, updatedBy string) error {
	return u.mutate(ctx, tenantID, id, func(dc *dunningcase.DunningCase) (*dunningcase.CaseEvent, error) {
		return dc.IssueWarning(updatedBy)
	})
}

func (u *dunningCaseUsecase) SendFinalNotice(ctx context.Context, tenantID, id, updatedBy string) error {
	return u.mutate(ctx, tenantID, id, func(dc *dunningcase.DunningCase) (*dunningcase.CaseEvent, error) {
		return dc.SendFinalNotice(updatedBy)
	})
}

func (u *dunningCaseUsecase) RestrictService(ctx context.Context, tenantID, id, updatedBy string) error {
	return u.mutate(ctx, tenantID, id, func(dc *dunningcase.DunningCase) (*dunningcase.CaseEvent, error) {
		return dc.RestrictService(updatedBy)
	})
}

func (u *dunningCaseUsecase) SuspendService(ctx context.Context, tenantID, id, updatedBy string) error {
	return u.mutate(ctx, tenantID, id, func(dc *dunningcase.DunningCase) (*dunningcase.CaseEvent, error) {
		return dc.SuspendService(updatedBy)
	})
}

func (u *dunningCaseUsecase) HandToCollections(ctx context.Context, tenantID, id, collectionsRef, updatedBy string) error {
	return u.mutate(ctx, tenantID, id, func(dc *dunningcase.DunningCase) (*dunningcase.CaseEvent, error) {
		return dc.HandToCollections(collectionsRef, updatedBy)
	})
}

func (u *dunningCaseUsecase) Resolve(ctx context.Context, tenantID, id, reason, updatedBy string) error {
	return u.mutate(ctx, tenantID, id, func(dc *dunningcase.DunningCase) (*dunningcase.CaseEvent, error) {
		return dc.Resolve(reason, updatedBy)
	})
}

func (u *dunningCaseUsecase) WriteOff(ctx context.Context, tenantID, id, journalID, updatedBy string) error {
	return u.mutate(ctx, tenantID, id, func(dc *dunningcase.DunningCase) (*dunningcase.CaseEvent, error) {
		return dc.WriteOff(journalID, updatedBy)
	})
}

func (u *dunningCaseUsecase) RetryPayment(ctx context.Context, tenantID, id, updatedBy string) error {
	return u.mutate(ctx, tenantID, id, func(dc *dunningcase.DunningCase) (*dunningcase.CaseEvent, error) {
		return dc.RetryPayment(updatedBy)
	})
}
