package user

import (
	"context"
	"time"
)

type User struct {
	ID           string    `json:"id"`
	TenantID     string    `json:"tenant_id"`
	BrandID      string    `json:"brand_id"`
	Email        string    `json:"email"`
	FullName     string    `json:"full_name"`
	Status       string    `json:"status"`
	CredentialID string    `json:"credential_id"`
	Version      int       `json:"version"`
	CreatedAt    time.Time `json:"created_at"`
}

type ServiceAccount struct {
	ID            string    `json:"id"`
	TenantID      string    `json:"tenant_id"`
	BrandID       string    `json:"brand_id"`
	TechnicalName string    `json:"technical_name"`
	Description   string    `json:"description"`
	Status        string    `json:"status"`
	Version       int       `json:"version"`
	CreatedAt     time.Time `json:"created_at"`
}

type APIKey struct {
	ID               string    `json:"id"`
	ServiceAccountID string    `json:"service_account_id"`
	TokenPrefix      string    `json:"token_prefix"`
	TokenHash        string    `json:"token_hash"`
	ExpiresAt        time.Time `json:"expires_at"`
	Status           string    `json:"status"`
	CreatedAt        time.Time `json:"created_at"`
}

type ClientCredential struct {
	ID               string    `json:"id"`
	ServiceAccountID string    `json:"service_account_id"`
	ClientID         string    `json:"client_id"`
	ClientSecretHash string    `json:"client_secret_hash"`
	RedirectURIs     []string  `json:"redirect_uris"`
	AllowedScopes    []string  `json:"allowed_scopes"`
	Version          int       `json:"version"`
	CreatedAt        time.Time `json:"created_at"`
}

type UserRepository interface {
	Create(ctx context.Context, user *User) error
	GetByID(ctx context.Context, id string) (*User, error)
	GetByEmail(ctx context.Context, tenantID, email string) (*User, error)
	Update(ctx context.Context, user *User) error
}

type ServiceAccountRepository interface {
	Create(ctx context.Context, sa *ServiceAccount) error
	GetByID(ctx context.Context, id string) (*ServiceAccount, error)
	GetByName(ctx context.Context, tenantID, name string) (*ServiceAccount, error)
	Update(ctx context.Context, sa *ServiceAccount) error
	
	IssueKey(ctx context.Context, key *APIKey) error
	GetKeyByHash(ctx context.Context, hash string) (*APIKey, error)
	GetKeyByPrefix(ctx context.Context, prefix string) (*APIKey, error)
	UpdateKey(ctx context.Context, key *APIKey) error
	
	RegisterClient(ctx context.Context, client *ClientCredential) error
	GetClientByID(ctx context.Context, clientID string) (*ClientCredential, error)
	UpdateClient(ctx context.Context, client *ClientCredential) error
}
