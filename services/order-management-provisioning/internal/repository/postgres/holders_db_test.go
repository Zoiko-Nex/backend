package postgres

import (
	"context"
	"fmt"
	"math/rand"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Whose SIM, line or order it is, for the customer search. Needs
// INTEGRATION_TEST_DSN; skips without it.
func TestHolders(t *testing.T) {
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
	tenant := uuid.NewString()
	sim := func(status, msisdn string, customer any) string {
		t.Helper()
		iccid := fmt.Sprintf("8901240198%09d", rand.Int63n(1e9))
		if _, err := pool.Exec(ctx, `INSERT INTO ordering.sim_records (tenant_id, brand_id, iccid, sim_type, status, msisdn, assigned_customer_id)
			VALUES ($1, $2, $3, 'ESIM', $4, $5, $6)`, tenant, uuid.NewString(), iccid, status, msisdn, customer); err != nil {
			t.Fatal(err)
		}
		return iccid
	}
	now, before := uuid.NewString(), uuid.NewString()
	live := sim("ACTIVATED", "16465550100", now)
	old := sim("TERMINATED", "16465550100", before)
	stock := sim("INVENTORY", "", nil)
	order := uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO ordering.orders (order_id, tenant_id, brand_id, customer_id, account_id, order_type, status, catalog_version_id, currency_code)
		VALUES ($1, $2, $3, $4, $5, 'NEW_SERVICE', 'PENDING', 'v1', 'USD')`, order, tenant, uuid.NewString(), now, uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	r := NewSIMRepository(pool)
	for _, c := range []struct{ tenant, by, value, want string }{
		{tenant, "SIM", live, now},
		{tenant, "SIM", old, before},
		{tenant, "SIM", stock, ""},
		{tenant, "PHONE", "6465550100", now}, // the number's earlier holder is not shown
		{tenant, "PHONE", "16465550100", now},
		{tenant, "PHONE", "5550100", ""},
		{tenant, "ORDER", order, now},
		{tenant, "ORDER", "no-such-order", ""},
		{uuid.NewString(), "SIM", live, ""},
		{uuid.NewString(), "ORDER", order, ""},
	} {
		got, err := r.Holders(ctx, c.tenant, c.by, c.value)
		if err != nil {
			t.Fatalf("%s: %v", c.by, err)
		}
		if (c.want == "" && len(got) != 0) || (c.want != "" && (len(got) != 1 || got[0] != c.want)) {
			t.Errorf("%s: got %v, want %q", c.by, got, c.want)
		}
	}
}
