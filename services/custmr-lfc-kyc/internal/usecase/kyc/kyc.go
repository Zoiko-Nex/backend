package kyc

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	domkyc "zoikonex/custmr-lfc-kyc/internal/domain/kyc"
	domdoc "zoikonex/custmr-lfc-kyc/internal/domain/document"
	domlc "zoikonex/custmr-lfc-kyc/internal/domain/lifecycle"
	"zoikonex/custmr-lfc-kyc/internal/domain/outbox"
	"zoikonex/custmr-lfc-kyc/internal/repository/postgres"
)

type KYCUsecase interface {
	OpenCase(ctx context.Context, customerID, tenantID, brandID, verificationLevel, correlationID, traceID string) (*domkyc.KYCCase, error)
	GetCase(ctx context.Context, tenantID, caseID string) (*domkyc.KYCCase, error)
	GetCaseByCustomer(ctx context.Context, tenantID, customerID string) (*domkyc.KYCCase, error)
	ListCases(ctx context.Context, tenantID string, limit, offset int) ([]*domkyc.KYCCase, error)
	SubmitCase(ctx context.Context, tenantID, caseID, providerCaseRef, providerName string) (*domkyc.KYCCase, error)
	StartReview(ctx context.Context, tenantID, caseID string) (*domkyc.KYCCase, error)
	ApproveCase(ctx context.Context, tenantID, caseID, reviewedBy string, riskScore int, riskLevel string, expiresAt *time.Time) (*domkyc.KYCCase, error)
	RejectCase(ctx context.Context, tenantID, caseID, reviewedBy, reason string) (*domkyc.KYCCase, error)
	ExpireCase(ctx context.Context, tenantID, caseID string) (*domkyc.KYCCase, error)

	UploadDocument(ctx context.Context, caseID, customerID, tenantID, docType, storageRef, mimeType string, sizeBytes int64, correlationID, traceID string) (*domdoc.KYCDocument, error)
	GetDocument(ctx context.Context, tenantID, documentID string) (*domdoc.KYCDocument, error)
	ListDocumentsByCase(ctx context.Context, tenantID, caseID string) ([]*domdoc.KYCDocument, error)
	ListDocumentsByCustomer(ctx context.Context, tenantID, customerID string, limit, offset int) ([]*domdoc.KYCDocument, error)
	VerifyDocument(ctx context.Context, tenantID, documentID string) (*domdoc.KYCDocument, error)
	RejectDocument(ctx context.Context, tenantID, documentID, reason string) (*domdoc.KYCDocument, error)

	ListLifecycleEvents(ctx context.Context, tenantID, customerID string, limit, offset int) ([]*domlc.LifecycleEvent, error)
}

type kycUsecase struct {
	kycRepo    domkyc.KYCRepository
	docRepo    domdoc.DocumentRepository
	lcRepo     domlc.LifecycleRepository
	outboxRepo outbox.OutboxRepository
	txMgr      postgres.TxManager
}

func NewKYCUsecase(
	kycRepo domkyc.KYCRepository,
	docRepo domdoc.DocumentRepository,
	lcRepo domlc.LifecycleRepository,
	outboxRepo outbox.OutboxRepository,
	txMgr postgres.TxManager,
) KYCUsecase {
	return &kycUsecase{
		kycRepo:    kycRepo,
		docRepo:    docRepo,
		lcRepo:     lcRepo,
		outboxRepo: outboxRepo,
		txMgr:      txMgr,
	}
}

func (u *kycUsecase) OpenCase(ctx context.Context, customerID, tenantID, brandID, verificationLevel, correlationID, traceID string) (*domkyc.KYCCase, error) {
	var c domkyc.KYCCase
	err := u.txMgr.WithinTransaction(ctx, func(ctx context.Context) error {
		evt, err := c.Open("", customerID, tenantID, brandID, verificationLevel, correlationID, traceID)
		if err != nil {
			return err
		}
		if err := u.kycRepo.Create(ctx, &c); err != nil {
			return err
		}
		payload, _ := json.Marshal(evt)
		return u.outboxRepo.Create(ctx, &outbox.Outbox{
			AggregateType: "KYCCase",
			AggregateID:   c.CaseID,
			EventType:     evt.EventType,
			PayloadJSON:   string(payload),
		})
	})
	if err != nil {
		slog.Error("OpenCase failed", "error", err, "customer_id", customerID, "tenant_id", tenantID)
		return nil, err
	}
	return &c, nil
}

func (u *kycUsecase) GetCase(ctx context.Context, tenantID, caseID string) (*domkyc.KYCCase, error) {
	return u.kycRepo.GetByID(ctx, tenantID, caseID)
}

func (u *kycUsecase) GetCaseByCustomer(ctx context.Context, tenantID, customerID string) (*domkyc.KYCCase, error) {
	return u.kycRepo.GetByCustomerID(ctx, tenantID, customerID)
}

