package postgres

// Issue #71: two-tenant isolation through the repositories every adapter path
// uses, against a real migrated database (schema 33). Tenants A and B are
// random UUIDs and each owns a Nexus connector and a BT Wholesale connector.
// For every operation, the other tenant's attempt must find nothing and change
// nothing, and the owner's own access must still work (positive control).
// Synthetic data only. Skips without INTEGRATION_TEST_DSN; the Integration
// Ecosystem PostgreSQL CI job sets it and fails on a skip.

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/integration-ecosystem/internal/domain/dlq"
	"zoikonex/integration-ecosystem/internal/domain/externalid"
	"zoikonex/integration-ecosystem/internal/domain/inboundwebhook"
	"zoikonex/integration-ecosystem/internal/domain/invocation"
	dommap "zoikonex/integration-ecosystem/internal/domain/mapping"
	"zoikonex/integration-ecosystem/internal/domain/onboarding"
)

// isoTenant is one synthetic tenant with its two adapter connectors.
type isoTenant struct {
	id    string
	ctx   context.Context
	nexus string // MVNE_PLATFORM / nexus / JWT_PASSWORD_GRANT
	bt    string // FIXED_BROADBAND / bt-wholesale / OAUTH2_CLIENT_CREDENTIALS
}

func (t isoTenant) connectors() []string { return []string{t.nexus, t.bt} }

