package postgres

import (
	"context"
	"errors"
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
