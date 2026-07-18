package tenant

import (
	"context"
	"errors"
	"testing"

	"zoikonex/identity-tenancy/internal/domain/tenant"
)

func validBrands() []tenant.Brand {
	return []tenant.Brand{{ID: "brand_1", Name: "Acme", CodeName: "acme"}}
}

func TestTenantUsecase_ProvisionTenant(t *testing.T) {
	t.Run("provisions a tenant and writes outbox event", func(t *testing.T) {
		repo := newFakeTenantRepo()
		outbox := &fakeOutboxRepo{}
		uc := NewTenantUsecase(repo, outbox, &fakeTxManager{})

		err := uc.ProvisionTenant(context.Background(), "tn_1", "Acme Corp", "acme.com", validBrands())
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		stored, _ := repo.GetByID(context.Background(), "tn_1")
		if stored == nil {
			t.Fatalf("expected tenant to be persisted")
		}
		if stored.Status != tenant.StateProvisioned {
			t.Errorf("expected status %s, got %s", tenant.StateProvisioned, stored.Status)
		}
		if len(outbox.messages) != 1 || outbox.messages[0].EventType != "TenantProvisioned" {
			t.Errorf("expected TenantProvisioned outbox event")
		}
	})

	t.Run("invalid domain is rejected before persistence", func(t *testing.T) {
		repo := newFakeTenantRepo()
		outbox := &fakeOutboxRepo{}
		uc := NewTenantUsecase(repo, outbox, &fakeTxManager{})

		err := uc.ProvisionTenant(context.Background(), "tn_1", "Acme Corp", "not a domain", validBrands())
		if err != tenant.ErrInvalidDomain {
			t.Fatalf("expected ErrInvalidDomain, got %v", err)
		}
		if len(repo.tenants) != 0 {
			t.Errorf("expected no tenant persisted on validation failure")
		}
		if len(outbox.messages) != 0 {
			t.Errorf("expected no outbox message on validation failure")
		}
	})

	t.Run("repository failure propagates and skips outbox write", func(t *testing.T) {
		repo := newFakeTenantRepo()
		repo.createErr = errors.New("db unavailable")
		outbox := &fakeOutboxRepo{}
		uc := NewTenantUsecase(repo, outbox, &fakeTxManager{})

		err := uc.ProvisionTenant(context.Background(), "tn_1", "Acme Corp", "acme.com", validBrands())
		if err == nil {
			t.Fatalf("expected error from repository failure")
		}
		if len(outbox.messages) != 0 {
			t.Errorf("expected no outbox message when persistence fails")
		}
	})
}

func TestTenantUsecase_ActivateTenant(t *testing.T) {
	t.Run("activates a provisioned tenant", func(t *testing.T) {
		repo := newFakeTenantRepo()
		repo.tenants["tn_1"] = &tenant.Tenant{ID: "tn_1", Status: tenant.StateProvisioned}
		outbox := &fakeOutboxRepo{}
		uc := NewTenantUsecase(repo, outbox, &fakeTxManager{})

		err := uc.ActivateTenant(context.Background(), "tn_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := repo.GetByID(context.Background(), "tn_1")
		if stored.Status != tenant.StateActive {
			t.Errorf("expected status %s, got %s", tenant.StateActive, stored.Status)
		}
	})

	t.Run("errors when tenant does not exist", func(t *testing.T) {
		repo := newFakeTenantRepo()
		uc := NewTenantUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{})

		err := uc.ActivateTenant(context.Background(), "does_not_exist")
		if err == nil {
			t.Fatalf("expected error for missing tenant")
		}
	})

	t.Run("illegal state transition is rejected and not persisted", func(t *testing.T) {
		repo := newFakeTenantRepo()
		repo.tenants["tn_1"] = &tenant.Tenant{ID: "tn_1", Status: tenant.StateArchived}
		outbox := &fakeOutboxRepo{}
		uc := NewTenantUsecase(repo, outbox, &fakeTxManager{})

		err := uc.ActivateTenant(context.Background(), "tn_1")
		if err != tenant.ErrInvalidTenantState {
			t.Fatalf("expected ErrInvalidTenantState, got %v", err)
		}
		if repo.updateCalls != 0 {
			t.Errorf("expected no update call on illegal transition")
		}
		if len(outbox.messages) != 0 {
			t.Errorf("expected no outbox event on illegal transition")
		}
	})
}

