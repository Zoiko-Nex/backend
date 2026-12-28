package postgres

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	domincident "zoikonex/integration-ecosystem/internal/domain/incident"
	"zoikonex/integration-ecosystem/internal/domain/invocation"
	domrecon "zoikonex/integration-ecosystem/internal/domain/reconciliation"
	"zoikonex/integration-ecosystem/internal/scheduler"
	recon "zoikonex/integration-ecosystem/internal/usecase/reconciliation"
)

// Database tests for #79 (PR #80): the incident workflow (migration 000028), the
// connector alert query, reconciliation exception transitions and the platform
// leg's unresolved checks. Like the other *_db_test.go files they need
// INTEGRATION_TEST_DSN pointing at a database migrated to at least 000028, and
// skip without it.

func cleanupIncidents(t *testing.T, pool *pgxpool.Pool, tenant string) {
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM integration.incidents WHERE tenant_id = $1::uuid`, tenant)
	})
}

func TestRaiseIncidentOnceSuppressesWhileOpen(t *testing.T) {
	pool := testPool(t)
	repo := NewExtRepository(pool)
	ctx := context.Background()
	tenant := uuid.NewString()
	cleanupIncidents(t, pool, tenant)

	opened, err := repo.RaiseIncidentOnce(ctx, tenant, "nexus", "P1", "Provider refused credentials — c (1)", "first")
	if err != nil || !opened {
		t.Fatalf("first raise = %v, %v", opened, err)
	}
	opened, err = repo.RaiseIncidentOnce(ctx, tenant, "nexus", "P1", "Provider refused credentials — c (1)", "second")
	if err != nil || opened {
		t.Fatalf("raise while open = %v, %v; want suppressed", opened, err)
	}
	// Another tenant with the same title is a different incident.
	other := uuid.NewString()
	cleanupIncidents(t, pool, other)
	if opened, err := repo.RaiseIncidentOnce(ctx, other, "nexus", "P1", "Provider refused credentials — c (1)", "x"); err != nil || !opened {
		t.Fatalf("other tenant suppressed: %v, %v", opened, err)
	}

	list, err := repo.ListIncidents(ctx, tenant, "OPEN", 10)
	if err != nil || len(list) != 1 {
		t.Fatalf("open incidents = %d, %v", len(list), err)
	}
	// Resolving re-arms the alert.
	if _, err := repo.TransitionIncident(ctx, tenant, list[0].IncidentID, "RESOLVED", "ops@example.test", "rotated"); err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if opened, err := repo.RaiseIncidentOnce(ctx, tenant, "nexus", "P1", "Provider refused credentials — c (1)", "again"); err != nil || !opened {
		t.Fatalf("raise after resolve = %v, %v; want a new incident", opened, err)
	}
}

// Two replicas evaluating the same window must open one incident, not two.
func TestRaiseIncidentOnceAcrossConcurrentCallers(t *testing.T) {
	pool := testPool(t)
	repo := NewExtRepository(pool)
	tenant := uuid.NewString()
	cleanupIncidents(t, pool, tenant)

	var wg sync.WaitGroup
	var mu sync.Mutex
	opened := 0
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, err := repo.RaiseIncidentOnce(context.Background(), tenant, "nexus", "P3", "Traffic reached the provider's rate limit — c (1)", "d")
			if err != nil {
				t.Error(err)
				return
			}
			if ok {
				mu.Lock()
				opened++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if opened != 1 {
		t.Fatalf("%d incidents opened by concurrent callers, want 1", opened)
	}
}

func TestIncidentTransitionsAreAttributedAndChecked(t *testing.T) {
	pool := testPool(t)
	repo := NewExtRepository(pool)
	ctx := context.Background()
	tenant := uuid.NewString()
	cleanupIncidents(t, pool, tenant)
	if _, err := repo.RaiseIncidentOnce(ctx, tenant, "nexus", "P1", "t", "d"); err != nil {
		t.Fatal(err)
	}
	list, _ := repo.ListIncidents(ctx, tenant, "", 10)
	id := list[0].IncidentID

	inc, err := repo.TransitionIncident(ctx, tenant, id, "INVESTIGATING", "a@example.test", "")
	if err != nil || inc.Owner != "a@example.test" || inc.UpdatedBy != "a@example.test" || inc.UpdatedAt == nil {
		t.Fatalf("investigate = %+v, %v", inc, err)
	}
	if _, err := repo.TransitionIncident(ctx, tenant, id, "CLOSED", "a@example.test", ""); !errors.Is(err, domincident.ErrTransition) {
		t.Fatalf("close before resolve = %v, want ErrTransition", err)
	}
	if _, err := repo.TransitionIncident(ctx, tenant, id, "RESOLVED", "b@example.test", " "); !errors.Is(err, domincident.ErrResolutionNote) {
		t.Fatalf("resolve without note = %v", err)
	}
	inc, err = repo.TransitionIncident(ctx, tenant, id, "RESOLVED", "b@example.test", "logins succeed after rotation")
	if err != nil || inc.ResolvedBy != "b@example.test" || inc.ResolvedAt == nil ||
		inc.ResolutionNote != "logins succeed after rotation" || inc.Owner != "a@example.test" {
		t.Fatalf("resolve = %+v, %v", inc, err)
	}
	inc, err = repo.TransitionIncident(ctx, tenant, id, "CLOSED", "c@example.test", "")
	if err != nil || inc.Status != "CLOSED" || inc.ResolvedBy != "b@example.test" || inc.UpdatedBy != "c@example.test" {
		t.Fatalf("close = %+v, %v", inc, err)
	}

	// Another tenant cannot see or move it.
	if _, err := repo.TransitionIncident(ctx, uuid.NewString(), id, "INVESTIGATING", "x", ""); !errors.Is(err, ErrIncidentNotFound) {
		t.Fatalf("cross-tenant transition = %v, want not found", err)
	}
}

func TestConnectorSignalsCountsEachSignal(t *testing.T) {
	pool := testPool(t)
	repo := NewExtRepository(pool)
	ledger := NewInvocationRepository(pool)
	tenant := uuid.NewString()
	ctx := tenantCtx(tenant)
	connector := createTestConnector(t, pool, tenant)
	now := time.Now().UTC()
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM integration.connector_invocations WHERE tenant_id = $1::uuid`, tenant)
	})

	rec := func(outcome string, status int, class, summary string) {
		t.Helper()
		r := &invocation.Record{
			InvocationID: uuid.NewString(), ConnectorID: connector, TenantID: tenant,
			DataResidencyRegion: "us-east-1", OperationName: "nexus_subscriber_information",
			ProviderName: "nexus", HTTPMethod: "POST", RequestURL: "https://nexus.invalid/x",
			ResponseStatus: status, Attempts: 1, Outcome: outcome, ErrorSummary: summary,
			ProviderResultClass: class, CreatedAt: now,
		}
		if err := ledger.Create(ctx, r); err != nil {
			t.Fatalf("record %s: %v", outcome, err)
		}
	}
	rec(invocation.OutcomeRateLimited, 0, "", "rate policy")
	rec(invocation.OutcomeRateLimited, 0, "", "rate policy")
	rec(invocation.OutcomeProviderError, 429, "", "provider returned 429")
	rec(invocation.OutcomeProviderRejected, 200, "RATE_LIMITED", "")
	rec(invocation.OutcomeRejected, 0, "", "login to nexus failed: 401")
	rec(invocation.OutcomeProviderError, 401, "", "provider returned 401")
	rec(invocation.OutcomeOutcomeUnknown, 200, "UNMAPPED", "")
	rec(invocation.OutcomeSuccess, 200, "SUCCESS", "")
	rec(invocation.OutcomeRejected, 0, "", fmt.Errorf(invocation.ProviderSuspendedFormat, errors.New(invocation.ProviderSuspendedMessage), "OPEN").Error())
	rec(invocation.OutcomeRejected, 0, "", fmt.Errorf(invocation.ProviderSuspendedFormat, errors.New(invocation.ProviderSuspendedMessage), "HALF_OPEN").Error())
	rec(invocation.OutcomeRejected, 0, "", fmt.Errorf(invocation.ProviderSuspendedFormat, errors.New(invocation.ProviderSuspendedMessage), "CLOSED").Error())

	all, err := repo.ConnectorSignals(context.Background(), now.Add(-time.Minute), now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	var got *scheduler.ConnectorSignals
	for i := range all {
		if all[i].TenantID == tenant && all[i].ConnectorID == connector {
			got = &all[i]
		}
	}
	if got == nil {
		t.Fatal("connector with signals not returned")
	}
	if got.LimiterRefusals != 2 || got.ProviderThrottled != 2 || got.AuthFailures != 2 || got.Unmapped != 1 ||
		got.BreakerOpen != 2 || got.BulkheadFull != 1 {
		t.Fatalf("signals = %+v", *got)
	}
	if got.ProviderName != "nexus" || got.ConnectorName == "" {
		t.Fatalf("connector identity = %q / %q", got.ProviderName, got.ConnectorName)
	}
}

