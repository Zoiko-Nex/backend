package dlq

import (
	"context"
	"encoding/json"
	"errors"

	"zoikonex/integration-ecosystem/internal/domain/dlq"
	"zoikonex/integration-ecosystem/internal/domain/outbox"
	"zoikonex/integration-ecosystem/internal/repository/postgres"
)

// DLQUsecase orchestrates all Dead Letter Queue lifecycle operations.
type DLQUsecase interface {
	EnqueueRecord(ctx context.Context, req EnqueueRequest) error
	ReprocessRecord(ctx context.Context, id string) error
	WriteOffRecord(ctx context.Context, id string) error
	GetRecord(ctx context.Context, id string) (*dlq.DLQRecord, error)
	ListPending(ctx context.Context, tenantID string, limit int) ([]dlq.DLQRecord, error)
}

// EnqueueRequest carries the inputs for adding a failed event to the DLQ.
type EnqueueRequest struct {
	DLQID               string
	ConnectorID         string
	TenantID            string
	DataResidencyRegion string
	EventType           string
	PayloadJSON         string
	FailureReason       string
}

type dlqUsecase struct {
	repo       dlq.DLQRepository
	outboxRepo outbox.OutboxRepository
	txManager  postgres.TxManager
}

func NewDLQUsecase(
	repo dlq.DLQRepository,
	outboxRepo outbox.OutboxRepository,
	txManager postgres.TxManager,
) DLQUsecase {
	return &dlqUsecase{
		repo:       repo,
		outboxRepo: outboxRepo,
		txManager:  txManager,
	}
}

func (u *dlqUsecase) EnqueueRecord(ctx context.Context, req EnqueueRequest) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		r := &dlq.DLQRecord{}
		event, err := r.Enqueue(
			req.DLQID, req.ConnectorID, req.TenantID,
			req.DataResidencyRegion, req.EventType,
			req.PayloadJSON, req.FailureReason,
		)
		if err != nil {
			return err
		}

		if err := u.repo.Create(ctx, r); err != nil {
			return err
		}

		payload, err := json.Marshal(event)
		if err != nil {
			return err
		}

		return u.outboxRepo.Create(ctx, &outbox.Outbox{
			AggregateType: "DLQRecord",
			AggregateID:   r.DLQID,
			EventType:     event.EventType,
			PayloadJSON:   string(payload),
			Status:        "PENDING",
		})
	})
}

func (u *dlqUsecase) ReprocessRecord(ctx context.Context, id string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		r, err := u.repo.GetByID(ctx, id)
		if err != nil {
			return err
		}
		if r == nil {
			return errors.New("DLQ record not found")
		}

		event, err := r.Reprocess()
		if err != nil {
			return err
		}

		if err := u.repo.Update(ctx, r); err != nil {
			return err
		}

		payload, err := json.Marshal(event)
		if err != nil {
			return err
		}

		return u.outboxRepo.Create(ctx, &outbox.Outbox{
			AggregateType: "DLQRecord",
			AggregateID:   r.DLQID,
			EventType:     event.EventType,
			PayloadJSON:   string(payload),
			Status:        "PENDING",
		})
	})
}

func (u *dlqUsecase) WriteOffRecord(ctx context.Context, id string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		r, err := u.repo.GetByID(ctx, id)
		if err != nil {
			return err
		}
		if r == nil {
			return errors.New("DLQ record not found")
		}

		event, err := r.WriteOff()
		if err != nil {
			return err
		}

		if err := u.repo.Update(ctx, r); err != nil {
			return err
		}

		payload, err := json.Marshal(event)
		if err != nil {
			return err
		}

		return u.outboxRepo.Create(ctx, &outbox.Outbox{
			AggregateType: "DLQRecord",
			AggregateID:   r.DLQID,
			EventType:     event.EventType,
			PayloadJSON:   string(payload),
			Status:        "PENDING",
		})
	})
}

func (u *dlqUsecase) GetRecord(ctx context.Context, id string) (*dlq.DLQRecord, error) {
	return u.repo.GetByID(ctx, id)
}

func (u *dlqUsecase) ListPending(ctx context.Context, tenantID string, limit int) ([]dlq.DLQRecord, error) {
	return u.repo.ListPending(ctx, tenantID, limit)
}