// createAdapterConnector inserts a connector for the named adapter: "nexus" or
// "bt-wholesale". Removed at cleanup (dependent rows cascade or are removed
// by their own tests' cleanup).
func createAdapterConnector(t *testing.T, pool *pgxpool.Pool, tenantID, provider string) string {
	t.Helper()
	connType, auth := "MVNE_PLATFORM", "JWT_PASSWORD_GRANT"
	if provider == "bt-wholesale" {
		connType, auth = "FIXED_BROADBAND", "OAUTH2_CLIENT_CREDENTIALS"
	}
	id := uuid.NewString()
	_, err := pool.Exec(context.Background(), `
		INSERT INTO integration.connectors
		    (connector_id, tenant_id, connector_name, connector_type, provider_name,
		     status, auth_type, vault_credential_path, scope_type)
		VALUES ($1, $2, 'isolation test', $3, $4, 'DRAFT', $5, $6, 'PARTNER')`,
		id, tenantID, connType, provider, auth,
		"zoikonex/pending/tenants/"+tenantID+"/connectors/"+id)
	if err != nil {
		t.Fatalf("create %s connector: %v", provider, err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM integration.connectors WHERE connector_id = $1`, id)
	})
	return id
}

func newIsoTenant(t *testing.T, pool *pgxpool.Pool) isoTenant {
	t.Helper()
	id := uuid.NewString()
	return isoTenant{
		id: id, ctx: tenantCtx(id),
		nexus: createAdapterConnector(t, pool, id, "nexus"),
		bt:    createAdapterConnector(t, pool, id, "bt-wholesale"),
	}
}

func twoTenants(t *testing.T) (*pgxpool.Pool, isoTenant, isoTenant) {
	t.Helper()
	pool := testPool(t)
	return pool, newIsoTenant(t, pool), newIsoTenant(t, pool)
}

func TestTenantIsolationConnectorLookupListingAndUpdate(t *testing.T) {
	pool, a, b := twoTenants(t)
	repo := NewConnectorRepository(pool)

	for _, own := range []isoTenant{a, b} {
		for _, id := range own.connectors() {
			got, err := repo.GetByID(own.ctx, id)
			if err != nil || got == nil || got.TenantID != own.id {
				t.Fatalf("owner lookup of %s = %+v, %v", id, got, err)
			}
		}
		list, err := repo.ListByTenant(own.ctx, own.id, "", "")
		if err != nil {
			t.Fatal(err)
		}
		if len(list) != 2 {
			t.Fatalf("tenant %s lists %d connectors, want its own 2", own.id, len(list))
		}
		for _, c := range list {
			if c.TenantID != own.id {
				t.Fatalf("tenant %s listed another tenant's connector %s", own.id, c.ConnectorID)
			}
		}
	}

	for _, id := range b.connectors() {
		if got, err := repo.GetByID(a.ctx, id); err != nil || got != nil {
			t.Fatalf("tenant A read tenant B's connector %s: %+v, %v", id, got, err)
		}
	}
	if list, err := repo.ListByTenant(a.ctx, "", "", ""); err != nil || len(list) != 0 {
		t.Fatalf("an empty tenant listed %d connectors (%v)", len(list), err)
	}

	// An update carrying A's tenant cannot reach B's row: the write is keyed
	// on (connector_id, tenant_id).
	mine, err := repo.GetByID(a.ctx, a.nexus)
	if err != nil || mine == nil {
		t.Fatalf("load A's connector: %v", err)
	}
	before, _ := repo.GetByID(b.ctx, b.nexus)
	forged := *mine
	forged.ConnectorID = b.nexus
	forged.Version = before.Version
	forged.Status = "RETIRED"
	if err := repo.Update(a.ctx, &forged); err == nil {
		t.Fatal("an update with tenant A's identity changed tenant B's connector")
	}
	after, _ := repo.GetByID(b.ctx, b.nexus)
	if after.Status != before.Status || after.Version != before.Version {
		t.Fatalf("tenant B's connector changed: %s v%d → %s v%d", before.Status, before.Version, after.Status, after.Version)
	}
}

func TestTenantIsolationMappingCreationVersioningAndEntries(t *testing.T) {
	pool, a, b := twoTenants(t)
	repo := NewMappingRepository(pool)
	name := "plan-" + uuid.NewString()[:8]

	countFor := func(connectorID string) int {
		var n int
		if err := pool.QueryRow(context.Background(),
			`SELECT COUNT(*) FROM integration.integration_mapping_versions WHERE connector_id = $1`, connectorID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// D2: a mapping on another tenant's connector is refused as not found and
	// writes nothing; so is a malformed id and a connector that does not exist.
	for _, foreign := range append(b.connectors(), uuid.NewString(), "not-a-uuid") {
		_, err := repo.CreateDefinition(a.ctx, dommap.Definition{ConnectorID: foreign, Name: name, Version: "1", CreatedBy: "author-a"})
		if !errors.Is(err, dommap.ErrConnectorNotFound) {
			t.Fatalf("mapping on connector %q: %v, want ErrConnectorNotFound", foreign, err)
		}
	}
	for _, id := range b.connectors() {
		if n := countFor(id); n != 0 {
			t.Fatalf("tenant A's refused mapping left %d rows on tenant B's connector", n)
		}
	}

	// D3 (000033): both tenants may use the same name and version, on Nexus
	// and on BT; within one tenant the pair is still unique.
	defs := map[string]*dommap.Definition{}
	for _, own := range []isoTenant{a, b} {
		for _, conn := range own.connectors() {
			version := "1"
			if conn == own.bt {
				version = "2"
			}
			d, err := repo.CreateDefinition(own.ctx, dommap.Definition{ConnectorID: conn, Name: name, Version: version, CreatedBy: "author"})
			if err != nil {
				t.Fatalf("tenant %s mapping %s@%s: %v", own.id, name, version, err)
			}
			if d.TenantID != own.id || d.ConnectorID != conn {
				t.Fatalf("mapping stored as tenant %s connector %s", d.TenantID, d.ConnectorID)
			}
			defs[conn] = d
		}
	}
	if _, err := repo.CreateDefinition(a.ctx, dommap.Definition{ConnectorID: a.nexus, Name: name, Version: "1", CreatedBy: "author"}); !errors.Is(err, dommap.ErrVersionExists) {
		t.Fatalf("same tenant, same name and version: %v, want ErrVersionExists", err)
	}

	// Entries: the owner adds and registers; the other tenant cannot see,
	// add to, register or deactivate them.
	plan := func(provider string) []dommap.Entry {
		return []dommap.Entry{{Kind: dommap.KindPlan, CanonicalValue: "ZN-PLAN-1", ProviderValue: provider}}
	}
	for _, own := range []isoTenant{a, b} {
		for _, conn := range own.connectors() {
			if _, err := repo.AddEntries(own.ctx, defs[conn].MappingID, "author", plan("P-"+conn[:8])); err != nil {
				t.Fatalf("owner add entries: %v", err)
			}
			if _, err := repo.Register(own.ctx, defs[conn].MappingID, "checker", ""); err != nil {
				t.Fatalf("owner register: %v", err)
			}
		}
	}

	for _, conn := range b.connectors() {
		mid := defs[conn].MappingID
		if d, err := repo.GetDefinition(a.ctx, mid); err != nil || d != nil {
			t.Fatalf("tenant A read tenant B's mapping: %+v, %v", d, err)
		}
		if _, err := repo.AddEntries(a.ctx, mid, "intruder", plan("FORGED")); !errors.Is(err, dommap.ErrNoMapping) {
			t.Fatalf("tenant A added entries to tenant B's mapping: %v", err)
		}
		if _, err := repo.Register(a.ctx, mid, "intruder", ""); !errors.Is(err, dommap.ErrNoMapping) {
			t.Fatalf("tenant A registered tenant B's mapping: %v", err)
		}
		if es, err := repo.ListEntries(a.ctx, mid, ""); err != nil || len(es) != 0 {
			t.Fatalf("tenant A listed %d of tenant B's entries (%v)", len(es), err)
		}
		bEntries, err := repo.ListEntries(b.ctx, mid, "")
		if err != nil || len(bEntries) != 1 {
			t.Fatalf("tenant B's own entries = %d, %v", len(bEntries), err)
		}
		if err := repo.Deactivate(a.ctx, bEntries[0].EntryID, "intruder"); !errors.Is(err, dommap.ErrNoMapping) {
			t.Fatalf("tenant A deactivated tenant B's entry: %v", err)
		}
		if still, _ := repo.ListEntries(b.ctx, mid, ""); len(still) != 1 {
			t.Fatal("tenant B's entry was deactivated by tenant A")
		}
		// Lookup: tenant A resolving through tenant B's connector gets nothing.
		if v, err := repo.ResolveForward(a.ctx, conn, dommap.KindPlan, "ZN-PLAN-1"); !errors.Is(err, dommap.ErrNoMapping) {
			t.Fatalf("tenant A resolved through tenant B's connector: %q, %v", v, err)
		}
		if v, err := repo.ResolveReverse(a.ctx, conn, dommap.KindPlan, "P-"+conn[:8]); !errors.Is(err, dommap.ErrNoMapping) {
			t.Fatalf("tenant A reverse-resolved through tenant B's connector: %q, %v", v, err)
		}
	}
	for _, own := range []isoTenant{a, b} {
		for _, conn := range own.connectors() {
			v, err := repo.ResolveForward(own.ctx, conn, dommap.KindPlan, "ZN-PLAN-1")
			if err != nil || v != "P-"+conn[:8] {
				t.Fatalf("owner resolve on %s = %q, %v", conn, v, err)
			}
		}
		list, err := repo.ListDefinitions(own.ctx, "")
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range list {
			if d.TenantID != own.id {
				t.Fatalf("tenant %s listed another tenant's mapping %s", own.id, d.MappingID)
			}
		}
		if len(list) != 2 {
			t.Fatalf("tenant %s lists %d mappings, want its own 2", own.id, len(list))
		}
	}

	// 000035: the author registers their own mapping only with a reason, and
	// the reason is stored with the registration.
	solo, err := repo.CreateDefinition(a.ctx, dommap.Definition{ConnectorID: a.nexus, Name: name, Version: "solo", CreatedBy: "author"})
	if err != nil {
		t.Fatalf("solo mapping: %v", err)
	}
	if _, err := repo.AddEntries(a.ctx, solo.MappingID, "author", []dommap.Entry{{Kind: dommap.KindStatus, CanonicalValue: "ACTIVE", ProviderValue: "SOLO-ACTIVE"}}); err != nil {
		t.Fatalf("solo entries: %v", err)
	}
	if _, err := repo.Register(a.ctx, solo.MappingID, "author", ""); !errors.Is(err, dommap.ErrSelfRegistration) {
		t.Fatalf("author registered without a reason: %v", err)
	}
	if _, err := repo.Register(a.ctx, solo.MappingID, "author", "Only super-admin on the platform today"); err != nil {
		t.Fatalf("super-admin override refused: %v", err)
	}
	if got, err := repo.GetDefinition(a.ctx, solo.MappingID); err != nil || !got.IsRegistered || got.RegistrationOverrideReason != "Only super-admin on the platform today" {
		t.Fatalf("override not stored: %+v %v", got, err)
	}
}

func TestTenantIsolationExternalIdentifiers(t *testing.T) {
	pool, a, b := twoTenants(t)
	repo := NewExternalIDRepository(pool)
	partner := uuid.NewString()
	external := "MSISDN-SYNTH-" + uuid.NewString()[:8]

	// The same partner identifier is registered by both tenants, each bound to
	// its own canonical resource: no conflict and no disclosure.
	reg := map[string]*externalid.Mapping{}
	for _, own := range []isoTenant{a, b} {
		m, err := repo.Register(own.ctx, externalid.Mapping{
			PartnerID: partner, ExternalResourceType: "SUBSCRIBER", ExternalID: external,
			CanonicalResourceType: "Subscriber", CanonicalID: "sub-" + own.id[:8],
		})
		if err != nil {
			t.Fatalf("tenant %s register: %v", own.id, err)
		}
		reg[own.id] = m
	}
	for _, own := range []isoTenant{a, b} {
		got, err := repo.ResolveExternal(own.ctx, partner, "SUBSCRIBER", external)
		if err != nil || got.CanonicalID != "sub-"+own.id[:8] {
			t.Fatalf("tenant %s resolves %+v, %v", own.id, got, err)
		}
	}
	if _, err := repo.Tombstone(a.ctx, reg[b.id].MappingID, "intruder"); !errors.Is(err, externalid.ErrNotFound) {
		t.Fatalf("tenant A tombstoned tenant B's identifier: %v", err)
	}
	if got, err := repo.ResolveExternal(b.ctx, partner, "SUBSCRIBER", external); err != nil || got.State != externalid.StateActive {
		t.Fatalf("tenant B's identifier after tenant A's attempt: %+v, %v", got, err)
	}
	if list, err := repo.ResolveCanonical(a.ctx, "Subscriber", "sub-"+b.id[:8]); err != nil || len(list) != 0 {
		t.Fatalf("tenant A read tenant B's canonical binding: %d, %v", len(list), err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM integration.external_identifiers WHERE partner_id = $1`, partner)
	})
}

