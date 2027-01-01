package lineallocation_test

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/zoiko/zoikonex/packages/platform/evidenceclient"

	"zoikonex/order-management-provisioning/internal/domain/activation"
	dom "zoikonex/order-management-provisioning/internal/domain/lineallocation"
	pgstore "zoikonex/order-management-provisioning/internal/repository/postgres"
	uc "zoikonex/order-management-provisioning/internal/usecase/lineallocation"
)

type ledger struct{ evidenceclient.NoOpClient }

func (*ledger) Append(context.Context, *evidenceclient.AppendRequest) (*evidenceclient.AppendResponse, error) {
	return &evidenceclient.AppendResponse{EvidenceID: uuid.NewString()}, nil
}

func TestDBInternalLines(t *testing.T) {
	dsn := os.Getenv("INTEGRATION_TEST_DSN")
	if dsn == "" {
		t.Skip("INTEGRATION_TEST_DSN not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	tenant, brand := uuid.NewString(), uuid.NewString()
	sim := func(brand, status string) (id string) {
		t.Helper()
		if err := pool.QueryRow(ctx, `INSERT INTO ordering.sim_records (tenant_id, brand_id, iccid, sim_type, status, msisdn)
			VALUES ($1, $2, $3, 'ESIM', $4, '') RETURNING sim_id::text`, tenant, brand, uuid.NewString(), status).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	repo := pgstore.NewLineAllocationRepository(pool)
	u := uc.New(uc.Deps{Repo: repo, Evidence: &ledger{}, Outbox: pgstore.NewOutboxRepository(pool), Tx: pgstore.NewTxManager(pool)})
	set := func(want error, c dom.Change) []dom.Line {
		t.Helper()
		c.Reason = "for the group"
		out, err := u.Set(ctx, tenant, brand, "agent", c)
		if !errors.Is(err, want) {
			t.Fatalf("got %v, want %v", err, want)
		}
		return out
	}
	p := func(s string) *string { return &s }
	a, b, stock, spare, foreign := sim(brand, "ACTIVATED"), sim(brand, "SUSPENDED"), sim(brand, "INVENTORY"), sim(brand, "ACTIVATED"), sim(uuid.NewString(), "ACTIVATED")

	if got := set(nil, dom.Change{SIMIDs: []string{a, b, a}, Company: p("Zoiko Group")}); len(got) != 2 || got[0].Use != "INT-UNASSIGNED" || got[1].Company != "Zoiko Group" {
		t.Fatalf("marked: %+v", got)
	}
	// One wrong line stops the whole change.
	set(dom.ErrNotFound, dom.Change{SIMIDs: []string{a, stock}, Use: p("INT-QA")})
	set(dom.ErrNotFound, dom.Change{SIMIDs: []string{a, foreign}, Use: p("INT-QA")})
	set(dom.ErrInvalid, dom.Change{SIMIDs: []string{a}, Use: p("STAFF")})
	for _, l := range set(nil, dom.Change{SIMIDs: []string{a}, Use: p("INT-SUPPORT"), AssignedUser: p("Desk 1")}) {
		if l.SIMID == a && (l.Use != "INT-SUPPORT" || l.Company != "Zoiko Group" || l.AssignedUser != "Desk 1") {
			t.Errorf("a change lost what was stored: %+v", l)
		}
	}

	figures := func(active, suspended, internal int64) {
		t.Helper()
		now := time.Now().UTC()
		f, err := pgstore.NewActivationRepository(pool).(interface {
			Figures(context.Context, string, string, time.Time, time.Time) (*activation.Figures, error)
		}).Figures(ctx, tenant, brand, now.AddDate(0, -1, 0), now)
		if err != nil || f.LinesActive != active || f.LinesSuspended != suspended || f.LinesInternal != internal || f.SIMsInStock != 1 {
			t.Fatalf("figures %+v %v", f, err)
		}
	}
	figures(1, 0, 2)
	if got := set(nil, dom.Change{SIMIDs: []string{b}, Remove: true}); len(got) != 1 {
		t.Errorf("after removing: %+v", got)
	}
	figures(1, 1, 1)

	// A new SIM keeps the mark, also one that was marked before.
	set(nil, dom.Change{SIMIDs: []string{spare}})
	set(nil, dom.Change{SIMIDs: []string{spare}, Remove: true})
	if m, err := repo.Move(ctx, tenant, a, spare, "agent"); err != nil || m == nil || m.SIMID != spare || m.Use != "INT-SUPPORT" {
		t.Errorf("moved: %+v %v", m, err)
	}
	if m, err := repo.Move(ctx, tenant, b, a, "agent"); err != nil || m != nil {
		t.Errorf("a customer's line has nothing to move: %+v %v", m, err)
	}
	var events, names int
	if err := pool.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE payload_json::text LIKE '%Desk 1%') FROM ordering.outbox
		WHERE event_type = $1 AND payload_json::text LIKE '%' || $2::text || '%'`, dom.EventChanged, tenant).Scan(&events, &names); err != nil || events != 6 || names != 0 {
		t.Errorf("%d events, %d with a person's name, %v", events, names, err)
	}
}
