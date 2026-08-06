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
	// CreateBrand inserts a single additional brand for an already-existing
	// tenant. Deliberately NOT implemented via Update (which deletes and
	// reinserts the tenant's entire brand set) -- that pattern is unsafe for
	// an incremental add under concurrent writers. This is a plain, single
	// INSERT that never touches existing brand rows.
	CreateBrand(ctx context.Context, tenantID string, brand *Brand) error
	ListBrands(ctx context.Context, tenantID string) ([]Brand, error)
}
