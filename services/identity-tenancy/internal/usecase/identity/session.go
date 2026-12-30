package identity

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"zoikonex/identity-tenancy/internal/domain/audit"
	"zoikonex/identity-tenancy/internal/domain/session"
	"zoikonex/identity-tenancy/internal/repository/postgres"
)

type SessionUsecase interface {
	CreateSession(ctx context.Context, id, userID, tokenHash, fingerprint string, signedInAt, expiresAt time.Time) (*session.Session, error)
	GetSession(ctx context.Context, id string) (*session.Session, error)
	RevokeSession(ctx context.Context, id string) error
	RevokeAllUserSessions(ctx context.Context, userID string) error
}

type sessionUsecase struct {
	sessionRepo session.SessionRepository
	outboxRepo  audit.OutboxRepository
	txManager   postgres.TxManager
}

func NewSessionUsecase(
	sessionRepo session.SessionRepository,
	outboxRepo audit.OutboxRepository,
	txManager postgres.TxManager,
) SessionUsecase {
	return &sessionUsecase{
		sessionRepo: sessionRepo,
		outboxRepo:  outboxRepo,
		txManager:   txManager,
	}
}

func (u *sessionUsecase) CreateSession(
	ctx context.Context,
	id, userID, tokenHash, fingerprint string,
	signedInAt, expiresAt time.Time,
) (*session.Session, error) {
	var s session.Session
	var event *session.SessionEvent

	// Start & validate session using domain rules
	event, err := s.Start(id, userID, tokenHash, fingerprint, expiresAt)
	if err != nil {
		return nil, err
	}

	s.SignedInAt = signedInAt

	// 1. Write to Redis Cache store (high speed)
	err = u.sessionRepo.Create(ctx, &s)
	if err != nil {
		return nil, err
	}

	// 2. Transactionally write the SessionStarted event to outbox
	err = u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		payload, err := json.Marshal(event)
		if err != nil {
			return err
		}

		outboxMsg := &audit.Outbox{
			AggregateType: "Session",
			AggregateID:   s.ID,
			EventType:     event.EventType,
			PayloadJSON:   string(payload),
			Status:        "PENDING",
		}

		return u.outboxRepo.Create(ctx, outboxMsg)
	})

	if err != nil {
		// The session is still active in Redis (step 1 succeeded), so we
		// don't fail the request over a lost audit event — but it must
		// actually be logged, not silently dropped, since this is otherwise
		// a SessionStarted evidence record disappearing with zero trace.
		slog.Error("failed to write SessionStarted outbox event", "session_id", s.ID, "user_id", userID, "error", err)
		return &s, nil
	}

	return &s, nil
}

func (u *sessionUsecase) GetSession(ctx context.Context, id string) (*session.Session, error) {
	s, err := u.sessionRepo.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if s == nil {
		return nil, nil
	}

	if s.CheckExpired() {
		// Evict expired session on get
		_ = u.sessionRepo.Delete(ctx, id)
		return nil, session.ErrSessionExpired
	}

	return s, nil
}

func (u *sessionUsecase) RevokeSession(ctx context.Context, id string) error {
	s, err := u.sessionRepo.GetByID(ctx, id)
	if err != nil {
		return err
	}
	if s == nil {
		return nil
	}

	// Evict from Redis Cache Store
	err = u.sessionRepo.Delete(ctx, id)
	if err != nil {
		return err
	}

	// Write SessionEnded event transactionally
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		event := &session.SessionEvent{
			SessionID: s.ID,
			UserID:    s.UserID,
			EventType: "SessionRevoked",
			Reason:    "explicit session revocation request",
			Timestamp: time.Now().UTC(),
		}

		payload, err := json.Marshal(event)
		if err != nil {
			return err
		}

		outboxMsg := &audit.Outbox{
			AggregateType: "Session",
			AggregateID:   s.ID,
			EventType:     event.EventType,
			PayloadJSON:   string(payload),
			Status:        "PENDING",
		}

		return u.outboxRepo.Create(ctx, outboxMsg)
	})
}

func (u *sessionUsecase) RevokeAllUserSessions(ctx context.Context, userID string) error {
	// Bulk evict from Redis cache
	err := u.sessionRepo.DeleteByUserID(ctx, userID)
	if err != nil {
		return err
	}

	// Write outbox event transactionally
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		event := &session.SessionEvent{
			UserID:    userID,
			EventType: "AllUserSessionsRevoked",
			Reason:    "global logout requested",
			Timestamp: time.Now().UTC(),
		}

		payload, err := json.Marshal(event)
		if err != nil {
			return err
		}

		outboxMsg := &audit.Outbox{
			AggregateType: "Session",
			AggregateID:   userID,
			EventType:     event.EventType,
			PayloadJSON:   string(payload),
			Status:        "PENDING",
		}

		return u.outboxRepo.Create(ctx, outboxMsg)
	})
}
