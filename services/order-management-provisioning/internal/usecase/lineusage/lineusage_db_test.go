package lineusage_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/order-management-provisioning/internal/domain/lineaction"
	dom "zoikonex/order-management-provisioning/internal/domain/lineusage"
	pgstore "zoikonex/order-management-provisioning/internal/repository/postgres"
	uc "zoikonex/order-management-provisioning/internal/usecase/lineusage"
)

type gateway struct {
	brand string
	asked []string
	err   error
}

func (g *gateway) Configured(_, brand string) bool { return brand == g.brand }
func (g *gateway) LineUsage(_ context.Context, l *lineaction.Line) (*lineaction.Usage, error) {
	g.asked = append(g.asked, l.SIMID)
	return &lineaction.Usage{ReadAt: time.Now(), Allowances: []lineaction.Allowance{{Category: "DATA", ProviderReference: "P", Used: lineaction.Quantity{Amount: "1", Unit: "MB"}}}}, g.err
}

func TestDBEachLineIsReadOnceADay(t *testing.T) {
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
	sim := func(brand, status, number string) (id string) {
		t.Helper()
		if err := pool.QueryRow(ctx, `INSERT INTO ordering.sim_records (tenant_id, brand_id, iccid, sim_type, status, msisdn) VALUES ($1, $2, $3, 'ESIM', $4, $5) RETURNING sim_id::text`,
			tenant, brand, uuid.NewString(), status, number).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	const number = "2065550100"
	lines := 5
	for range lines {
		sim(brand, "ACTIVATED", number)
	}
	sim(brand, "SUSPENDED", number)
	sim(brand, "INVENTORY", "")
	sim(uuid.NewString(), "ACTIVATED", number) // a brand with no carrier connection
	now := time.Date(2027, 1, 5, 0, 30, 0, 0, time.UTC)
	g := &gateway{brand: brand}
	u := &uc.Usecase{Repo: pgstore.NewLineUsageRepository(pool), Gateway: g, Outbox: pgstore.NewOutboxRepository(pool),
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Now: func() time.Time { return now }, Pause: time.Millisecond}

	u.ReadDue(ctx)
	u.ReadDue(ctx)
	seen := map[string]bool{}
	for _, id := range g.asked {
		seen[id] = true
	}
	if len(g.asked) != lines || len(seen) != lines {
		t.Fatalf("%d calls for %d lines", len(g.asked), len(seen))
	}
	var events, numbers int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*), COUNT(*) FILTER (WHERE payload_json::text LIKE '%' || $3 || '%') FROM ordering.outbox WHERE event_type = $1 AND payload_json::text LIKE '%' || $2 || '%'`,
		dom.EventRead, tenant, number).Scan(&events, &numbers); err != nil || events != lines || numbers != 0 {
		t.Errorf("%d events, %d with a number, %v", events, numbers, err)
	}

	// A carrier that does not answer is left alone after three tries.
	now, g.asked, g.err = now.AddDate(0, 0, 1), nil, errors.New("no answer")
	u.ReadDue(ctx)
	if len(g.asked) != 3 {
		t.Errorf("%d calls to a carrier that is down", len(g.asked))
	}
}
