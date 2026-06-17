package suspense

import (
	"context"

	"zoikonex/usage-ingestion-mediation/internal/domain/suspense"
	pgRepo "zoikonex/usage-ingestion-mediation/internal/repository/postgres"
)

type Usecase interface {
	Get(ctx context.Context, tenantID, id string) (*suspense.SuspenseEntry, error)
	List(ctx context.Context, tenantID, status string, limit, offset int) ([]suspense.SuspenseEntry, error)
	AssignForReview(ctx context.Context, tenantID, id, assignedTo string) error
	WriteOff(ctx context.Context, tenantID, id, notes string) error
}

type usecase struct {
	repo  suspense.Repository
	txMgr *pgRepo.TxManager
}

func New(repo suspense.Repository, txMgr *pgRepo.TxManager) Usecase {
	return &usecase{repo: repo, txMgr: txMgr}
}

func (u *usecase) Get(ctx context.Context, tenantID, id string) (*suspense.SuspenseEntry, error) {
	return u.repo.GetByID(ctx, tenantID, id)
}

func (u *usecase) List(ctx context.Context, tenantID, status string, limit, offset int) ([]suspense.SuspenseEntry, error) {
	return u.repo.List(ctx, tenantID, status, limit, offset)
}

func (u *usecase) AssignForReview(ctx context.Context, tenantID, id, assignedTo string) error {
	return u.txMgr.WithinTransaction(ctx, func(ctx context.Context) error {
		entry, err := u.repo.GetByID(ctx, tenantID, id)
		if err != nil {
			return err
		}
		if entry == nil {
			return suspense.ErrNotFound
		}
		if err := entry.AssignForReview(assignedTo); err != nil {
			return err
		}
		return u.repo.Update(ctx, entry)
	})
}

func (u *usecase) WriteOff(ctx context.Context, tenantID, id, notes string) error {
	return u.txMgr.WithinTransaction(ctx, func(ctx context.Context) error {
		entry, err := u.repo.GetByID(ctx, tenantID, id)
		if err != nil {
			return err
		}
		if entry == nil {
			return suspense.ErrNotFound
		}
		if err := entry.WriteOff(notes); err != nil {
			return err
		}
		return u.repo.Update(ctx, entry)
	})
}