func TestTenantIsolationIdempotencyKeys(t *testing.T) {
	pool, a, b := twoTenants(t)
	ctx := context.Background()
	store := NewIdempotencyStore(pool)
	key := "idem-" + uuid.NewString()

	// HTTP idempotency (tenant, key): the same key under two tenants is two
	// independent requests, even with different bodies.
	if _, replay, err := store.GetOrLock(ctx, a.id, key, "fp-a"); err != nil || replay {
		t.Fatalf("tenant A first claim: replay=%v err=%v", replay, err)
	}
	if err := store.Complete(ctx, a.id, key, 201, []byte(`{"owner":"a"}`)); err != nil {
		t.Fatal(err)
	}
	if _, replay, err := store.GetOrLock(ctx, b.id, key, "fp-b"); err != nil || replay {
		t.Fatalf("tenant B's first use of the same key: replay=%v err=%v (must not see tenant A's entry)", replay, err)
	}
	if err := store.Release(ctx, b.id, key); err != nil {
		t.Fatal(err)
	}
	entry, replay, err := store.GetOrLock(ctx, a.id, key, "fp-a")
	var replayed struct{ Owner string }
	if entry != nil {
		_ = json.Unmarshal(entry.ResultJSON, &replayed)
	}
	if err != nil || !replay || entry == nil || replayed.Owner != "a" {
		t.Fatalf("tenant A's own replay = %+v, %v, %v", entry, replay, err)
	}

	// Invocation keys (tenant, connector, key) on each tenant's Nexus and BT
	// connectors: every claim is fresh; a completion attempted as the other
	// tenant reaches no claim.
	keys := NewInvocationKeyStore(pool)
	for _, own := range []isoTenant{a, b} {
		for _, conn := range own.connectors() {
			if c, err := keys.Claim(own.ctx, conn, key, "fp"); err != nil || c != nil {
				t.Fatalf("tenant %s claim on %s = %+v, %v", own.id, conn, c, err)
			}
		}
	}
	for _, conn := range b.connectors() {
		if err := keys.Complete(a.ctx, conn, key, uuid.NewString(), []byte(`{}`), ""); err == nil {
			t.Fatalf("tenant A completed tenant B's claim on %s", conn)
		}
		if err := keys.Release(a.ctx, conn, key); err != nil {
			t.Fatal(err)
		}
		c, err := keys.Claim(b.ctx, conn, key, "fp")
		if err != nil || c == nil || c.State != "IN_FLIGHT" {
			t.Fatalf("tenant B's claim on %s after tenant A's attempts = %+v, %v", conn, c, err)
		}
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM integration.idempotency_keys WHERE idempotency_key = $1`, key)
	})
}

func TestTenantIsolationInvocationRecords(t *testing.T) {
	pool, a, b := twoTenants(t)
	repo := NewInvocationRepository(pool)
	for _, own := range []isoTenant{a, b} {
		for _, conn := range own.connectors() {
			provider := "nexus"
			if conn == own.bt {
				provider = "bt-wholesale"
			}
			if err := repo.Create(own.ctx, &invocation.Record{
				InvocationID: uuid.NewString(), ConnectorID: conn, TenantID: own.id,
				DataResidencyRegion: "us-east-1", OperationName: "synthetic_read", ProviderName: provider,
				HTTPMethod: "GET", RequestURL: "https://provider.invalid/synthetic", ResponseStatus: 200,
				Attempts: 1, Outcome: invocation.OutcomeSuccess, CreatedAt: time.Now().UTC(),
			}); err != nil {
				t.Fatalf("record invocation: %v", err)
			}
		}
	}
	for _, conn := range b.connectors() {
		if got, err := repo.List(a.ctx, conn, 50); err != nil || len(got) != 0 {
			t.Fatalf("tenant A listed %d of tenant B's invocations on %s (%v)", len(got), conn, err)
		}
	}
	for _, own := range []isoTenant{a, b} {
		got, err := repo.List(own.ctx, "", 50)
		if err != nil || len(got) != 2 {
			t.Fatalf("tenant %s lists %d invocations, want its own 2 (%v)", own.id, len(got), err)
		}
		for _, r := range got {
			if r.TenantID != own.id {
				t.Fatalf("tenant %s listed another tenant's invocation", own.id)
			}
		}
	}
}

func TestTenantIsolationCredentialsAndVaultPaths(t *testing.T) {
	pool, a, b := twoTenants(t)
	repo := NewCredentialRepository(pool)
	creds := map[string]string{}
	for _, own := range []isoTenant{a, b} {
		for _, conn := range own.connectors() {
			now := time.Now().UTC()
			credType := "JWT_PASSWORD_GRANT" // Nexus
			if conn == own.bt {
				credType = "OAUTH2_CLIENT_CREDENTIALS" // BT Wholesale
			}
			c := &onboarding.Credential{
				CredentialID: uuid.NewString(), ConnectorID: conn, TenantID: own.id, DataResidencyRegion: "us",
				Environment: onboarding.EnvProduction, CredentialType: credType,
				VaultPath:   "zoikonex/tenants/" + own.id + "/connectors/" + conn + "/production",
				Fingerprint: "fp-synthetic", Status: onboarding.CredActive, SubmittedBy: "maker",
				CreatedAt: now, UpdatedAt: now, Version: 1,
			}
			if err := repo.Create(own.ctx, c); err != nil {
				t.Fatalf("create credential: %v", err)
			}
			creds[conn] = c.CredentialID
		}
	}
	for _, conn := range b.connectors() {
		id := creds[conn]
		if got, err := repo.GetByID(a.ctx, id); err != nil || got != nil {
			t.Fatalf("tenant A read tenant B's credential (and its vault path): %+v, %v", got, err)
		}
		if got, err := repo.GetActive(a.ctx, conn, onboarding.EnvProduction); err != nil || got != nil {
			t.Fatalf("tenant A resolved tenant B's active credential on %s: %+v, %v", conn, got, err)
		}
		if list, err := repo.ListByConnector(a.ctx, conn); err != nil || len(list) != 0 {
			t.Fatalf("tenant A listed %d of tenant B's credentials (%v)", len(list), err)
		}
		if err := repo.MarkStatus(a.ctx, id, onboarding.CredRevoked, "intruder", "forged"); !errors.Is(err, onboarding.ErrCredentialNotFound) {
			t.Fatalf("tenant A revoked tenant B's credential: %v", err)
		}
		got, err := repo.GetByID(b.ctx, id)
		if err != nil || got == nil || got.Status != onboarding.CredActive || got.VaultPath == "" {
			t.Fatalf("tenant B's credential after tenant A's attempt: %+v, %v", got, err)
		}
	}
}

// TouchLastUsed takes only a credential id. It must not stamp another
// tenant's credential: the id alone is not authority over the row.
func TestTenantIsolationCredentialLastUsed(t *testing.T) {
	pool, a, b := twoTenants(t)
	repo := NewCredentialRepository(pool)
	ids := map[string]string{}
	for _, own := range []isoTenant{a, b} {
		now := time.Now().UTC()
		c := &onboarding.Credential{
			CredentialID: uuid.NewString(), ConnectorID: own.nexus, TenantID: own.id, DataResidencyRegion: "us",
			Environment: onboarding.EnvProduction, CredentialType: "JWT_PASSWORD_GRANT",
			VaultPath:   "zoikonex/tenants/" + own.id + "/connectors/" + own.nexus + "/production",
			Fingerprint: "fp-synthetic", Status: onboarding.CredActive, SubmittedBy: "maker",
			CreatedAt: now, UpdatedAt: now, Version: 1,
		}
		if err := repo.Create(own.ctx, c); err != nil {
			t.Fatalf("create credential: %v", err)
		}
		ids[own.id] = c.CredentialID
	}
	stamp := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

	// Tenant A names tenant B's credential: B's row is unchanged.
	if err := repo.TouchLastUsed(a.ctx, ids[b.id], stamp); err != nil {
		t.Fatalf("touch: %v", err)
	}
	got, err := repo.GetByID(b.ctx, ids[b.id])
	if err != nil || got == nil {
		t.Fatalf("tenant B's credential: %+v, %v", got, err)
	}
	if got.LastUsedAt != nil {
		t.Fatalf("tenant A stamped tenant B's credential as used at %v", got.LastUsedAt)
	}

	// Positive control: a tenant's own credential is stamped.
	if err := repo.TouchLastUsed(a.ctx, ids[a.id], stamp); err != nil {
		t.Fatalf("touch own: %v", err)
	}
	own, err := repo.GetByID(a.ctx, ids[a.id])
	if err != nil || own == nil || own.LastUsedAt == nil || !own.LastUsedAt.Equal(stamp) {
		t.Fatalf("tenant A's own credential after touch: %+v, %v", own, err)
	}
}

func TestTenantIsolationDLQ(t *testing.T) {
	pool, a, b := twoTenants(t)
	repo := NewDLQRepository(pool)
	ids := map[string]string{}
	for _, own := range []isoTenant{a, b} {
		for _, conn := range own.connectors() {
			now := time.Now().UTC()
			rec := &dlq.DLQRecord{
				DLQID: uuid.NewString(), ConnectorID: conn, TenantID: own.id, DataResidencyRegion: "us-east-1",
				EventType: "SyntheticFailure", PayloadJSON: `{"synthetic":true}`, FailureReason: "synthetic",
				Status: "PENDING", CreatedAt: now, UpdatedAt: now,
			}
			if err := repo.Create(own.ctx, rec); err != nil {
				t.Fatalf("create DLQ record: %v", err)
			}
			ids[conn] = rec.DLQID
		}
	}
	for _, conn := range b.connectors() {
		id := ids[conn]
		if got, err := repo.GetByID(a.ctx, id); err == nil && got != nil {
			t.Fatalf("tenant A read tenant B's DLQ record %s", id)
		}
		if err := repo.Update(a.ctx, &dlq.DLQRecord{DLQID: id, TenantID: a.id, Status: "DISCARDED", RetryCount: 9}); err == nil {
			t.Fatalf("an update with tenant A's identity changed tenant B's DLQ record %s", id)
		}
		got, err := repo.GetByID(b.ctx, id)
		if err != nil || got == nil || got.Status != "PENDING" || got.RetryCount != 0 {
			t.Fatalf("tenant B's DLQ record after tenant A's attempt: %+v, %v", got, err)
		}
	}
	for _, own := range []isoTenant{a, b} {
		list, err := repo.ListPending(own.ctx, own.id, 100)
		if err != nil || len(list) != 2 {
			t.Fatalf("tenant %s lists %d DLQ records, want its own 2 (%v)", own.id, len(list), err)
		}
		for _, r := range list {
			if r.TenantID != own.id {
				t.Fatalf("tenant %s listed another tenant's DLQ record", own.id)
			}
		}
	}
	t.Cleanup(func() {
		for _, id := range ids {
			_, _ = pool.Exec(context.Background(), `DELETE FROM integration.dlq_records WHERE dlq_id = $1`, id)
		}
	})
}

// createInboundConnection is a connection owned by tenantID, in the given
// mode, with an ACTIVE PRODUCTION inbound endpoint. The secret columns hold
// synthetic placeholders: signature verification is the usecase's concern and
// is not exercised here.
func createInboundConnection(t *testing.T, pool *pgxpool.Pool, tenantID, mode string) (connectionID, endpointID string) {
	t.Helper()
	ctx := context.Background()
	conn := createAdapterConnector(t, pool, tenantID, "nexus")
	id, _, err := NewExtRepository(pool).CreateConnection(ctx, tenantID, Connection{
		ConnectorID: conn, ConnectionName: "isolation inbound", Environment: "PRODUCTION",
		ConnectionMode: mode, EndpointURL: "https://partner.invalid", Region: "us-east-1",
	})
	if err != nil {
		t.Fatalf("create connection: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO integration.inbound_webhook_endpoints
		    (connection_id, tenant_id, provider_name, signature_scheme, signature_header,
		     secret_ciphertext, secret_hash, environment)
		VALUES ($1, $2, 'nexus', 'ZOIKONEX_HMAC_V1', 'X-Signature', 'synthetic', 'synthetic', 'PRODUCTION')
		RETURNING endpoint_id`, id, tenantID).Scan(&endpointID); err != nil {
		t.Fatalf("create inbound endpoint: %v", err)
	}
	return id, endpointID
}

