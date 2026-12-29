package postgres

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	lp "zoikonex/customer-account/internal/domain/lineprotection"
	sc "zoikonex/customer-account/internal/domain/safeconnections"
)

// Safe Connections cases (migration 000009). Needs INTEGRATION_TEST_DSN.
func TestSafeConnectionsCases(t *testing.T) {
	pool := testPool(t)
	repo := NewSafeConnectionsRepository(pool)
	ctx := context.Background()
	tenant := uuid.NewString()
	t.Cleanup(func() {
		c := context.Background()
		_, _ = pool.Exec(c, `DELETE FROM customer.safe_connections_case_lines WHERE tenant_id = $1`, tenant)
		_, _ = pool.Exec(c, `DELETE FROM customer.safe_connections_cases WHERE tenant_id = $1`, tenant)
	})
	received := time.Now().UTC().Add(-time.Hour).Truncate(time.Microsecond)
	open := func(due time.Time) *sc.Case {
		c := &sc.Case{TenantID: tenant, Status: sc.StatusReceived, AuthStatus: sc.AuthPending, HandledBy: "handler",
			Lines:      []sc.Line{{MSISDN: "6465550100", Role: sc.RoleSurvivor}, {MSISDN: "6465550101", Role: sc.RoleAbuser}},
			Checklist:  sc.Checklist{ReliefRequested: true, NamesProvided: true, ContactMethod: "SMS", ContactLanguage: "es"},
			ReceivedAt: received, DueAt: due, DisposeAfter: received.Add(sc.DisposalAfter)}
		if err := repo.Create(ctx, c); err != nil || c.CaseID == "" || c.Version != 1 {
			t.Fatalf("create: %v", err)
		}
		return c
	}
	later := open(received.Add(48 * time.Hour))
	sooner := open(received.Add(24 * time.Hour))

	got, err := repo.Get(ctx, tenant, later.CaseID)
	if err != nil || got == nil || len(got.Lines) != 2 || got.Checklist.ContactLanguage != "es" || !got.ReceivedAt.Equal(received) {
		t.Fatalf("get %+v %v", got, err)
	}
	if other, _ := repo.Get(ctx, uuid.NewString(), later.CaseID); other != nil {
		t.Fatal("another tenant reads the case")
	}
	list, err := repo.ListOpen(ctx, tenant, 10)
	if err != nil || len(list) != 2 || list[0].CaseID != sooner.CaseID || len(list[1].Lines) != 2 {
		t.Fatalf("list (nearest deadline first) %+v %v", list, err)
	}

	got.Checklist.EvidenceType, got.Status = "POLICE_REPORT", sc.StatusComplete
	now := time.Now().UTC()
	got.CompletedAt = &now
	stale := *got
	if err := repo.Update(ctx, got); err != nil || got.Version != 2 {
		t.Fatalf("update: %v v%d", err, got.Version)
	}
	if err := repo.Update(ctx, &stale); !errors.Is(err, sc.ErrVersionConflict) {
		t.Fatalf("stale update: %v", err)
	}
	if err := repo.SetEvidenceID(ctx, tenant, got.CaseID, uuid.NewString()); err != nil {
		t.Fatal(err)
	}

	// Disposal clears the detail and the lines and keeps the verification record.
	if _, err := pool.Exec(ctx, `UPDATE customer.safe_connections_cases SET dispose_after = now() - interval '1 minute'
		WHERE case_id = $1`, got.CaseID); err != nil {
		t.Fatal(err)
	}
	done, err := repo.DisposeDue(ctx, time.Now().UTC(), 100)
	found := false
	for _, d := range done {
		found = found || d.CaseID == got.CaseID
	}
	if err != nil || !found {
		t.Fatalf("disposed %+v %v", done, err)
	}
	after, _ := repo.Get(ctx, tenant, got.CaseID)
	if after.DisposedAt == nil || len(after.Lines) != 0 || after.Checklist.NamesProvided || after.Checklist.EvidenceType != "" ||
		after.Status != sc.StatusComplete || after.CompletedAt == nil {
		t.Fatalf("after disposal %+v", after)
	}
	if err := repo.Update(ctx, after); !errors.Is(err, sc.ErrVersionConflict) {
		t.Fatalf("a disposed case was updated: %v", err)
	}
	if again, _ := repo.DisposeDue(ctx, time.Now().UTC(), 100); len(again) != 0 {
		for _, d := range again {
			if d.CaseID == got.CaseID {
				t.Fatal("disposed twice")
			}
		}
	}
	if kept, _ := repo.Get(ctx, tenant, sooner.CaseID); kept.DisposedAt != nil || len(kept.Lines) != 2 {
		t.Fatal("a case not yet due was disposed")
	}
}