func TestTenantUsecase_SuspendTenant(t *testing.T) {
	t.Run("suspends an active tenant", func(t *testing.T) {
		repo := newFakeTenantRepo()
		repo.tenants["tn_1"] = &tenant.Tenant{ID: "tn_1", Status: tenant.StateActive}
		outbox := &fakeOutboxRepo{}
		uc := NewTenantUsecase(repo, outbox, &fakeTxManager{})

		err := uc.SuspendTenant(context.Background(), "tn_1", "fraud suspected")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := repo.GetByID(context.Background(), "tn_1")
		if stored.Status != tenant.StateSuspended {
			t.Errorf("expected status %s, got %s", tenant.StateSuspended, stored.Status)
		}
	})

	t.Run("cannot suspend a non-active tenant", func(t *testing.T) {
		repo := newFakeTenantRepo()
		repo.tenants["tn_1"] = &tenant.Tenant{ID: "tn_1", Status: tenant.StateProvisioned}
		uc := NewTenantUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{})

		err := uc.SuspendTenant(context.Background(), "tn_1", "fraud suspected")
		if err != tenant.ErrInvalidTenantState {
			t.Fatalf("expected ErrInvalidTenantState, got %v", err)
		}
	})
}

func TestTenantUsecase_ReactivateTenant(t *testing.T) {
	t.Run("reactivates a suspended tenant", func(t *testing.T) {
		repo := newFakeTenantRepo()
		repo.tenants["tn_1"] = &tenant.Tenant{ID: "tn_1", Status: tenant.StateSuspended}
		outbox := &fakeOutboxRepo{}
		uc := NewTenantUsecase(repo, outbox, &fakeTxManager{})

		err := uc.ReactivateTenant(context.Background(), "tn_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := repo.GetByID(context.Background(), "tn_1")
		if stored.Status != tenant.StateActive {
			t.Errorf("expected status %s, got %s", tenant.StateActive, stored.Status)
		}
	})

	t.Run("cannot reactivate an active tenant", func(t *testing.T) {
		repo := newFakeTenantRepo()
		repo.tenants["tn_1"] = &tenant.Tenant{ID: "tn_1", Status: tenant.StateActive}
		uc := NewTenantUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{})

		err := uc.ReactivateTenant(context.Background(), "tn_1")
		if err != tenant.ErrInvalidTenantState {
			t.Fatalf("expected ErrInvalidTenantState, got %v", err)
		}
	})
}

func TestTenantUsecase_ArchiveTenant(t *testing.T) {
	t.Run("archives a suspended tenant", func(t *testing.T) {
		repo := newFakeTenantRepo()
		repo.tenants["tn_1"] = &tenant.Tenant{ID: "tn_1", Status: tenant.StateSuspended}
		outbox := &fakeOutboxRepo{}
		uc := NewTenantUsecase(repo, outbox, &fakeTxManager{})

		err := uc.ArchiveTenant(context.Background(), "tn_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := repo.GetByID(context.Background(), "tn_1")
		if stored.Status != tenant.StateArchived {
			t.Errorf("expected status %s, got %s", tenant.StateArchived, stored.Status)
		}
	})

	t.Run("cannot archive an active tenant", func(t *testing.T) {
		repo := newFakeTenantRepo()
		repo.tenants["tn_1"] = &tenant.Tenant{ID: "tn_1", Status: tenant.StateActive}
		uc := NewTenantUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{})

		err := uc.ArchiveTenant(context.Background(), "tn_1")
		if err != tenant.ErrInvalidTenantState {
			t.Fatalf("expected ErrInvalidTenantState, got %v", err)
		}
	})
}

func TestTenantUsecase_ListAndResolve(t *testing.T) {
	t.Run("lists all tenants", func(t *testing.T) {
		repo := newFakeTenantRepo()
		repo.tenants["tn_1"] = &tenant.Tenant{ID: "tn_1", DomainSuffix: "acme.com"}
		repo.tenants["tn_2"] = &tenant.Tenant{ID: "tn_2", DomainSuffix: "beta.com"}
		uc := NewTenantUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{})

		list, err := uc.ListTenants(context.Background())
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(list) != 2 {
			t.Errorf("expected 2 tenants, got %d", len(list))
		}
	})

	t.Run("resolves tenant by domain", func(t *testing.T) {
		repo := newFakeTenantRepo()
		repo.tenants["tn_1"] = &tenant.Tenant{ID: "tn_1", DomainSuffix: "acme.com"}
		uc := NewTenantUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{})

		found, err := uc.ResolveTenantByDomain(context.Background(), "acme.com")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if found == nil || found.ID != "tn_1" {
			t.Fatalf("expected to resolve tn_1, got %v", found)
		}
	})

	t.Run("resolving unknown domain returns nil", func(t *testing.T) {
		repo := newFakeTenantRepo()
		uc := NewTenantUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{})

		found, err := uc.ResolveTenantByDomain(context.Background(), "does-not-exist.com")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if found != nil {
			t.Errorf("expected nil for unknown domain")
		}
	})
}
