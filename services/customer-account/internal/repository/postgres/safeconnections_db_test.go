package postgres

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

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
