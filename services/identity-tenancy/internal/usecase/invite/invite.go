// Package invite implements the user-invitation lifecycle: an admin issues an
// invite (persisted with only a hashed token), the invitee follows the emailed
// link and sets their own password, which consumes the invite and provisions
// the user. Email delivery is a delivery-layer concern; this usecase returns
// the raw token to the caller exactly once at creation time.
package invite

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"zoikonex/identity-tenancy/internal/domain/audit"
	"zoikonex/identity-tenancy/internal/domain/invite"
	"zoikonex/identity-tenancy/internal/repository/postgres"
)

var (
	// ErrInvalidToken means no pending invite matches the supplied token.
	ErrInvalidToken = errors.New("invite token is invalid or already used")
	// ErrExpired means the invite matched but is past its expiry.
	ErrExpired = errors.New("invite token has expired")
)

type InviteUsecase interface {
	// CreateInvite persists a pending invite and returns the raw token (shown
	// to the caller once, never stored) alongside the stored record.
	CreateInvite(ctx context.Context, tenantID, brandID, email, fullName, invitedBy string, ttl time.Duration) (rawToken string, inv *invite.Invite, err error)
	// ValidateToken returns the pending, unexpired invite for a raw token.
	// Expired matches are marked Expired and returned as ErrExpired.
	ValidateToken(ctx context.Context, rawToken string) (*invite.Invite, error)
	// MarkAccepted transitions an invite to Accepted after the user is created.
	MarkAccepted(ctx context.Context, inv *invite.Invite) error
	// PendingByEmail reports an existing pending invite for an email, if any.
	PendingByEmail(ctx context.Context, tenantID, email string) (*invite.Invite, error)
}

type inviteUsecase struct {
	repo       invite.InviteRepository
	outboxRepo audit.OutboxRepository
	txManager  postgres.TxManager
}

func NewInviteUsecase(repo invite.InviteRepository, outboxRepo audit.OutboxRepository, txManager postgres.TxManager) InviteUsecase {
	return &inviteUsecase{repo: repo, outboxRepo: outboxRepo, txManager: txManager}
}

func (u *inviteUsecase) CreateInvite(ctx context.Context, tenantID, brandID, email, fullName, invitedBy string, ttl time.Duration) (string, *invite.Invite, error) {
	rawToken, err := generateToken()
	if err != nil {
		return "", nil, err
	}

	inv := &invite.Invite{
		TenantID:  tenantID,
		BrandID:   brandID,
		Email:     email,
		FullName:  fullName,
		TokenHash: hashToken(rawToken),
		Status:    invite.StatusPending,
		InvitedBy: invitedBy,
		ExpiresAt: time.Now().UTC().Add(ttl),
		Version:   1,
	}

	err = u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		if err := u.repo.Create(ctx, inv); err != nil {
			return err
		}
		return u.emit(ctx, "identity.user.invited.v1", inv)
	})
	if err != nil {
		return "", nil, err
	}
	return rawToken, inv, nil
}

func (u *inviteUsecase) ValidateToken(ctx context.Context, rawToken string) (*invite.Invite, error) {
	inv, err := u.repo.GetByTokenHash(ctx, hashToken(rawToken))
	if err != nil {
		return nil, err
	}
	if inv == nil || inv.Status != invite.StatusPending {
		return nil, ErrInvalidToken
	}
	if time.Now().UTC().After(inv.ExpiresAt) {
		inv.Status = invite.StatusExpired
		_ = u.repo.Update(ctx, inv) // best-effort; validity is already decided
		return nil, ErrExpired
	}
	return inv, nil
}

func (u *inviteUsecase) MarkAccepted(ctx context.Context, inv *invite.Invite) error {
	now := time.Now().UTC()
	inv.Status = invite.StatusAccepted
	inv.AcceptedAt = &now
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		if err := u.repo.Update(ctx, inv); err != nil {
			return err
		}
		return u.emit(ctx, "identity.user.invite_accepted.v1", inv)
	})
}

func (u *inviteUsecase) PendingByEmail(ctx context.Context, tenantID, email string) (*invite.Invite, error) {
	return u.repo.GetPendingByEmail(ctx, tenantID, email)
}

func (u *inviteUsecase) emit(ctx context.Context, eventType string, inv *invite.Invite) error {
	payload, err := json.Marshal(map[string]any{
		"invite_id": inv.ID,
		"tenant_id": inv.TenantID,
		"brand_id":  inv.BrandID,
		"email":     inv.Email,
		"status":    inv.Status,
	})
	if err != nil {
		return err
	}
	return u.outboxRepo.Create(ctx, &audit.Outbox{
		AggregateType: "UserInvite",
		AggregateID:   inv.ID,
		EventType:     eventType,
		PayloadJSON:   string(payload),
		Status:        "PENDING",
	})
}

// generateToken returns a 256-bit URL-safe random token as 64 hex chars.
func generateToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func hashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}