func (u *kycUsecase) ListCases(ctx context.Context, tenantID string, limit, offset int) ([]*domkyc.KYCCase, error) {
	return u.kycRepo.List(ctx, tenantID, limit, offset)
}

func (u *kycUsecase) SubmitCase(ctx context.Context, tenantID, caseID, providerCaseRef, providerName string) (*domkyc.KYCCase, error) {
	c, err := u.kycRepo.GetByID(ctx, tenantID, caseID)
	if err != nil {
		return nil, err
	}
	if c == nil {
		return nil, domkyc.ErrCaseNotFound
	}
	err = u.txMgr.WithinTransaction(ctx, func(ctx context.Context) error {
		evt, err := c.Submit(providerCaseRef, providerName)
		if err != nil {
			return err
		}
		if err := u.kycRepo.Update(ctx, c); err != nil {
			return err
		}
		payload, _ := json.Marshal(evt)
		return u.outboxRepo.Create(ctx, &outbox.Outbox{
			AggregateType: "KYCCase",
			AggregateID:   c.CaseID,
			EventType:     evt.EventType,
			PayloadJSON:   string(payload),
		})
	})
	return c, err
}

func (u *kycUsecase) StartReview(ctx context.Context, tenantID, caseID string) (*domkyc.KYCCase, error) {
	c, err := u.kycRepo.GetByID(ctx, tenantID, caseID)
	if err != nil {
		return nil, err
	}
	if c == nil {
		return nil, domkyc.ErrCaseNotFound
	}
	err = u.txMgr.WithinTransaction(ctx, func(ctx context.Context) error {
		evt, err := c.StartReview()
		if err != nil {
			return err
		}
		if err := u.kycRepo.Update(ctx, c); err != nil {
			return err
		}
		payload, _ := json.Marshal(evt)
		return u.outboxRepo.Create(ctx, &outbox.Outbox{
			AggregateType: "KYCCase",
			AggregateID:   c.CaseID,
			EventType:     evt.EventType,
			PayloadJSON:   string(payload),
		})
	})
	return c, err
}

func (u *kycUsecase) ApproveCase(ctx context.Context, tenantID, caseID, reviewedBy string, riskScore int, riskLevel string, expiresAt *time.Time) (*domkyc.KYCCase, error) {
	c, err := u.kycRepo.GetByID(ctx, tenantID, caseID)
	if err != nil {
		return nil, err
	}
	if c == nil {
		return nil, domkyc.ErrCaseNotFound
	}
	err = u.txMgr.WithinTransaction(ctx, func(ctx context.Context) error {
		evt, err := c.Approve(reviewedBy, riskScore, riskLevel, expiresAt)
		if err != nil {
			return err
		}
		if err := u.kycRepo.Update(ctx, c); err != nil {
			return err
		}
		if err := u.lcRepo.Create(ctx, &domlc.LifecycleEvent{
			CustomerID: c.CustomerID, TenantID: c.TenantID, BrandID: c.BrandID,
			EventType: domlc.EventKYCApproved,
			ToStatus:  "ACTIVE",
			Actor:     reviewedBy,
			OccurredAt: c.UpdatedAt,
		}); err != nil {
			return err
		}
		payload, _ := json.Marshal(evt)
		return u.outboxRepo.Create(ctx, &outbox.Outbox{
			AggregateType: "KYCCase",
			AggregateID:   c.CaseID,
			EventType:     evt.EventType,
			PayloadJSON:   string(payload),
		})
	})
	return c, err
}

func (u *kycUsecase) RejectCase(ctx context.Context, tenantID, caseID, reviewedBy, reason string) (*domkyc.KYCCase, error) {
	c, err := u.kycRepo.GetByID(ctx, tenantID, caseID)
	if err != nil {
		return nil, err
	}
	if c == nil {
		return nil, domkyc.ErrCaseNotFound
	}
	err = u.txMgr.WithinTransaction(ctx, func(ctx context.Context) error {
		evt, err := c.Reject(reviewedBy, reason)
		if err != nil {
			return err
		}
		if err := u.kycRepo.Update(ctx, c); err != nil {
			return err
		}
		if err := u.lcRepo.Create(ctx, &domlc.LifecycleEvent{
			CustomerID: c.CustomerID, TenantID: c.TenantID, BrandID: c.BrandID,
			EventType: domlc.EventKYCRejected,
			Actor:     reviewedBy, Reason: reason,
			OccurredAt: c.UpdatedAt,
		}); err != nil {
			return err
		}
		payload, _ := json.Marshal(evt)
		return u.outboxRepo.Create(ctx, &outbox.Outbox{
			AggregateType: "KYCCase",
			AggregateID:   c.CaseID,
			EventType:     evt.EventType,
			PayloadJSON:   string(payload),
		})
	})
	return c, err
}