// createTestRun inserts a profile and a run for exceptions to hang off.
func createTestRun(t *testing.T, pool *pgxpool.Pool, tenant string) (profileID, runID string) {
	t.Helper()
	ctx := context.Background()
	profileID, runID = uuid.NewString(), uuid.NewString()
	if _, err := pool.Exec(ctx, `
		INSERT INTO integration.reconciliation_profiles (profile_id, tenant_id, domain_name, partner_name)
		VALUES ($1::uuid, $2::uuid, 'provisioning', 'nexus')`, profileID, tenant); err != nil {
		t.Fatalf("create profile: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO integration.reconciliation_runs (run_id, profile_id, tenant_id, period_start, period_end)
		VALUES ($1::uuid, $2::uuid, $3::uuid, NOW() - INTERVAL '1 hour', NOW())`, runID, profileID, tenant); err != nil {
		t.Fatalf("create run: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM integration.reconciliation_profiles WHERE profile_id = $1::uuid`, profileID)
	})
	return profileID, runID
}

func TestReconciliationExceptionWorkflow(t *testing.T) {
	pool := testPool(t)
	repo := NewExtRepository(pool)
	exceptions := NewExceptionRepository(pool)
	ctx := context.Background()
	tenant := uuid.NewString()
	profile, run := createTestRun(t, pool, tenant)

	e := unsettledClaimException(uuid.NewString(), "key-1", time.Now().Add(-2*time.Hour))
	if err := exceptions.RecordException(ctx, run, profile, tenant, e); err != nil {
		t.Fatal(err)
	}
	list, err := repo.ListReconciliationExceptions(ctx, tenant, "OPEN", "P1", 10)
	if err != nil || len(list) != 1 || list[0].SubjectReference != e.SubjectReference {
		t.Fatalf("list = %+v, %v", list, err)
	}
	id := list[0].ExceptionID

	got, err := repo.TransitionReconciliationException(ctx, tenant, id, "INVESTIGATING", "a@example.test", "")
	if err != nil || got.Owner != "a@example.test" {
		t.Fatalf("investigate = %+v, %v", got, err)
	}
	if _, err := repo.TransitionReconciliationException(ctx, tenant, id, "WRITTEN_OFF", "a@example.test", "x"); !errors.Is(err, domrecon.ErrExceptionTransition) {
		t.Fatalf("write-off = %v, want refused", err)
	}
	got, err = repo.TransitionReconciliationException(ctx, tenant, id, "RESOLVED", "b@example.test", "Nexus shows the line active; recorded")
	if err != nil || got.ResolvedBy != "b@example.test" || got.ResolvedAt == nil || got.Owner != "a@example.test" {
		t.Fatalf("resolve = %+v, %v", got, err)
	}
	if _, err := repo.TransitionReconciliationException(ctx, uuid.NewString(), id, "INVESTIGATING", "x", ""); !errors.Is(err, ErrExceptionNotFound) {
		t.Fatalf("cross-tenant transition = %v", err)
	}
}