// The account lock and its exceptions as ActiveLine reads them (migration
// 000010). Needs INTEGRATION_TEST_DSN.
func TestSafeConnectionsAccountLock(t *testing.T) {
	pool := testPool(t)
	cases, lines := NewSafeConnectionsRepository(pool), NewLineProtectionRepository(pool)
	ctx := context.Background()
	tenant, brand := uuid.NewString(), uuid.NewString()
	acct := seedAccount(t, pool, tenant, brand, "SC-"+tenant[:8], "10001")
	other := seedAccount(t, pool, tenant, brand, "SX-"+tenant[:8], "10001")
	t.Cleanup(func() {
		c := context.Background()
		_, _ = pool.Exec(c, `DELETE FROM customer.safe_connections_case_lines WHERE tenant_id = $1`, tenant)
		_, _ = pool.Exec(c, `DELETE FROM customer.safe_connections_cases WHERE tenant_id = $1`, tenant)
	})
	const survivor, unnamed, elsewhere = "6465550100", "6465550105", "6465550109"
	for n, a := range map[string]string{survivor: acct, unnamed: acct, elsewhere: other} {
		if err := lines.CreateProtection(ctx, &lp.Protection{TenantID: tenant, BrandID: brand, AccountID: a, MSISDN: n, CreatedBy: "t", UpdatedBy: "t"}); err != nil {
			t.Fatal(err)
		}
	}
	want := func(step, msisdn string, w lp.Separation) {
		t.Helper()
		l, err := lines.ActiveLine(ctx, tenant, msisdn)
		if err != nil || l == nil {
			t.Fatalf("%s: %v", step, err)
		}
		if l.Separation != w {
			t.Errorf("%s: %s has %+v, want %+v", step, msisdn, l.Separation, w)
		}
	}
	// The same lock as closing an account and cancelling an unregistered line see it.
	wantLocks := func(step string, acctLocked, any bool) {
		t.Helper()
		a, err1 := lines.AccountLocked(ctx, tenant, acct)
		o, err2 := lines.AccountLocked(ctx, tenant, other)
		x, err3 := lines.AnyAccountLocked(ctx, tenant)
		if err := errors.Join(err1, err2, err3); err != nil {
			t.Fatalf("%s: %v", step, err)
		}
		if a != acctLocked || o || x != any {
			t.Errorf("%s: account locked %v, other account %v, any %v", step, a, o, x)
		}
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	c := &sc.Case{TenantID: tenant, Status: sc.StatusReceived, AuthStatus: sc.AuthPending, HandledBy: "handler",
		Lines: []sc.Line{{MSISDN: survivor, Role: sc.RoleSurvivor, SIMChangeRequested: true}}, ReceivedAt: now,
		DueAt: now.Add(time.Hour), DisposeAfter: now.Add(sc.DisposalAfter)}
	if err := cases.Create(ctx, c); err != nil {
		t.Fatal(err)
	}
	want("incomplete request", survivor, lp.Separation{})
	wantLocks("incomplete request", false, false)

	c.Status, c.CompletedAt = sc.StatusComplete, &now
	if err := cases.Update(ctx, c); err != nil {
		t.Fatal(err)
	}
	want("complete, survivor not verified", survivor, lp.Separation{AccountLocked: true})
	want("a line the request does not name", unnamed, lp.Separation{AccountLocked: true})
	want("another account", elsewhere, lp.Separation{})
	wantLocks("complete", true, true)

	c.AuthStatus, c.AuthMethod = sc.AuthVerified, "LINE_USER_CHECK"
	c.Lines[0].PortOutRequested, c.Lines[0].CancellationRequested = true, true
	if err := cases.Update(ctx, c); err != nil {
		t.Fatal(err)
	}
	want("verified", survivor, lp.Separation{AccountLocked: true, SIMChangeRequested: true, PortOutRequested: true, CancellationRequested: true})
	want("verified, a line the request does not name", unnamed, lp.Separation{AccountLocked: true})

	risk, err := cases.ListAtRisk(ctx, now.Add(2*time.Hour), 100)
	found := false
	for _, r := range risk {
		found = found || (r.CaseID == c.CaseID && r.TenantID == tenant && r.Open())
	}
	if err != nil || !found {
		t.Errorf("at risk %+v %v", risk, err)
	}

	c.Status, c.ClosedAt = sc.StatusSeparated, &now
	if err := cases.Update(ctx, c); err != nil {
		t.Fatal(err)
	}
	want("closed", survivor, lp.Separation{})
	want("closed, a line the request does not name", unnamed, lp.Separation{})
	wantLocks("closed", false, false)

	// A cancellation check is stored under its own type (migration 000011).
	rec := &lp.RequestRecord{RequestType: lp.TypeCancellation, TenantID: tenant, MSISDN: survivor,
		AnsweredCode: lp.AnswerAllowed, Reason: lp.ReasonApproved, ReviewStatus: lp.ReviewNone}
	if err := lines.RecordRequest(ctx, rec); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM customer.protection_requests WHERE tenant_id = $1`, tenant)
	})
	if got, err := lines.GetRequest(ctx, tenant, rec.RequestID); err != nil || got == nil || got.RequestType != lp.TypeCancellation {
		t.Errorf("stored %+v, %v", got, err)
	}
}

// Closed cases are listed until disposal, and a law enforcement request holds
// disposal back to its date (migration 000012). Needs INTEGRATION_TEST_DSN.
func TestSafeConnectionsRetention(t *testing.T) {
	pool := testPool(t)
	repo := NewSafeConnectionsRepository(pool)
	ctx := context.Background()
	tenant := uuid.NewString()
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM customer.safe_connections_cases WHERE tenant_id = $1`, tenant)
	})
	now := time.Now().UTC().Truncate(time.Microsecond)
	received := now.Add(-sc.DisposalAfter - time.Hour)
	c := &sc.Case{TenantID: tenant, Status: sc.StatusReceived, AuthStatus: sc.AuthPending, HandledBy: "handler",
		ReceivedAt: received, DueAt: received.Add(time.Hour), DisposeAfter: received.Add(sc.DisposalAfter)}
	if err := repo.Create(ctx, c); err != nil {
		t.Fatal(err)
	}
	closed := func() int {
		list, err := repo.ListClosed(ctx, tenant, 10)
		if err != nil {
			t.Fatal(err)
		}
		return len(list)
	}
	if closed() != 0 {
		t.Fatal("an open case is listed as closed")
	}
	until := now.Add(time.Hour)
	c.Status, c.ClosedAt, c.RetainUntil, c.RetentionRef = sc.StatusWithdrawn, &now, &until, "LE-1"
	if err := repo.Update(ctx, c); err != nil {
		t.Fatal(err)
	}
	if got, err := repo.Get(ctx, tenant, c.CaseID); err != nil || got.RetainUntil == nil || !got.RetainUntil.Equal(until) || got.RetentionRef != "LE-1" {
		t.Fatalf("stored %+v %v", got, err)
	}
	disposed := func(at time.Time) bool {
		done, err := repo.DisposeDue(ctx, at, 100)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range done {
			if d.CaseID == c.CaseID {
				return true
			}
		}
		return false
	}
	if disposed(now) || closed() != 1 {
		t.Fatal("a retained case was disposed of or not listed")
	}
	if !disposed(until) || closed() != 0 {
		t.Fatal("not disposed of at retain_until, or still listed")
	}
}
