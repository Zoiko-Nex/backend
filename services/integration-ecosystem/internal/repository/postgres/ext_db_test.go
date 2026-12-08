package postgres

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Database tests for the INT-EXT-001 read models in ext.go: connections, the
// kill switch, health snapshots, AS2 partners and mTLS profiles. Each of these
// once named columns migration 000010 never created, so every call failed
// (SQLSTATE 42703) and only a real database shows it. Skips without
// INTEGRATION_TEST_DSN.

func createTestConnection(t *testing.T, pool *pgxpool.Pool, tenantID string) string {
	t.Helper()
	connector := createTestConnector(t, pool, tenantID)
	id, _, err := NewExtRepository(pool).CreateConnection(context.Background(), tenantID, Connection{
		ConnectorID: connector, ConnectionName: "ext test", Environment: "SANDBOX",
		ConnectionMode: "DEDICATED_TENANT", EndpointURL: "https://partner.invalid", Region: "us-east-1",
	})
	if err != nil {
		t.Fatalf("create connection: %v", err)
	}
	return id
}

func TestKillSwitchCutsTheConnectionAndKeepsTheFirstReason(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	repo := NewExtRepository(pool)
	tenant := uuid.NewString()
	conn := createTestConnection(t, pool, tenant)

	killed, err := repo.KillSwitchConnection(ctx, tenant, conn, "partner compromised")
	if err != nil || !killed {
		t.Fatalf("kill switch = %v, %v; want true", killed, err)
	}
	// A repeat press must not move the record of when and why it was cut.
	if _, err := repo.KillSwitchConnection(ctx, tenant, conn, "second press"); err != nil {
		t.Fatal(err)
	}

	list, err := repo.ListConnections(ctx, tenant)
	if err != nil {
		t.Fatalf("list connections: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("got %d connections, want 1", len(list))
	}
	c := list[0]
	if c.Status != "DISABLED" || c.KillSwitchedAt == nil || c.KillSwitchReason != "partner compromised" {
		t.Fatalf("after kill switch: status %q, at %v, reason %q", c.Status, c.KillSwitchedAt, c.KillSwitchReason)
	}

	// The inbound webhook path refuses on kill_switched_at, so it must be the
	// column the switch sets.
	var cut bool
	if err := pool.QueryRow(ctx, `SELECT kill_switched_at IS NOT NULL FROM integration.integration_connections
		WHERE connection_id = $1::uuid`, conn).Scan(&cut); err != nil || !cut {
		t.Fatalf("kill_switched_at set = %v, %v", cut, err)
	}

	// Another tenant can neither see nor switch it.
	other := uuid.NewString()
	if killed, err := repo.KillSwitchConnection(ctx, other, conn, "x"); err != nil || killed {
		t.Fatalf("cross-tenant kill switch = %v, %v; want false", killed, err)
	}
	if l, err := repo.ListConnections(ctx, other); err != nil || len(l) != 0 {
		t.Fatalf("cross-tenant list = %d, %v", len(l), err)
	}
}

func TestConnectionHealthIsNilUntilProbedThenLatest(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	repo := NewExtRepository(pool)
	tenant := uuid.NewString()
	conn := createTestConnection(t, pool, tenant)

	h, err := repo.GetConnectionHealth(ctx, tenant, conn)
	if err != nil || h != nil {
		t.Fatalf("never probed = %v, %v; want nil, nil", h, err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO integration.integration_health_snapshots
		       (connection_id, tenant_id, health_state, availability_pct, dlq_depth, sampled_at)
		VALUES ($1::uuid, $2::uuid, 'DEGRADED', 99.50, 3, NOW() - INTERVAL '1 hour'),
		       ($1::uuid, $2::uuid, 'HEALTHY',  99.95, 0, NOW())`, conn, tenant); err != nil {
		t.Fatal(err)
	}
	h, err = repo.GetConnectionHealth(ctx, tenant, conn)
	if err != nil || h == nil {
		t.Fatalf("get health = %v, %v", h, err)
	}
	if h.HealthState != "HEALTHY" || h.AvailabilityPct == nil || *h.AvailabilityPct != "99.95" || h.DLQDepth != 0 {
		t.Fatalf("latest snapshot = %+v", h)
	}
}

func TestAS2PartnersListBothIdentifiers(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	tenant := uuid.NewString()
	if _, err := pool.Exec(ctx, `
		INSERT INTO integration.as2_partners (tenant_id, partner_name, as2_id_local, as2_id_remote, partner_url)
		VALUES ($1::uuid, 'Partner A', 'ZOIKO', 'PARTNERA', 'https://as2.partner.invalid')`, tenant); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM integration.as2_partners WHERE tenant_id = $1::uuid`, tenant)
	})
	list, err := NewExtRepository(pool).ListAS2Partners(ctx, tenant)
	if err != nil {
		t.Fatalf("list as2 partners: %v", err)
	}
	if len(list) != 1 || list[0].AS2IDLocal != "ZOIKO" || list[0].AS2IDRemote != "PARTNERA" ||
		list[0].MDNMode != "SYNC" || !list[0].SigningRequired {
		t.Fatalf("as2 partners = %+v", list)
	}
}

func TestMTLSProfileBindsToTheTenantsOwnConnection(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	repo := NewExtRepository(pool)
	tenant := uuid.NewString()
	conn := createTestConnection(t, pool, tenant)

	id, err := repo.CreateMTLSProfile(ctx, tenant, NewMTLSProfile{
		ConnectionID: conn, ClientCertVaultPath: "secret/mtls/client", CABundleVaultPath: "secret/mtls/ca",
	})
	if err != nil {
		t.Fatalf("create mtls profile: %v", err)
	}
	list, err := repo.ListMTLSProfiles(ctx, tenant)
	if err != nil {
		t.Fatalf("list mtls profiles: %v", err)
	}
	if len(list) != 1 || list[0].ProfileID != id || list[0].ConnectionID != conn ||
		list[0].RiskTier != "HIGH" || list[0].TLSMinVersion != "TLS1.3" {
		t.Fatalf("mtls profiles = %+v (defaults must be HIGH / TLS1.3)", list)
	}

	// Another tenant's connection is refused, not attached.
	_, err = repo.CreateMTLSProfile(ctx, uuid.NewString(), NewMTLSProfile{
		ConnectionID: conn, ClientCertVaultPath: "p", CABundleVaultPath: "p",
	})
	if !errors.Is(err, ErrConnectionNotFound) {
		t.Fatalf("cross-tenant create = %v; want ErrConnectionNotFound", err)
	}
}

func TestCreateConnectionOnlyOnTheTenantsOwnConnectorAndReturnsStoredStatus(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	repo := NewExtRepository(pool)
	tenant := uuid.NewString()
	connector := createTestConnector(t, pool, tenant)

	_, status, err := repo.CreateConnection(ctx, tenant, Connection{
		ConnectorID: connector, ConnectionName: "q", Environment: "SANDBOX",
		ConnectionMode: "DEDICATED_TENANT", Status: "QUARANTINE",
	})
	if err != nil || status != "QUARANTINE" {
		t.Fatalf("create = %q, %v; want the stored QUARANTINE status", status, err)
	}

	// Another tenant cannot attach a connection to this tenant's connector.
	_, _, err = repo.CreateConnection(ctx, uuid.NewString(), Connection{
		ConnectorID: connector, ConnectionName: "x", Environment: "SANDBOX", ConnectionMode: "DEDICATED_TENANT",
	})
	if !errors.Is(err, ErrConnectorNotFound) {
		t.Fatalf("cross-tenant create = %v; want ErrConnectorNotFound", err)
	}
}