// The platform leg finds Nexus OUTCOME_UNKNOWN writes and stuck claims in its
// aged window, and ignores what a final callback has settled.
func TestPlatformLegFindsUnresolvedWritesAndStuckClaims(t *testing.T) {
	pool := testPool(t)
	legs := NewPlatformLegSource(pool)
	ledger := NewInvocationRepository(pool)
	tenant := uuid.NewString()
	ctx := tenantCtx(tenant)
	connector := createTestConnector(t, pool, tenant)
	twoHoursAgo := time.Now().UTC().Add(-2 * time.Hour)

	write := func(outcome string) string {
		t.Helper()
		r := &invocation.Record{
			InvocationID: uuid.NewString(), ConnectorID: connector, TenantID: tenant,
			DataResidencyRegion: "us-east-1", OperationName: "nexus_subscriber_activate",
			ProviderName: "nexus", HTTPMethod: "POST", RequestURL: "https://nexus.invalid/a",
			Attempts: 1, Outcome: outcome, IdempotencyKey: uuid.NewString(), CreatedAt: twoHoursAgo,
		}
		if err := ledger.Create(ctx, r); err != nil {
			t.Fatal(err)
		}
		return r.InvocationID
	}
	unknown := write(invocation.OutcomeOutcomeUnknown)
	settled := write(invocation.OutcomeOutcomeUnknown)
	timeout := write(invocation.OutcomeTimeout)
	write(invocation.OutcomeSuccess)
	if _, err := pool.Exec(context.Background(), `
		UPDATE integration.connector_invocations
		   SET completed_outcome = 'SUCCESS', completion_final = TRUE, completed_at = NOW()
		 WHERE invocation_id = $1::uuid`, settled); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(context.Background(), `
		INSERT INTO integration.invocation_idempotency_keys
		    (tenant_id, connector_id, idempotency_key, request_fingerprint, state, created_at)
		VALUES ($1::uuid, $2::uuid, 'stuck-key', repeat('a', 64), 'IN_FLIGHT', $3)`,
		tenant, connector, twoHoursAgo); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM integration.invocation_idempotency_keys WHERE tenant_id = $1::uuid`, tenant)
		_, _ = pool.Exec(context.Background(), `DELETE FROM integration.connector_invocations WHERE tenant_id = $1::uuid`, tenant)
	})

	// A run whose period ends now judges [now-2h-grace, now-grace).
	now := time.Now().UTC()
	data, err := legs.Fetch(context.Background(), scheduler.ProfileDef{TenantID: tenant}, now.Add(-2*time.Hour), now)
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, e := range data.Exceptions {
		if e.Type == recon.ExceptionUnresolvedOutcome {
			found[e.SubjectReference] = true
		}
	}
	if !found[unknown] || !found[timeout] {
		t.Errorf("unresolved writes not reported: %v", found)
	}
	if found[settled] {
		t.Error("a write settled by a final callback was reported")
	}
	if !found["claim:"+connector+":stuck-key"] {
		t.Errorf("stuck claim not reported: %v", found)
	}
	if len(found) != 3 {
		t.Errorf("reported %d unresolved items, want 3: %v", len(found), found)
	}
}

// Opening and moving an incident each write their event in the same
// transaction, under the incident's own tenant — that is what on-call routing
// consumes.
func TestIncidentEventsAreWrittenToTheOutbox(t *testing.T) {
	pool := testPool(t)
	repo := NewExtRepository(pool)
	ctx := context.Background()
	tenant := uuid.NewString()
	cleanupIncidents(t, pool, tenant)

	if _, err := repo.RaiseIncidentOnce(ctx, tenant, "nexus", "P1", "evented", "d"); err != nil {
		t.Fatal(err)
	}
	list, _ := repo.ListIncidents(ctx, tenant, "", 10)
	id := list[0].IncidentID
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM integration.outbox WHERE aggregate_id = $1::uuid`, id)
	})
	if _, err := repo.TransitionIncident(ctx, tenant, id, "INVESTIGATING", "a@example.test", ""); err != nil {
		t.Fatal(err)
	}

	rows, err := pool.Query(ctx, `
		SELECT event_type, payload_json->>'tenant_id', payload_json->'payload'->>'incident_id'
		  FROM integration.outbox WHERE aggregate_id = $1::uuid ORDER BY created_at`, id)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var events []string
	for rows.Next() {
		var name, envTenant, payloadID string
		if err := rows.Scan(&name, &envTenant, &payloadID); err != nil {
			t.Fatal(err)
		}
		if envTenant != tenant || payloadID != id {
			t.Errorf("%s carries tenant %s / incident %s", name, envTenant, payloadID)
		}
		events = append(events, name)
	}
	want := []string{"integration.incident.opened.v1", "integration.incident.status_changed.v1"}
	if len(events) != 2 || events[0] != want[0] || events[1] != want[1] {
		t.Fatalf("outbox events = %v, want %v", events, want)
	}
}

