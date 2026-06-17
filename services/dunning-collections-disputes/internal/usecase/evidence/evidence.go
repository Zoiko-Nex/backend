package evidence

import (
	"context"

	"zoikonex/dunning-collections-disputes/internal/domain/evidence"
	pg "zoikonex/dunning-collections-disputes/internal/repository/postgres"
)

type Usecase interface {
	Add(ctx context.Context, disputeID, tenantID, evidenceType, description, fileRef, addedBy string) (*evidence.EvidenceItem, error)
	List(ctx context.Context, tenantID, disputeID string) ([]evidence.EvidenceItem, error)
}

type evidenceUsecase struct {
	repo      evidence.Repository
	txManager pg.TxManager
}

func New(repo evidence.Repository, tx pg.TxManager) Usecase {
	return &evidenceUsecase{repo: repo, txManager: tx}
}

func (u *evidenceUsecase) Add(ctx context.Context, disputeID, tenantID, evidenceType, description, fileRef, addedBy string) (*evidence.EvidenceItem, error) {
	item, err := evidence.NewItem(disputeID, tenantID, evidenceType, description, fileRef, addedBy)
	if err != nil {
		return nil, err
	}
	if err := u.repo.Create(ctx, item); err != nil {
		return nil, err
	}
	return item, nil
}

func (u *evidenceUsecase) List(ctx context.Context, tenantID, disputeID string) ([]evidence.EvidenceItem, error) {
	return u.repo.ListByDisputeID(ctx, tenantID, disputeID)
}
