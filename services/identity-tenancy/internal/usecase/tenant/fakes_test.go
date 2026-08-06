package tenant

import (
	"context"
	"errors"

	"zoikonex/identity-tenancy/internal/domain/audit"
	"zoikonex/identity-tenancy/internal/domain/tenant"
)

// fakeTenantRepo is an in-memory stand-in for tenant.TenantRepository.
type fakeTenantRepo struct {
	tenants     map[string]*tenant.Tenant
	createErr   error
	getErr      error
	updateErr   error
	listErr     error
	getDomainErr error
	updateCalls int
}

func newFakeTenantRepo() *fakeTenantRepo {
	return &fakeTenantRepo{tenants: map[string]*tenant.Tenant{}}
}

func (f *fakeTenantRepo) Create(ctx context.Context, t *tenant.Tenant) error {
	if f.createErr != nil {
		return f.createErr
	}
	cp := *t
	f.tenants[t.ID] = &cp
	return nil
}

func (f *fakeTenantRepo) GetByID(ctx context.Context, id string) (*tenant.Tenant, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	t, ok := f.tenants[id]
	if !ok {
		return nil, nil
	}
	cp := *t
	return &cp, nil
}

func (f *fakeTenantRepo) GetByDomain(ctx context.Context, domain string) (*tenant.Tenant, error) {
	if f.getDomainErr != nil {
		return nil, f.getDomainErr
	}
	for _, t := range f.tenants {
		if t.DomainSuffix == domain {
			cp := *t
			return &cp, nil
		}
	}
	return nil, nil
}

func (f *fakeTenantRepo) Update(ctx context.Context, t *tenant.Tenant) error {
	f.updateCalls++
	if f.updateErr != nil {
		return f.updateErr
	}
	if _, ok := f.tenants[t.ID]; !ok {
		return errors.New("not found")
	}
	cp := *t
	f.tenants[t.ID] = &cp
	return nil
}

func (f *fakeTenantRepo) List(ctx context.Context) ([]tenant.Tenant, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	var out []tenant.Tenant
	for _, t := range f.tenants {
		out = append(out, *t)
	}
	return out, nil
}

func (f *fakeTenantRepo) CreateBrand(ctx context.Context, tenantID string, b *tenant.Brand) error {
	if f.createErr != nil {
		return f.createErr
	}
	if b.ID == "" {
		b.ID = "brand-" + tenantID + "-" + b.CodeName
	}
	if t, ok := f.tenants[tenantID]; ok {
		t.Brands = append(t.Brands, *b)
	}
	return nil
}

func (f *fakeTenantRepo) ListBrands(ctx context.Context, tenantID string) ([]tenant.Brand, error) {
	if t, ok := f.tenants[tenantID]; ok {
		return t.Brands, nil
	}
	return nil, nil
}

// fakeOutboxRepo is an in-memory stand-in for audit.OutboxRepository.
type fakeOutboxRepo struct {
	messages  []*audit.Outbox
	createErr error
}

func (f *fakeOutboxRepo) Create(ctx context.Context, msg *audit.Outbox) error {
	if f.createErr != nil {
		return f.createErr
	}
	f.messages = append(f.messages, msg)
	return nil
}

func (f *fakeOutboxRepo) GetPending(ctx context.Context, limit int) ([]audit.Outbox, error) {
	return nil, nil
}

func (f *fakeOutboxRepo) MarkProcessed(ctx context.Context, id string) error {
	return nil
}

// fakeTxManager runs the given function inline, with no real transaction semantics.
type fakeTxManager struct{}

func (f *fakeTxManager) WithinTransaction(ctx context.Context, fn func(ctx context.Context) error) error {
	return fn(ctx)
}