func (u *kycUsecase) ExpireCase(ctx context.Context, tenantID, caseID string) (*domkyc.KYCCase, error) {
	c, err := u.kycRepo.GetByID(ctx, tenantID, caseID)
	if err != nil {
		return nil, err
	}
	if c == nil {
		return nil, domkyc.ErrCaseNotFound
	}
	err = u.txMgr.WithinTransaction(ctx, func(ctx context.Context) error {
		evt, err := c.Expire()
		if err != nil {
			return err
		}
		if err := u.kycRepo.Update(ctx, c); err != nil {
			return err
		}
		payload, _ := json.Marshal(evt)
		return u.outboxRepo.Create(ctx, &outbox.Outbox{
			AggregateType: "KYCCase",
			AggregateID:   c.CaseID,
			EventType:     evt.EventType,
			PayloadJSON:   string(payload),
		})
	})
	return c, err
}

func (u *kycUsecase) UploadDocument(ctx context.Context, caseID, customerID, tenantID, docType, storageRef, mimeType string, sizeBytes int64, correlationID, traceID string) (*domdoc.KYCDocument, error) {
	var d domdoc.KYCDocument
	err := u.txMgr.WithinTransaction(ctx, func(ctx context.Context) error {
		evt, err := d.Upload("", caseID, customerID, tenantID, docType, storageRef, mimeType, sizeBytes, correlationID, traceID)
		if err != nil {
			return err
		}
		if err := u.docRepo.Create(ctx, &d); err != nil {
			return err
		}
		payload, _ := json.Marshal(evt)
		return u.outboxRepo.Create(ctx, &outbox.Outbox{
			AggregateType: "KYCDocument",
			AggregateID:   d.DocumentID,
			EventType:     evt.EventType,
			PayloadJSON:   string(payload),
		})
	})
	if err != nil {
		return nil, err
	}
	return &d, nil
}

func (u *kycUsecase) GetDocument(ctx context.Context, tenantID, documentID string) (*domdoc.KYCDocument, error) {
	return u.docRepo.GetByID(ctx, tenantID, documentID)
}

func (u *kycUsecase) ListDocumentsByCase(ctx context.Context, tenantID, caseID string) ([]*domdoc.KYCDocument, error) {
	return u.docRepo.ListByCaseID(ctx, tenantID, caseID)
}

func (u *kycUsecase) ListDocumentsByCustomer(ctx context.Context, tenantID, customerID string, limit, offset int) ([]*domdoc.KYCDocument, error) {
	return u.docRepo.ListByCustomerID(ctx, tenantID, customerID, limit, offset)
}

func (u *kycUsecase) VerifyDocument(ctx context.Context, tenantID, documentID string) (*domdoc.KYCDocument, error) {
	d, err := u.docRepo.GetByID(ctx, tenantID, documentID)
	if err != nil {
		return nil, err
	}
	if d == nil {
		return nil, domdoc.ErrDocumentNotFound
	}
	err = u.txMgr.WithinTransaction(ctx, func(ctx context.Context) error {
		evt, err := d.Verify()
		if err != nil {
			return err
		}
		if err := u.docRepo.Update(ctx, d); err != nil {
			return err
		}
		payload, _ := json.Marshal(evt)
		return u.outboxRepo.Create(ctx, &outbox.Outbox{
			AggregateType: "KYCDocument",
			AggregateID:   d.DocumentID,
			EventType:     evt.EventType,
			PayloadJSON:   string(payload),
		})
	})
	return d, err
}

func (u *kycUsecase) RejectDocument(ctx context.Context, tenantID, documentID, reason string) (*domdoc.KYCDocument, error) {
	d, err := u.docRepo.GetByID(ctx, tenantID, documentID)
	if err != nil {
		return nil, err
	}
	if d == nil {
		return nil, domdoc.ErrDocumentNotFound
	}
	err = u.txMgr.WithinTransaction(ctx, func(ctx context.Context) error {
		evt, err := d.Reject(reason)
		if err != nil {
			return err
		}
		if err := u.docRepo.Update(ctx, d); err != nil {
			return err
		}
		payload, _ := json.Marshal(evt)
		return u.outboxRepo.Create(ctx, &outbox.Outbox{
			AggregateType: "KYCDocument",
			AggregateID:   d.DocumentID,
			EventType:     evt.EventType,
			PayloadJSON:   string(payload),
		})
	})
	return d, err
}

func (u *kycUsecase) ListLifecycleEvents(ctx context.Context, tenantID, customerID string, limit, offset int) ([]*domlc.LifecycleEvent, error) {
	return u.lcRepo.ListByCustomerID(ctx, tenantID, customerID, limit, offset)
}
