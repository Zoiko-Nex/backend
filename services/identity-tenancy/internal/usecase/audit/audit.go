package audit

import (
	"context"
	"time"

	"zoikonex/identity-tenancy/internal/domain/audit"
)

type AuditUsecase interface {
	CreateAuditTrail(ctx context.Context, id, tenantID, eventType, actorID, actorType, ip, ua, payload string) (*audit.AuditTrail, error)
	ListAuditTrails(ctx context.Context, tenantID, actorID, eventType string, startTime, endTime time.Time, limit int, cursor string) ([]audit.AuditTrail, string, error)
	ProcessPendingOutbox(ctx context.Context, limit int, publishFn func(msg *audit.Outbox) error) error
}

type auditUsecase struct {
	repo       audit.AuditTrailRepository
	outboxRepo audit.OutboxRepository
}

func NewAuditUsecase(repo audit.AuditTrailRepository, outboxRepo audit.OutboxRepository) AuditUsecase {
	return &auditUsecase{
		repo:       repo,
		outboxRepo: outboxRepo,
	}
}

func (u *auditUsecase) CreateAuditTrail(
	ctx context.Context,
	id, tenantID, eventType, actorID, actorType, ip, ua, payload string,
) (*audit.AuditTrail, error) {
	// CreateChained serializes concurrent writers for this tenant so the
	// "read preceding signature, then append" hash-chain link can never fork
	// under concurrent requests (see its doc comment).
	return u.repo.CreateChained(ctx, tenantID, func(precedingSig string) (*audit.AuditTrail, error) {
		var a audit.AuditTrail
		if err := a.Append(id, tenantID, eventType, actorID, actorType, ip, ua, payload, precedingSig); err != nil {
			return nil, err
		}
		return &a, nil
	})
}

func (u *auditUsecase) ListAuditTrails(
	ctx context.Context,
	tenantID, actorID, eventType string,
	startTime, endTime time.Time,
	limit int,
	cursor string,
) ([]audit.AuditTrail, string, error) {
	logs, nextCursor, err := u.repo.List(ctx, tenantID, actorID, eventType, startTime, endTime, limit, cursor)
	if err != nil {
		return nil, "", err
	}

	// Rows come back newest-first (ORDER BY timestamp DESC), so each row's
	// true chain predecessor is the next entry in this slice. Tampering with
	// any one row's stored signature breaks verification for it and every
	// newer row that chained off it — that cascade is the hash chain doing
	// its job, not a bug. Fail closed: a broken chain must not be served as
	// if it were trustworthy audit evidence.
	for i := 0; i < len(logs)-1; i++ {
		if !logs[i].VerifySignature(logs[i+1].RowSignature) {
			return nil, "", audit.ErrInvalidSignature
		}
	}

	return logs, nextCursor, nil
}

func (u *auditUsecase) ProcessPendingOutbox(ctx context.Context, limit int, publishFn func(msg *audit.Outbox) error) error {
	msgs, err := u.outboxRepo.GetPending(ctx, limit)
	if err != nil {
		return err
	}

	for _, msg := range msgs {
		err := publishFn(&msg)
		if err != nil {
			// Stop and retry in the next cycle to preserve event order
			return err
		}

		err = u.outboxRepo.MarkProcessed(ctx, msg.ID)
		if err != nil {
			return err
		}
	}

	return nil
}
