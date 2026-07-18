package invite

import (
	"context"
	"time"
)

// Invite is a pending invitation for a person to become a user of a tenant.
// The raw token is never stored — only its SHA-256 hex hash — so a database
// leak cannot be replayed into account takeovers.
type Invite struct {
	ID         string     `json:"id"`
	TenantID   string     `json:"tenant_id"`
	BrandID    string     `json:"brand_id"`
	Email      string     `json:"email"`
	FullName   string     `json:"full_name"`
	TokenHash  string     `json:"-"`
	Status     string     `json:"status"` // Pending | Accepted | Revoked | Expired
	InvitedBy  string     `json:"invited_by"`
	ExpiresAt  time.Time  `json:"expires_at"`
	AcceptedAt *time.Time `json:"accepted_at,omitempty"`
	Version    int        `json:"version"`
	CreatedAt  time.Time  `json:"created_at"`
}

// Invite lifecycle statuses.
const (
	StatusPending  = "Pending"
	StatusAccepted = "Accepted"
	StatusRevoked  = "Revoked"
	StatusExpired  = "Expired"
)

type InviteRepository interface {
	Create(ctx context.Context, inv *Invite) error
	GetByTokenHash(ctx context.Context, tokenHash string) (*Invite, error)
	GetPendingByEmail(ctx context.Context, tenantID, email string) (*Invite, error)
	Update(ctx context.Context, inv *Invite) error
}
