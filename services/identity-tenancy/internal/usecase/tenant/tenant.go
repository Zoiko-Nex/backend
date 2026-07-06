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
	ResolveTenantByDomain(ctx context.Context, domain string) (*tenant.Tenant, error)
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
