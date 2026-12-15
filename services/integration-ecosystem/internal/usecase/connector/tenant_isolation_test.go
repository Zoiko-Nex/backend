package connector

// Issue #71: tenant A cannot activate, suspend, retire or read tenant B's Nexus
// or BT Wholesale connector. The refusal is ErrConnectorNotFound — the same
// error as a connector that does not exist — and nothing is written. The fake
// repository filters exactly as the Postgres one does (connector id and the
// context's tenant); the SQL itself is covered by
// internal/repository/postgres/tenant_isolation_db_test.go.

import (
	"context"
	"errors"
	"testing"

	"zoikonex/integration-ecosystem/internal/domain/connector"
	"zoikonex/integration-ecosystem/internal/domain/outbox"
	"zoikonex/integration-ecosystem/internal/repository/postgres"
)

const (
	isoTenantA = "a1a1a1a1-0000-4000-8000-00000000000a"
	isoTenantB = "b2b2b2b2-0000-4000-8000-00000000000b"
)

type isoConnectorRepo struct {
	rows    map[string]connector.Connector
	updates int
}

func (r *isoConnectorRepo) Create(context.Context, *connector.Connector) error { return nil }

func (r *isoConnectorRepo) GetByID(ctx context.Context, id string) (*connector.Connector, error) {
	c, ok := r.rows[id]
	if !ok || c.TenantID != postgres.GetTenantID(ctx) {
		return nil, nil
	}
	return &c, nil
}

func (r *isoConnectorRepo) ListByTenant(_ context.Context, tenantID, _, _ string) ([]connector.Connector, error) {
	var out []connector.Connector
	for _, c := range r.rows {
		if tenantID != "" && c.TenantID == tenantID {
			out = append(out, c)
		}
	}
	return out, nil
}

func (r *isoConnectorRepo) Update(_ context.Context, c *connector.Connector) error {
	// The Postgres write is keyed on (connector_id, tenant_id).
	stored, ok := r.rows[c.ConnectorID]
	if !ok || stored.TenantID != c.TenantID {
		return errors.New("connector update failed: record not found or version conflict")
	}
	r.updates++
	r.rows[c.ConnectorID] = *c
	return nil
}

type isoOutbox struct{ events int }

func (o *isoOutbox) Create(context.Context, *outbox.Outbox) error             { o.events++; return nil }
func (o *isoOutbox) GetPending(context.Context, int) ([]outbox.Outbox, error) { return nil, nil }
func (o *isoOutbox) MarkProcessed(context.Context, string) error              { return nil }

type isoTx struct{}

func (isoTx) WithinTransaction(ctx context.Context, fn func(context.Context) error) error {
	return fn(ctx)
}

func isoCtx(tenant string) context.Context {
	return context.WithValue(context.Background(), postgres.TenantIDKey, tenant)
}

func TestTenantCannotDriveAnotherTenantsConnectorLifecycle(t *testing.T) {
	// Each tenant has a Nexus and a BT Wholesale connector, ready to activate.
	conns := map[string]connector.Connector{}
	ids := map[string][]string{}
	for _, tenant := range []string{isoTenantA, isoTenantB} {
		for _, p := range []struct{ id, provider, ctype string }{
			{tenant[:8] + "-1111-4000-8000-000000000001", "nexus", "MVNE_PLATFORM"},
			{tenant[:8] + "-2222-4000-8000-000000000002", "bt-wholesale", "FIXED_BROADBAND"},
		} {
			conns[p.id] = connector.Connector{ConnectorID: p.id, TenantID: tenant, ProviderName: p.provider,
				ConnectorType: p.ctype, Status: connector.StatusCertified, Version: 1}
			ids[tenant] = append(ids[tenant], p.id)
		}
	}
	repo := &isoConnectorRepo{rows: conns}
	events := &isoOutbox{}
	uc := NewConnectorUsecase(repo, events, isoTx{})
	a, b := isoCtx(isoTenantA), isoCtx(isoTenantB)

	steps := []struct {
		name string
		call func(ctx context.Context, id string) error
		want string
	}{
		{"activate", uc.ActivateConnector, connector.StatusActive},
		{"suspend", func(ctx context.Context, id string) error { return uc.SuspendConnector(ctx, id, "synthetic") }, connector.StatusSuspended},
		{"retire", uc.RetireConnector, connector.StatusRetired},
	}
	for _, step := range steps {
		for _, id := range ids[isoTenantB] {
			before := repo.rows[id]
			updates, emitted := repo.updates, events.events
			if err := step.call(a, id); !errors.Is(err, ErrConnectorNotFound) {
				t.Fatalf("tenant A %s tenant B's %s connector: %v, want ErrConnectorNotFound", step.name, before.ProviderName, err)
			}
			if repo.updates != updates || events.events != emitted || repo.rows[id].Status != before.Status {
				t.Fatalf("tenant A's refused %s changed tenant B's %s connector or emitted an event", step.name, before.ProviderName)
			}
			if got, err := uc.GetConnector(a, id); err != nil || got != nil {
				t.Fatalf("tenant A read tenant B's %s connector: %+v, %v", before.ProviderName, got, err)
			}
		}
		// Positive control: each tenant drives its own connectors.
		for tenant, ctx := range map[string]context.Context{isoTenantA: a, isoTenantB: b} {
			for _, id := range ids[tenant] {
				if err := step.call(ctx, id); err != nil {
					t.Fatalf("tenant %s %s own connector %s: %v", tenant, step.name, id, err)
				}
				if got := repo.rows[id].Status; got != step.want {
					t.Fatalf("own connector %s after %s = %s, want %s", id, step.name, got, step.want)
				}
			}
		}
	}

	for tenant := range ids {
		list, err := uc.ListConnectors(isoCtx(tenant), tenant, "", "")
		if err != nil || len(list) != 2 {
			t.Fatalf("tenant %s lists %d connectors (%v), want its own 2", tenant, len(list), err)
		}
		for _, c := range list {
			if c.TenantID != tenant {
				t.Fatalf("tenant %s listed another tenant's connector", tenant)
			}
		}
	}
}
