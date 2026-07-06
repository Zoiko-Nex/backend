package tenant

import (
	"context"
	"time"
)

type Brand struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	CodeName  string    `json:"code_name"`
	CreatedAt time.Time `json:"created_at"`
}

type Tenant struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	DomainSuffix string    `json:"domain_suffix"`
	Status       string    `json:"status"`
	Version      int       `json:"version"`
	Brands       []Brand   `json:"brands"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

type TenantRepository interface {
	Create(ctx context.Context, tenant *Tenant) error
	GetByID(ctx context.Context, id string) (*Tenant, error)
	GetByDomain(ctx context.Context, domain string) (*Tenant, error)
	Update(ctx context.Context, tenant *Tenant) error
	List(ctx context.Context) ([]Tenant, error)
}
