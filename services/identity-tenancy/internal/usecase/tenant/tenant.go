package tenant

import (
	"context"
	"encoding/json"
	"errors"

	"zoikonex/identity-tenancy/internal/domain/audit"
	"zoikonex/identity-tenancy/internal/domain/tenant"
	"zoikonex/identity-tenancy/internal/repository/postgres"
)

type TenantUsecase interface {
	ProvisionTenant(ctx context.Context, id, name, domain string, brands []tenant.Brand) error
	ActivateTenant(ctx context.Context, id string) error
	SuspendTenant(ctx context.Context, id, reason string) error
	ReactivateTenant(ctx context.Context, id string) error
	ArchiveTenant(ctx context.Context, id string) error
	ListTenants(ctx context.Context) ([]tenant.Tenant, error)
	// GetTenant reads a single tenant by ID. Returns (nil, nil) when no such
	// tenant exists, matching the repository's convention.
	GetTenant(ctx context.Context, id string) (*tenant.Tenant, error)
	ResolveTenantByDomain(ctx context.Context, domain string) (*tenant.Tenant, error)
	// AddBrand adds one additional brand to an already-provisioned tenant
	// (e.g. a multi-brand tenant like "VI Group" adding "Idea" alongside its
	// existing "Vodafone" brand) -- see tenant.Tenant.AddBrand's doc comment
	// for why this is a dedicated single-insert path, not a full Update.
	AddBrand(ctx context.Context, tenantID, name, codeName string) (*tenant.Brand, error)
	ListBrands(ctx context.Context, tenantID string) ([]tenant.Brand, error)
}

type tenantUsecase struct {
	repo       tenant.TenantRepository
	outboxRepo audit.OutboxRepository
	txManager  postgres.TxManager
}

func NewTenantUsecase(repo tenant.TenantRepository, outboxRepo audit.OutboxRepository, txManager postgres.TxManager) TenantUsecase {
	return &tenantUsecase{
		repo:       repo,
		outboxRepo: outboxRepo,
		txManager:  txManager,
	}
}

func (u *tenantUsecase) ProvisionTenant(ctx context.Context, id, name, domain string, brands []tenant.Brand) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		t := &tenant.Tenant{}
		event, err := t.Provision(id, name, domain, brands)
		if err != nil {
			return err
		}

		err = u.repo.Create(ctx, t)
		if err != nil {
			return err
		}

		payload, err := json.Marshal(event)
		if err != nil {
			return err
		}

		outboxMsg := &audit.Outbox{
			AggregateType: "Tenant",
			AggregateID:   t.ID,
			EventType:     event.EventType,
			PayloadJSON:   string(payload),
			Status:        "PENDING",
		}

		return u.outboxRepo.Create(ctx, outboxMsg)
	})
}

func (u *tenantUsecase) GetTenant(ctx context.Context, id string) (*tenant.Tenant, error) {
	return u.repo.GetByID(ctx, id)
}

func (u *tenantUsecase) ActivateTenant(ctx context.Context, id string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		t, err := u.repo.GetByID(ctx, id)
		if err != nil {
			return err
		}
		if t == nil {
			return errors.New("tenant not found")
		}

		event, err := t.Activate()
		if err != nil {
			return err
		}

		err = u.repo.Update(ctx, t)
		if err != nil {
			return err
		}

		payload, err := json.Marshal(event)
		if err != nil {
			return err
		}

		outboxMsg := &audit.Outbox{
			AggregateType: "Tenant",
			AggregateID:   t.ID,
			EventType:     event.EventType,
			PayloadJSON:   string(payload),
			Status:        "PENDING",
		}

		return u.outboxRepo.Create(ctx, outboxMsg)
	})
}

