package export

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"

	"zoikonex/reporting-regulatory/internal/domain/export"
	"zoikonex/reporting-regulatory/internal/domain/outbox"
	pgstore "zoikonex/reporting-regulatory/internal/repository/postgres"
)

type Usecase interface {
	CreateExport(ctx context.Context, req CreateExportRequest) (*export.RegulatoryExport, error)
	GetExport(ctx context.Context, tenantID, exportID string) (*export.RegulatoryExport, error)
	ListExports(ctx context.Context, tenantID, exportType, status, region string, limit, offset int) ([]*export.RegulatoryExport, error)
	MarkReady(ctx context.Context, tenantID, exportID, storageRef, evidenceID, policyVersionID string) (*export.RegulatoryExport, error)
	Submit(ctx context.Context, tenantID, exportID, submittedBy, filingReference string) (*export.RegulatoryExport, error)
	Acknowledge(ctx context.Context, tenantID, exportID string) (*export.RegulatoryExport, error)
	Fail(ctx context.Context, tenantID, exportID string) (*export.RegulatoryExport, error)
}

type CreateExportRequest struct {
	TenantID            string
	BrandID             string
	DataResidencyRegion string
	JurisdictionCode    string
	ExportType          string
	ReportPeriod        string
	CorrelationID       string
	SourceIDs           json.RawMessage
}

type exportUsecase struct {
	repo       export.Repository
	outboxRepo outbox.Repository
	txManager  pgstore.TxManager
}

func NewExportUsecase(repo export.Repository, outboxRepo outbox.Repository, txManager pgstore.TxManager) Usecase {
	return &exportUsecase{repo: repo, outboxRepo: outboxRepo, txManager: txManager}
}

// NewID returns a new export id.
func NewID() string { return newID() }

func newID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func (u *exportUsecase) CreateExport(ctx context.Context, req CreateExportRequest) (*export.RegulatoryExport, error) {
	e := &export.RegulatoryExport{}
	ev, err := e.Create(
		newID(), req.TenantID, req.BrandID, req.DataResidencyRegion,
		req.JurisdictionCode, req.ExportType, req.ReportPeriod, req.CorrelationID, req.SourceIDs,
	)
	if err != nil {
		return nil, err
	}
	payload, _ := json.Marshal(e)
	if err := u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		if err := u.repo.Create(ctx, e); err != nil {
			return fmt.Errorf("create export: %w", err)
		}
		return u.outboxRepo.Create(ctx, outbox.OutboxEntry{
			AggregateType: "RegulatoryExport",
			AggregateID:   e.ExportID,
			EventType:     ev.EventType,
			Payload:       payload,
		})
	}); err != nil {
		return nil, err
	}
	return e, nil
}

func (u *exportUsecase) GetExport(ctx context.Context, tenantID, exportID string) (*export.RegulatoryExport, error) {
	return u.repo.GetByID(ctx, tenantID, exportID)
}

func (u *exportUsecase) ListExports(ctx context.Context, tenantID, exportType, status, region string, limit, offset int) ([]*export.RegulatoryExport, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	return u.repo.List(ctx, tenantID, exportType, status, region, limit, offset)
}

func (u *exportUsecase) MarkReady(ctx context.Context, tenantID, exportID, storageRef, evidenceID, policyVersionID string) (*export.RegulatoryExport, error) {
	e, err := u.repo.GetByID(ctx, tenantID, exportID)
	if err != nil {
		return nil, err
	}
	ev, err := e.MarkReady(storageRef, evidenceID, policyVersionID)
	if err != nil {
		return nil, err
	}
	return u.persist(ctx, e, ev)
}

func (u *exportUsecase) Submit(ctx context.Context, tenantID, exportID, submittedBy, filingReference string) (*export.RegulatoryExport, error) {
	e, err := u.repo.GetByID(ctx, tenantID, exportID)
	if err != nil {
		return nil, err
	}
	ev, err := e.Submit(submittedBy, filingReference)
	if err != nil {
		return nil, err
	}
	return u.persist(ctx, e, ev)
}

func (u *exportUsecase) Acknowledge(ctx context.Context, tenantID, exportID string) (*export.RegulatoryExport, error) {
	e, err := u.repo.GetByID(ctx, tenantID, exportID)
	if err != nil {
		return nil, err
	}
	ev, err := e.Acknowledge()
	if err != nil {
		return nil, err
	}
	return u.persist(ctx, e, ev)
}

func (u *exportUsecase) Fail(ctx context.Context, tenantID, exportID string) (*export.RegulatoryExport, error) {
	e, err := u.repo.GetByID(ctx, tenantID, exportID)
	if err != nil {
		return nil, err
	}
	ev, err := e.Fail()
	if err != nil {
		return nil, err
	}
	return u.persist(ctx, e, ev)
}

func (u *exportUsecase) persist(ctx context.Context, e *export.RegulatoryExport, ev *export.ExportEvent) (*export.RegulatoryExport, error) {
	payload, _ := json.Marshal(e)
	if err := u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		if err := u.repo.Update(ctx, e); err != nil {
			return fmt.Errorf("update export: %w", err)
		}
		return u.outboxRepo.Create(ctx, outbox.OutboxEntry{
			AggregateType: "RegulatoryExport",
			AggregateID:   e.ExportID,
			EventType:     ev.EventType,
			Payload:       payload,
		})
	}); err != nil {
		return nil, err
	}
	return e, nil
}
