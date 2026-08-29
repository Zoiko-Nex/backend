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
	ReprocessRecord(ctx context.Context, id string, req ActionRequest) (*dlq.Action, error)
	RequestWriteOff(ctx context.Context, id string, req ActionRequest) (*dlq.Action, error)
	ApproveWriteOff(ctx context.Context, actionID string, approver string) (*dlq.Action, error)
	ListActions(ctx context.Context, dlqID string) ([]dlq.Action, error)
	GetRecord(ctx context.Context, id string) (*dlq.DLQRecord, error)
	ListPending(ctx context.Context, tenantID string, limit int) ([]dlq.DLQRecord, error)
}

// ActionRequest carries what INT-REL-005 requires an operator to supply before
// the platform will replay or abandon a message on their behalf.
type ActionRequest struct {
	Reason        string
	CaseReference string
	// Actor is the verified identity from the JWT, never a value the caller
	// supplies in the body.
	Actor         string
	CorrelationID string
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
	actionRepo dlq.ActionRepository
	outboxRepo outbox.OutboxRepository
	txManager  postgres.TxManager
}

func NewDLQUsecase(
	repo dlq.DLQRepository,
	actionRepo dlq.ActionRepository,
	outboxRepo outbox.OutboxRepository,
	txManager postgres.TxManager,
) DLQUsecase {
	return &dlqUsecase{
		repo:       repo,
		actionRepo: actionRepo,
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

// ReprocessRecord replays a failed message.
//
// INT-REL-005: authorized (the route carries a scope), reasoned, evidenced, and
// re-evaluating current policy before execution — GetByID is tenant-scoped, so a
// replay is refused outright if the record no longer belongs to the caller's
// tenant, rather than acting on a stale authorization.
//
// The action row and the state change share one transaction. A replay with no
// record of who asked for it, and a record of a replay that did not happen, are
// both worse than a failure.
func (u *dlqUsecase) ReprocessRecord(ctx context.Context, id string, req ActionRequest) (*dlq.Action, error) {
	if err := dlq.ValidateActionRequest(req.Reason, req.CaseReference, req.Actor); err != nil {
		return nil, err
	}

	var action dlq.Action
	err := u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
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

		action = dlq.Action{
			DLQID: r.DLQID, TenantID: r.TenantID,
			ActionType: dlq.ActionReplay, Reason: req.Reason,
			CaseReference: req.CaseReference, RequestedBy: req.Actor,
			Status: dlq.ActionExecuted, CorrelationID: req.CorrelationID,
		}
		action.ActionID, err = u.actionRepo.Record(ctx, action)
		if err != nil {
			return err
		}

		return u.emit(ctx, r.DLQID, event.EventType, actionEvidence(action, event))
	})
	if err != nil {
		return nil, err
	}
	return &action, nil
}

// RequestWriteOff opens a write-off for approval. It does not abandon anything.
//
// INT-REL-006: a write-off permanently gives up on a failed message, so it takes
// two identities. This used to be one unscoped POST with no body.
func (u *dlqUsecase) RequestWriteOff(ctx context.Context, id string, req ActionRequest) (*dlq.Action, error) {
	if err := dlq.ValidateActionRequest(req.Reason, req.CaseReference, req.Actor); err != nil {
		return nil, err
	}

	var action dlq.Action
	err := u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		r, err := u.repo.GetByID(ctx, id)
		if err != nil {
			return err
		}
		if r == nil {
			return errors.New("DLQ record not found")
		}

		action = dlq.Action{
			DLQID: r.DLQID, TenantID: r.TenantID,
			ActionType: dlq.ActionWriteOff, Reason: req.Reason,
			CaseReference: req.CaseReference, RequestedBy: req.Actor,
			Status: dlq.ActionPendingApproval, CorrelationID: req.CorrelationID,
		}
		action.ActionID, err = u.actionRepo.Record(ctx, action)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &action, nil
}

// ApproveWriteOff is the checker half. The record moves to WRITTEN_OFF only once
// a second identity has approved, and the maker-checker rule is a CHECK
// constraint on the table rather than a comparison here — so it holds even for a
// later code path that forgets to make it.
func (u *dlqUsecase) ApproveWriteOff(ctx context.Context, actionID, approver string) (*dlq.Action, error) {
	if approver == "" || approver == "unknown" {
		return nil, dlq.ErrActorUnknown
	}

	var action *dlq.Action
	err := u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		pending, err := u.actionRepo.Get(ctx, actionID)
		if err != nil {
			return err
		}
		if pending == nil || pending.Status != dlq.ActionPendingApproval ||
			pending.ActionType != dlq.ActionWriteOff {
			return dlq.ErrActionNotPending
		}

		r, err := u.repo.GetByID(ctx, pending.DLQID)
		if err != nil {
			return err
		}
		if r == nil {
			return errors.New("DLQ record not found")
		}

		// The approval is recorded first. If the constraint refuses a
		// self-approval, the record must not already have been written off.
		if err := u.actionRepo.Approve(ctx, actionID, approver); err != nil {
			return err
		}

		event, err := r.WriteOff()
		if err != nil {
			return err
		}
		if err := u.repo.Update(ctx, r); err != nil {
			return err
		}

		pending.ApprovedBy = approver
		pending.Status = dlq.ActionExecuted
		action = pending

		return u.emit(ctx, r.DLQID, event.EventType, actionEvidence(*pending, event))
	})
	if err != nil {
		return nil, err
	}
	return action, nil
}

// ListActions returns the governance history for one record.
func (u *dlqUsecase) ListActions(ctx context.Context, dlqID string) ([]dlq.Action, error) {
	return u.actionRepo.ListForRecord(ctx, dlqID)
}

// emit writes the evidence event in the same transaction as the state change.
func (u *dlqUsecase) emit(ctx context.Context, dlqID, eventType string, payload any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return u.outboxRepo.Create(ctx, &outbox.Outbox{
		AggregateType: "DLQRecord",
		AggregateID:   dlqID,
		EventType:     eventType,
		PayloadJSON:   string(body),
		Status:        "PENDING",
	})
}

// actionEvidence attaches the who and the why to the domain event, so the
// evidence record answers "who authorized this, under what case" rather than
// only "the status changed".
func actionEvidence(a dlq.Action, event any) map[string]any {
	return map[string]any{
		"event":          event,
		"action_id":      a.ActionID,
		"action_type":    a.ActionType,
		"reason":         a.Reason,
		"case_reference": a.CaseReference,
		"requested_by":   a.RequestedBy,
		"approved_by":    a.ApprovedBy,
		"correlation_id": a.CorrelationID,
	}
}

func (u *dlqUsecase) GetRecord(ctx context.Context, id string) (*dlq.DLQRecord, error) {
	return u.repo.GetByID(ctx, id)
}

func (u *dlqUsecase) ListPending(ctx context.Context, tenantID string, limit int) ([]dlq.DLQRecord, error) {
	return u.repo.ListPending(ctx, tenantID, limit)
}