func (u *tenantUsecase) SuspendTenant(ctx context.Context, id, reason string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		t, err := u.repo.GetByID(ctx, id)
		if err != nil {
			return err
		}
		if t == nil {
			return errors.New("tenant not found")
		}

		event, err := t.Suspend(reason)
		if err != nil {
			return err
		}

		err = u.repo.Update(ctx, t)
		if err != nil {
			return err
		}

		payload, err := json.Marshal(event)
		if err != nil {
			return err
		}

		outboxMsg := &audit.Outbox{
			AggregateType: "Tenant",
			AggregateID:   t.ID,
			EventType:     event.EventType,
			PayloadJSON:   string(payload),
			Status:        "PENDING",
		}

		return u.outboxRepo.Create(ctx, outboxMsg)
	})
}

func (u *tenantUsecase) ReactivateTenant(ctx context.Context, id string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		t, err := u.repo.GetByID(ctx, id)
		if err != nil {
			return err
		}
		if t == nil {
			return errors.New("tenant not found")
		}

		event, err := t.Reactivate()
		if err != nil {
			return err
		}

		err = u.repo.Update(ctx, t)
		if err != nil {
			return err
		}

		payload, err := json.Marshal(event)
		if err != nil {
			return err
		}

		outboxMsg := &audit.Outbox{
			AggregateType: "Tenant",
			AggregateID:   t.ID,
			EventType:     event.EventType,
			PayloadJSON:   string(payload),
			Status:        "PENDING",
		}

		return u.outboxRepo.Create(ctx, outboxMsg)
	})
}

func (u *tenantUsecase) AddBrand(ctx context.Context, tenantID, name, codeName string) (*tenant.Brand, error) {
	var brand tenant.Brand
	err := u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		t, err := u.repo.GetByID(ctx, tenantID)
		if err != nil {
			return err
		}
		if t == nil {
			return errors.New("tenant not found")
		}

		brand = tenant.Brand{Name: name, CodeName: codeName}
		// AddBrand validates + appends in-memory (needs a non-empty ID for
		// its own Validate() check); the real, DB-generated ID is filled in
		// by CreateBrand below and reflected back into `brand` for the
		// caller/HTTP response.
		brand.ID = "pending"
		event, err := t.AddBrand(brand)
		if err != nil {
			return err
		}
		brand.ID = ""

		if err := u.repo.CreateBrand(ctx, tenantID, &brand); err != nil {
			return err
		}

		payload, err := json.Marshal(event)
		if err != nil {
			return err
		}

		outboxMsg := &audit.Outbox{
			AggregateType: "Tenant",
			AggregateID:   tenantID,
			EventType:     event.EventType,
			PayloadJSON:   string(payload),
			Status:        "PENDING",
		}
		return u.outboxRepo.Create(ctx, outboxMsg)
	})
	if err != nil {
		return nil, err
	}
	return &brand, nil
}

func (u *tenantUsecase) ListBrands(ctx context.Context, tenantID string) ([]tenant.Brand, error) {
	return u.repo.ListBrands(ctx, tenantID)
}

func (u *tenantUsecase) ListTenants(ctx context.Context) ([]tenant.Tenant, error) {
	return u.repo.List(ctx)
}

func (u *tenantUsecase) ResolveTenantByDomain(ctx context.Context, domain string) (*tenant.Tenant, error) {
	return u.repo.GetByDomain(ctx, domain)
}

func (u *tenantUsecase) ArchiveTenant(ctx context.Context, id string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		t, err := u.repo.GetByID(ctx, id)
		if err != nil {
			return err
		}
		if t == nil {
			return errors.New("tenant not found")
		}

		event, err := t.Archive()
		if err != nil {
			return err
		}

		err = u.repo.Update(ctx, t)
		if err != nil {
			return err
		}

		payload, err := json.Marshal(event)
		if err != nil {
			return err
		}

		outboxMsg := &audit.Outbox{
			AggregateType: "Tenant",
			AggregateID:   t.ID,
			EventType:     event.EventType,
			PayloadJSON:   string(payload),
			Status:        "PENDING",
		}

		return u.outboxRepo.Create(ctx, outboxMsg)
	})
}
