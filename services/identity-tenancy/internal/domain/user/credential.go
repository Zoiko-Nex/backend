package user

import (
	"context"
	"time"
)

type PasswordHistory struct {
	ID              string    `json:"id"`
	AuthenticatorID string    `json:"authenticator_id"`
	PasswordHash    string    `json:"password_hash"`
	SetAt           time.Time `json:"set_at"`
}

type WebAuthnCredential struct {
	ID              string    `json:"id"`
	AuthenticatorID string    `json:"authenticator_id"`
	KeyID           string    `json:"key_id"`
	PublicKey       string    `json:"public_key"`
	Counter         int       `json:"counter"`
	CreatedAt       time.Time `json:"created_at"`
}

type Authenticator struct {
	ID                  string               `json:"id"`
	IdentityID          string               `json:"identity_id"`
	PasswordHash        string               `json:"password_hash"`
	MFASecret           string               `json:"mfa_secret"`
	FailureCount        int                  `json:"failure_count"`
	LockedUntil         *time.Time           `json:"locked_until"`
	CreatedAt           time.Time            `json:"created_at"`
	SessionsValidAfter  *time.Time           `json:"sessions_valid_after"`
	PasswordHistory     []PasswordHistory    `json:"password_history"`
	WebAuthnCredentials []WebAuthnCredential `json:"webauthn_credentials"`
}

type CredentialRepository interface {
	Create(ctx context.Context, auth *Authenticator) error
	GetByID(ctx context.Context, id string) (*Authenticator, error)
	GetByIdentityID(ctx context.Context, identityID string) (*Authenticator, error)
	Update(ctx context.Context, auth *Authenticator) error

	AddPasswordHistory(ctx context.Context, history *PasswordHistory) error
	GetPasswordHistory(ctx context.Context, authenticatorID string, limit int) ([]PasswordHistory, error)

	AddWebAuthn(ctx context.Context, cred *WebAuthnCredential) error
	GetWebAuthnByKeyID(ctx context.Context, authenticatorID, keyID string) (*WebAuthnCredential, error)
	UpdateWebAuthnCounter(ctx context.Context, id string, counter int) error
}
