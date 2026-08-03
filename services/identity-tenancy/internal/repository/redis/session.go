package redis

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
	"zoikonex/identity-tenancy/internal/domain/session"
)

type sessionRepository struct {
	client *redis.Client
}

func NewSessionRepository(client *redis.Client) session.SessionRepository {
	return &sessionRepository{client: client}
}

func (r *sessionRepository) Create(ctx context.Context, s *session.Session) error {
	ttl := time.Until(s.ExpiresAt)
	if ttl <= 0 {
		return nil
	}

	payload, err := json.Marshal(s)
	if err != nil {
		return fmt.Errorf("failed to marshal session: %w", err)
	}

	// Use Redis pipelines for atomic multi-key insertion
	pipe := r.client.TxPipeline()

	// 1. Store main session data
	pipe.Set(ctx, fmt.Sprintf("session:data:%s", s.ID), payload, ttl)

	// 2. Store token lookup mapping
	pipe.Set(ctx, fmt.Sprintf("session:token:%s", s.RefreshTokenHash), s.ID, ttl)

	// 3. Add to user's set of active sessions
	userSetKey := fmt.Sprintf("session:user:%s", s.UserID)
	pipe.SAdd(ctx, userSetKey, s.ID)
	pipe.Expire(ctx, userSetKey, ttl) // Ensure the set itself cleans up eventually

	_, err = pipe.Exec(ctx)
	if err != nil {
		return fmt.Errorf("failed to save session in redis: %w", err)
	}

	return nil
}

func (r *sessionRepository) GetByID(ctx context.Context, id string) (*session.Session, error) {
	val, err := r.client.Get(ctx, fmt.Sprintf("session:data:%s", id)).Result()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to read session from redis: %w", err)
	}

	var s session.Session
	err = json.Unmarshal([]byte(val), &s)
	if err != nil {
		return nil, fmt.Errorf("failed to unmarshal session: %w", err)
	}

	return &s, nil
}

func (r *sessionRepository) GetByRefreshToken(ctx context.Context, hash string) (*session.Session, error) {
	sessionID, err := r.client.Get(ctx, fmt.Sprintf("session:token:%s", hash)).Result()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to read session token from redis: %w", err)
	}

	return r.GetByID(ctx, sessionID)
}

// ConsumeByRefreshToken atomically GETs-and-DELs the token->session-id lookup
// key (Redis GETDEL is a single atomic command), so at most one concurrent
// caller presenting the same refresh token hash ever gets the session back —
// closing the "delete after get" race a separate GetByRefreshToken+Delete
// pair would allow (two racing requests could both pass the GET before
// either DEL landed, both minting a fresh session from the same input token).
func (r *sessionRepository) ConsumeByRefreshToken(ctx context.Context, hash string) (*session.Session, error) {
	sessionID, err := r.client.GetDel(ctx, fmt.Sprintf("session:token:%s", hash)).Result()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to consume session token in redis: %w", err)
	}

	s, err := r.GetByID(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if s == nil {
		return nil, nil
	}

	// The token->id lookup key is already gone (GETDEL above); clean up the
	// remaining session-data + user-set entries so the old session can't
	// still be read/enumerated even though its refresh token no longer works.
	pipe := r.client.TxPipeline()
	pipe.Del(ctx, fmt.Sprintf("session:data:%s", s.ID))
	pipe.SRem(ctx, fmt.Sprintf("session:user:%s", s.UserID), s.ID)
	if _, err := pipe.Exec(ctx); err != nil {
		return nil, fmt.Errorf("failed to clean up consumed session in redis: %w", err)
	}

	return s, nil
}

func (r *sessionRepository) Delete(ctx context.Context, id string) error {
	s, err := r.GetByID(ctx, id)
	if err != nil {
		return err
	}
	if s == nil {
		return nil
	}

	pipe := r.client.TxPipeline()
	pipe.Del(ctx, fmt.Sprintf("session:data:%s", id))
	pipe.Del(ctx, fmt.Sprintf("session:token:%s", s.RefreshTokenHash))
	pipe.SRem(ctx, fmt.Sprintf("session:user:%s", s.UserID), id)

	_, err = pipe.Exec(ctx)
	if err != nil {
		return fmt.Errorf("failed to delete session in redis: %w", err)
	}

	return nil
}

func (r *sessionRepository) ListByUserID(ctx context.Context, userID string) ([]*session.Session, error) {
	sessionIDs, err := r.client.SMembers(ctx, fmt.Sprintf("session:user:%s", userID)).Result()
	if err != nil {
		return nil, fmt.Errorf("failed to fetch user sessions: %w", err)
	}

	sessions := make([]*session.Session, 0, len(sessionIDs))
	for _, id := range sessionIDs {
		s, err := r.GetByID(ctx, id)
		if err != nil {
			return nil, err
		}
		if s == nil {
			continue // membership set entry outlived the (expired/evicted) session data key
		}
		sessions = append(sessions, s)
	}

	return sessions, nil
}

func (r *sessionRepository) DeleteByUserID(ctx context.Context, userID string) error {
	userSetKey := fmt.Sprintf("session:user:%s", userID)

	sessionIDs, err := r.client.SMembers(ctx, userSetKey).Result()
	if err != nil {
		return fmt.Errorf("failed to fetch user sessions: %w", err)
	}

	if len(sessionIDs) == 0 {
		return nil
	}

	pipe := r.client.TxPipeline()
	for _, sID := range sessionIDs {
		// Fetch tokens to evict lookup keys
		val, err := r.client.Get(ctx, fmt.Sprintf("session:data:%s", sID)).Result()
		if err == nil {
			var s session.Session
			if json.Unmarshal([]byte(val), &s) == nil {
				pipe.Del(ctx, fmt.Sprintf("session:token:%s", s.RefreshTokenHash))
			}
		}
		pipe.Del(ctx, fmt.Sprintf("session:data:%s", sID))
	}
	pipe.Del(ctx, userSetKey)

	_, err = pipe.Exec(ctx)
	if err != nil {
		return fmt.Errorf("failed to bulk delete sessions in redis: %w", err)
	}

	return nil
}
