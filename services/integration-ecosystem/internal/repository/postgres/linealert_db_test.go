package postgres

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"zoikonex/integration-ecosystem/internal/domain/linealert"
)

// Line alerts (migration 000038). Needs INTEGRATION_TEST_DSN migrated to the
// latest migration; skips without it.
func TestLineAlertsAreSentOnceAndForgetTheLine(t *testing.T) {
	pool := testPool(t)
	tenant := uuid.NewString()
	ctx := tenantCtx(tenant)
	conn := createTestConnector(t, pool, tenant)
	repo := NewLineAlertRepository(pool)

	a := &linealert.Alert{TenantID: tenant, ConnectorID: conn, RequestType: linealert.TypePortOut,
		SourceRef: uuid.NewString(), Decision: "7A", MSISDN: "6465550100", ICCID: "8901240187144820000", MSISDNLast4: "0100"}
	if created, err := repo.Enqueue(ctx, a); err != nil || !created || a.AlertID == "" {
		t.Fatalf("enqueue: %v %v", created, err)
	}
	dup := *a
	if created, err := repo.Enqueue(ctx, &dup); err != nil || created {
		t.Fatalf("the same request was queued twice: %v %v", created, err)
	}

	claimed, err := repo.Claim(ctx, 100)
	if err != nil {
		t.Fatal(err)
	}
	var mine *linealert.Alert
	for i := range claimed {
		if claimed[i].AlertID == a.AlertID {
			mine = &claimed[i]
		}
	}
	if mine == nil || mine.Status != linealert.StatusSending || mine.MSISDN != "6465550100" || mine.ICCID != a.ICCID {
		t.Fatalf("claimed %+v", mine)
	}
	again, _ := repo.Claim(ctx, 100)
	for _, x := range again {
		if x.AlertID == a.AlertID {
			t.Fatal("a claimed alert was claimed again")
		}
	}
	if err := repo.Finish(ctx, a.AlertID, linealert.StatusSent, uuid.NewString(), "", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := repo.Finish(ctx, a.AlertID, linealert.StatusSent, "", "", time.Now()); !errors.Is(err, linealert.ErrNotFound) {
		t.Fatalf("finished twice: %v", err)
	}
	list, err := repo.List(ctx, tenant, conn, 10)
	if err != nil || len(list) != 1 || list[0].Status != linealert.StatusSent || list[0].MSISDN != "" ||
		list[0].ICCID != "" || list[0].MSISDNLast4 != "0100" || list[0].SentAt == nil {
		t.Fatalf("after sending: %+v %v", list, err)
	}
	if other, _ := repo.List(tenantCtx(uuid.NewString()), uuid.NewString(), conn, 10); len(other) != 0 {
		t.Fatal("another tenant sees the alert")
	}
}

func TestLineAlertsLeftBehindAreRaisedNotResent(t *testing.T) {
	pool := testPool(t)
	tenant := uuid.NewString()
	ctx := tenantCtx(tenant)
	conn := createTestConnector(t, pool, tenant)
	repo := NewLineAlertRepository(pool)
	queue := func() *linealert.Alert {
		a := &linealert.Alert{TenantID: tenant, ConnectorID: conn, RequestType: linealert.TypeSIMChange,
			SourceRef: uuid.NewString(), MSISDN: "6465550100", ICCID: "8901", MSISDNLast4: "0100"}
		if _, err := repo.Enqueue(ctx, a); err != nil {
			t.Fatal(err)
		}
		return a
	}
	late := queue()
	if _, err := pool.Exec(context.Background(), `UPDATE integration.line_alerts SET created_at = now() - interval '2 minutes' WHERE alert_id = $1::uuid`, late.AlertID); err != nil {
		t.Fatal(err)
	}
	overdue, err := repo.Overdue(ctx, time.Now().Add(-linealert.DispatchTarget))
	if err != nil || !containsAlert(overdue, late.AlertID) {
		t.Fatalf("overdue %v %v", overdue, err)
	}
	if again, _ := repo.Overdue(ctx, time.Now().Add(-linealert.DispatchTarget)); containsAlert(again, late.AlertID) {
		t.Fatal("an overdue alert was raised twice")
	}

	stuck := queue()
	if _, err := pool.Exec(context.Background(), `UPDATE integration.line_alerts SET status = 'SENDING', updated_at = now() - interval '10 minutes' WHERE alert_id = $1::uuid`, stuck.AlertID); err != nil {
		t.Fatal(err)
	}
	abandoned, err := repo.Abandoned(ctx, time.Now().Add(-5*time.Minute))
	if err != nil || !containsAlert(abandoned, stuck.AlertID) {
		t.Fatalf("abandoned %v %v", abandoned, err)
	}
	for _, x := range abandoned {
		if x.AlertID == stuck.AlertID && (x.Status != linealert.StatusUnknown || x.MSISDN != "") {
			t.Fatalf("abandoned alert %+v", x)
		}
	}
}

func TestLineAlertSettingsAreVersioned(t *testing.T) {
	pool := testPool(t)
	tenant := uuid.NewString()
	ctx := tenantCtx(tenant)
	conn := createTestConnector(t, pool, tenant)
	repo := NewLineAlertRepository(pool)
	if _, err := repo.GetSettings(ctx, conn); !errors.Is(err, linealert.ErrNoSettings) {
		t.Fatalf("no settings yet: %v", err)
	}
	s := &linealert.Settings{ConnectorID: conn, TenantID: tenant, ServiceGrade: "SG1", Language: "ENGL",
		PortOutMessage: "port {last4}", SIMChangeMessage: "sim {last4}", UpdatedBy: "ops"}
	if err := repo.PutSettings(ctx, s); err != nil || s.Version != 1 {
		t.Fatalf("create: %v v%d", err, s.Version)
	}
	stale := *s
	s.ServiceGrade = "SG2"
	if err := repo.PutSettings(ctx, s); err != nil || s.Version != 2 {
		t.Fatalf("update: %v v%d", err, s.Version)
	}
	if err := repo.PutSettings(ctx, &stale); !errors.Is(err, linealert.ErrSettingsConflict) {
		t.Fatalf("stale update: %v", err)
	}
	fresh := &linealert.Settings{ConnectorID: conn, TenantID: tenant, ServiceGrade: "X", Language: "ENGL",
		PortOutMessage: "p {last4}", SIMChangeMessage: "s {last4}", UpdatedBy: "ops"}
	if err := repo.PutSettings(ctx, fresh); !errors.Is(err, linealert.ErrSettingsConflict) {
		t.Fatalf("second create: %v", err)
	}
	got, err := repo.GetSettings(ctx, conn)
	if err != nil || got.ServiceGrade != "SG2" || got.TenantID != tenant {
		t.Fatalf("%+v %v", got, err)
	}
}

func containsAlert(list []linealert.Alert, id string) bool {
	for _, a := range list {
		if a.AlertID == id {
			return true
		}
	}
	return false
}

// D08 A3.3 email fallback (migration 000039): claimed once, finished once, and
// only while the alert itself is still being sent.
func TestLineAlertEmailFallbackIsClaimedOnce(t *testing.T) {
	pool := testPool(t)
	tenant := uuid.NewString()
	ctx := tenantCtx(tenant)
	conn := createTestConnector(t, pool, tenant)
	repo := NewLineAlertRepository(pool)
	enqueue := func() string {
		a := &linealert.Alert{TenantID: tenant, ConnectorID: conn, RequestType: linealert.TypeSIMChange,
			SourceRef: uuid.NewString(), Decision: "ALLOWED", MSISDN: "6465550100", MSISDNLast4: "0100"}
		if _, err := repo.Enqueue(ctx, a); err != nil {
			t.Fatal(err)
		}
		return a.AlertID
	}
	failed, unavailable := enqueue(), enqueue()
	if _, err := repo.Claim(ctx, 100); err != nil {
		t.Fatal(err)
	}
	now := time.Now()

	if ok, err := repo.ClaimFallback(ctx, failed, now); err != nil || !ok {
		t.Fatalf("claim: %v %v", ok, err)
	}
	if ok, _ := repo.ClaimFallback(ctx, failed, now); ok {
		t.Fatal("the email fallback was claimed twice")
	}
	if err := repo.FinishFallback(ctx, failed, linealert.FallbackNotAvailable, "x", now); !errors.Is(err, linealert.ErrNotFound) {
		t.Fatalf("a claimed fallback was marked not available: %v", err)
	}
	if err := repo.FinishFallback(ctx, failed, linealert.FallbackSent, "Emailed o***@example.com", now); err != nil {
		t.Fatal(err)
	}
	if err := repo.FinishFallback(ctx, failed, linealert.FallbackFailed, "", now); !errors.Is(err, linealert.ErrNotFound) {
		t.Fatalf("finished twice: %v", err)
	}
	if err := repo.FinishFallback(ctx, unavailable, linealert.FallbackSent, "", now); !errors.Is(err, linealert.ErrNotFound) {
		t.Fatalf("an unclaimed fallback was marked sent: %v", err)
	}
	long := strings.Repeat("é", 600)
	if err := repo.FinishFallback(ctx, unavailable, linealert.FallbackNotAvailable, long, now); err != nil {
		t.Fatalf("not available (long detail): %v", err)
	}
	for _, id := range []string{failed, unavailable} {
		if err := repo.Finish(ctx, id, linealert.StatusFailed, "", "not delivered", now); err != nil {
			t.Fatal(err)
		}
	}
	list, err := repo.List(ctx, tenant, conn, 10)
	if err != nil || len(list) != 2 {
		t.Fatalf("list %v %v", len(list), err)
	}
	for _, a := range list {
		switch a.AlertID {
		case failed:
			if a.FallbackStatus != linealert.FallbackSent || a.FallbackDetail != "Emailed o***@example.com" || a.FallbackAt == nil {
				t.Fatalf("sent fallback %+v", a)
			}
		case unavailable:
			if a.FallbackStatus != linealert.FallbackNotAvailable || len([]rune(a.FallbackDetail)) != 500 {
				t.Fatalf("not available fallback %q %d", a.FallbackStatus, len([]rune(a.FallbackDetail)))
			}
		}
	}

	late := enqueue() // never claimed for sending: no fallback either
	if ok, _ := repo.ClaimFallback(ctx, late, now); ok {
		t.Fatal("a fallback was claimed for an alert not being sent")
	}
}

func TestLineAlertEmailSettingsAreVersioned(t *testing.T) {
	pool := testPool(t)
	tenant := uuid.NewString()
	ctx := tenantCtx(tenant)
	conn := createTestConnector(t, pool, tenant)
	repo := NewLineAlertRepository(pool)
	if _, err := repo.GetEmailSettings(ctx, conn); !errors.Is(err, linealert.ErrNoEmailSettings) {
		t.Fatalf("none yet: %v", err)
	}
	s := &linealert.EmailSettings{ConnectorID: conn, TenantID: tenant, PortOutSubject: "Port-out request",
		PortOutBody: "A port-out was asked for the line ending {last4}.", SIMChangeSubject: "SIM change",
		SIMChangeBody: "A SIM change was asked for the line ending {last4}.", UpdatedBy: "ops"}
	if err := repo.PutEmailSettings(ctx, s); err != nil || s.Version != 1 {
		t.Fatalf("create: %v v%d", err, s.Version)
	}
	stale := *s
	s.PortOutSubject = "Port-out request on your line"
	if err := repo.PutEmailSettings(ctx, s); err != nil || s.Version != 2 {
		t.Fatalf("update: %v v%d", err, s.Version)
	}
	if err := repo.PutEmailSettings(ctx, &stale); !errors.Is(err, linealert.ErrSettingsConflict) {
		t.Fatalf("stale update: %v", err)
	}
	again := *s
	again.Version = 0
	if err := repo.PutEmailSettings(ctx, &again); !errors.Is(err, linealert.ErrSettingsConflict) {
		t.Fatalf("second create: %v", err)
	}
	got, err := repo.GetEmailSettings(ctx, conn)
	if err != nil || got.PortOutSubject != "Port-out request on your line" || got.Version != 2 || got.TenantID != tenant {
		t.Fatalf("%+v %v", got, err)
	}
}

// Safe Connections (migration 000040): a withheld alert is finished and its
// number cleared like any other.
func TestLineAlertCanBeWithheld(t *testing.T) {
	pool := testPool(t)
	tenant := uuid.NewString()
	ctx := tenantCtx(tenant)
	conn := createTestConnector(t, pool, tenant)
	repo := NewLineAlertRepository(pool)
	a := &linealert.Alert{TenantID: tenant, ConnectorID: conn, RequestType: linealert.TypePortOut,
		SourceRef: uuid.NewString(), Decision: "7A", MSISDN: "6465550100", ICCID: "8901240187144820000", MSISDNLast4: "0100"}
	if _, err := repo.Enqueue(ctx, a); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Claim(ctx, 100); err != nil {
		t.Fatal(err)
	}
	if err := repo.Finish(ctx, a.AlertID, linealert.StatusWithheld, "", "Withheld: protected case.", time.Now()); err != nil {
		t.Fatalf("withhold: %v", err)
	}
	list, err := repo.List(ctx, tenant, conn, 10)
	if err != nil || len(list) != 1 || list[0].Status != linealert.StatusWithheld || list[0].MSISDN != "" || list[0].SentAt != nil {
		t.Fatalf("%+v %v", list, err)
	}
}
