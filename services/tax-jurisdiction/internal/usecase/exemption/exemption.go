package exemption

import (
	"context"
	"crypto/rand"
	"fmt"
	"time"

	domain "zoikonex/tax-jurisdiction/internal/domain/exemption"
	"zoikonex/tax-jurisdiction/internal/domain/outbox"
	pgstore "zoikonex/tax-jurisdiction/internal/repository/postgres"
)

type ExemptionUsecase interface {
	CreateExemption(ctx context.Context, tenantID, brandID, customerID, jurisdictionCode, taxCategory, certificateRef, reason, createdBy string, validTo *time.Time) (*domain.Exemption, error)
	RevokeExemption(ctx context.Context, tenantID, exemptionID, updatedBy string) error
	GetExemption(ctx context.Context, tenantID, exemptionID string) (*domain.Exemption, error)
	ListExemptions(ctx context.Context, tenantID, customerID, status string, limit int, cursor string) ([]domain.Exemption, error)
}

type exemptionUsecase struct {
	repo       domain.ExemptionRepository
	outboxRepo outbox.Repository
	txManager  pgstore.TxManager
}

func NewExemptionUsecase(repo domain.ExemptionRepository, outboxRepo outbox.Repository, txManager pgstore.TxManager) ExemptionUsecase {
	return &exemptionUsecase{repo: repo, outboxRepo: outboxRepo, txManager: txManager}
}

func (uc *exemptionUsecase) CreateExemption(ctx context.Context, tenantID, brandID, customerID, jurisdictionCode, taxCategory, certificateRef, reason, createdBy string, validTo *time.Time) (*domain.Exemption, error) {
	e := &domain.Exemption{}
	if err := e.Create(generateUUID(), tenantID, brandID, customerID, jurisdictionCode, taxCategory, certificateRef, reason, createdBy, validTo); err != nil {
		return nil, err
	}
	if err := uc.repo.Create(ctx, e); err != nil {
		return nil, err
	}
	return e, nil
}

func (uc *exemptionUsecase) RevokeExemption(ctx context.Context, tenantID, exemptionID, updatedBy string) error {
	return uc.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		e, err := uc.repo.GetByID(txCtx, tenantID, exemptionID)
		if err != nil {
			return err
		}
		if e == nil {
			return domain.ErrNotFound
		}
		if err := e.Revoke(updatedBy); err != nil {
			return err
		}
		if err := uc.repo.Update(txCtx, e); err != nil {
			return err
		}
		event := map[string]any{
			"exemption_id":      e.ID,
			"customer_id":       e.CustomerID,
			"jurisdiction_code": e.JurisdictionCode,
			"event_type":        "TaxExemptionRevoked",
		}
		envelopeJSON, err := pgstore.WrapEvent("tax.exemption.revoked.v1", tenantID, "", event)
		if err != nil {
			return err
		}
		ob := &outbox.Outbox{AggregateType: "tax_exemption", AggregateID: e.ID, EventType: "tax.exemption.revoked.v1", PayloadJSON: envelopeJSON}
		return uc.outboxRepo.Create(txCtx, ob)
	})
}

func (uc *exemptionUsecase) GetExemption(ctx context.Context, tenantID, exemptionID string) (*domain.Exemption, error) {
	e, err := uc.repo.GetByID(ctx, tenantID, exemptionID)
	if err != nil {
		return nil, err
	}
	if e == nil {
		return nil, domain.ErrNotFound
	}
	return e, nil
}

func (uc *exemptionUsecase) ListExemptions(ctx context.Context, tenantID, customerID, status string, limit int, cursor string) ([]domain.Exemption, error) {
	return uc.repo.ListByTenant(ctx, tenantID, customerID, status, limit, cursor)
}

func generateUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}