// The file alarms (#192) check every tenant's usable connectors of a provider,
// and must know a lasting problem was already reported after it is resolved.
func TestFileAlarmQueries(t *testing.T) {
	pool := testPool(t)
	repo := NewExtRepository(pool)
	ctx := context.Background()
	tenant, other := uuid.NewString(), uuid.NewString()
	cleanupIncidents(t, pool, tenant)
	usable, suspended := createTestConnector(t, pool, tenant), createTestConnector(t, pool, other)
	if _, err := pool.Exec(ctx, `UPDATE integration.connectors SET status = 'SUSPENDED' WHERE connector_id = $1::uuid`, suspended); err != nil {
		t.Fatal(err)
	}
	conns, err := repo.ConnectorsOfProvider(ctx, "MVNE_PLATFORM", "nexus")
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]string{}
	for _, c := range conns {
		found[c.ConnectorID] = c.TenantID
	}
	if _, ok := found[suspended]; ok || found[usable] != tenant {
		t.Fatalf("listed %v: want the usable connector with its tenant and not the suspended one", found)
	}

	const title = "Daily line report missing for 2026-12-25 — c (1)"
	recorded := func(tenantID string) bool {
		ok, err := repo.IncidentRecorded(ctx, tenantID, "mvnoc_sftp", title)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if recorded(tenant) {
		t.Fatal("recorded before it was raised")
	}
	if _, err := repo.RaiseIncidentOnce(ctx, tenant, "mvnoc_sftp", "P3", title, "d"); err != nil {
		t.Fatal(err)
	}
	list, err := repo.ListIncidents(ctx, tenant, "OPEN", 10)
	if err != nil || len(list) != 1 {
		t.Fatalf("open incidents = %d, %v", len(list), err)
	}
	if _, err := repo.TransitionIncident(ctx, tenant, list[0].IncidentID, "RESOLVED", "ops@example.test", "asked MVNO-C"); err != nil {
		t.Fatal(err)
	}
	if !recorded(tenant) || recorded(other) {
		t.Fatal("a resolved incident must stay recorded, for its own tenant only")
	}
}