// Inbound webhooks: the tenant comes from the connection's binding or its
// registered routing keys, never from the payload alone, and deduplication is
// per connection (INT-WHK-005, migration 000015), not per tenant.
func TestTenantIsolationInboundWebhookResolutionAndDocumentedDedup(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	repo := NewInboundWebhookRepository(pool)
	partner, a, b := uuid.NewString(), uuid.NewString(), uuid.NewString()

	// Shared partner connection with one routing attribute and a value per tenant.
	shared, sharedEndpoint := createInboundConnection(t, pool, partner, "SHARED_PARTNER_MULTI_TENANT")
	for tenant, value := range map[string]string{a: "acct-a-synthetic", b: "acct-b-synthetic"} {
		if _, err := pool.Exec(ctx, `INSERT INTO integration.tenant_routing_keys (connection_id, tenant_id, routing_attribute, routing_value)
			VALUES ($1, $2, 'account_ref', $3)`, shared, tenant, value); err != nil {
			t.Fatalf("routing key: %v", err)
		}
	}
	ep, err := repo.FindEndpoint(ctx, shared, "PRODUCTION")
	if err != nil || ep.Mode != inboundwebhook.ModeSharedPartner || ep.RoutingAttribute != "account_ref" {
		t.Fatalf("shared endpoint = %+v, %v", ep, err)
	}
	routes, err := repo.RoutingKeys(ctx, shared)
	if err != nil || len(routes) != 2 {
		t.Fatalf("routing keys = %d, %v", len(routes), err)
	}
	for want, value := range map[string]string{a: "acct-a-synthetic", b: "acct-b-synthetic"} {
		if got, err := inboundwebhook.ResolveTenant(ep, value, "", routes); err != nil || got != want {
			t.Fatalf("routing value %s resolved to %q, %v; want %s", value, got, err, want)
		}
	}
	if got, err := inboundwebhook.ResolveTenant(ep, "acct-a-synthetic", b, routes); err == nil {
		t.Fatalf("a payload claiming tenant B on tenant A's routing value resolved to %s", got)
	}
	if got, err := inboundwebhook.ResolveTenant(ep, "acct-unknown", "", routes); err == nil {
		t.Fatalf("an unmapped routing value resolved to %s", got)
	}

	// Dedicated connection bound to tenant A: a payload naming tenant B is refused.
	dedicated, dedicatedEndpoint := createInboundConnection(t, pool, a, "DEDICATED_TENANT")
	dep, err := repo.FindEndpoint(ctx, dedicated, "PRODUCTION")
	if err != nil || dep.TenantID != a {
		t.Fatalf("dedicated endpoint = %+v, %v", dep, err)
	}
	if got, err := inboundwebhook.ResolveTenant(dep, "", b, nil); err == nil {
		t.Fatalf("a payload claiming tenant B on tenant A's dedicated connection resolved to %s", got)
	}
	if got, err := inboundwebhook.ResolveTenant(dep, "", "", nil); err != nil || got != a {
		t.Fatalf("tenant A's dedicated connection resolved to %q, %v", got, err)
	}

	// Documented deduplication: one provider event id is accepted once per
	// connection, whichever tenant it resolved to. On a different connection
	// the same id is a different event.
	eventID := "evt-synthetic-" + uuid.NewString()[:8]
	record := func(connection, endpoint, tenant string) error {
		_, err := repo.RecordEvent(ctx, inboundwebhook.ReceivedEvent{
			EndpointID: endpoint, ConnectionID: connection, TenantID: tenant, ProviderName: "nexus",
			ProviderEventID: eventID, ProviderEventType: "synthetic", Payload: []byte(`{}`),
		})
		return err
	}
	if err := record(shared, sharedEndpoint, a); err != nil {
		t.Fatalf("first event on the shared connection: %v", err)
	}
	if err := record(shared, sharedEndpoint, b); !errors.Is(err, inboundwebhook.ErrDuplicateEvent) {
		t.Fatalf("the same provider event id for tenant B on the same connection: %v, want ErrDuplicateEvent (INT-WHK-005)", err)
	}
	if err := record(dedicated, dedicatedEndpoint, a); err != nil {
		t.Fatalf("the same provider event id on another connection: %v", err)
	}
}
