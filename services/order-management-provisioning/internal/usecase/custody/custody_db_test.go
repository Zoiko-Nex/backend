//go:build integration

package custody

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/order-management-provisioning/internal/domain/activation"
	pgstore "zoikonex/order-management-provisioning/internal/repository/postgres"
)

// Custody against PostgreSQL (migration 000010) and the real SIM reservation:
// a LOST SIM is never reserved. Runs in the OMP PostgreSQL CI job
// (OMP_INTEGRATION_DSN, -tags integration), which fails on a skip.
func TestIntegrationALostSIMIsNeverReserved(t *testing.T) {
	dsn := os.Getenv("OMP_INTEGRATION_DSN")
	if dsn == "" {
		t.Skip("OMP_INTEGRATION_DSN not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	tenant, brand := uuid.NewString(), uuid.NewString()
	prefix := fmt.Sprintf("8901240197%08d", rand.Intn(100000000))
	older, newer := prefix+"01", prefix+"02"
	for i, iccid := range []string{older, newer} {
		if _, err := pool.Exec(ctx, `INSERT INTO ordering.sim_records (tenant_id, brand_id, iccid, sim_type, status,
			provider_verification, created_at) VALUES ($1::uuid, $2::uuid, $3, 'PHYSICAL', 'INVENTORY', 'VERIFIED',
			NOW() - make_interval(hours => $4))`, tenant, brand, iccid, 10-i); err != nil {
			t.Fatal(err)
		}
	}
	u := New(pgstore.NewCustodyRepository(pool), pgstore.NewOutboxRepository(pool), pgstore.NewTxManager(pool))
	out, err := u.Record(ctx, tenant, brand, "stock-count-2026-12-19", "ops@x", []Change{
		{ICCID: older, CustodyState: "LOST", Reason: "not on the shelf at the stock count"},
		{ICCID: newer, CustodyState: "IN_STOCK", Location: "Warehouse A", Reason: "counted"},
		{ICCID: newer, CustodyState: "RETIRED"}, // no reason
		{ICCID: prefix + "99", CustodyState: "IN_STOCK", Reason: "x"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !out[0].Applied || !out[1].Applied || out[2].Applied || out[3].Applied || out[3].Refusal == "" {
		t.Fatalf("outcomes %+v", out)
	}

	reserve := func(iccid string) (*activation.ReservedSIM, error) {
		return pgstore.NewActivationRepository(pool).ReserveSIM(ctx, activation.SIMReservation{
			TenantID: tenant, BrandID: brand, SIMType: "PHYSICAL", ICCID: iccid, OrderID: uuid.NewString(),
			ProvisioningID: uuid.NewString(), CustomerID: uuid.NewString(), AccountID: uuid.NewString(), Actor: "test"})
	}
	if _, err := reserve(older); !errors.Is(err, activation.ErrSIMNotAvailable) {
		t.Fatalf("a LOST SIM named by the customer was reserved: %v", err)
	}
	got, err := reserve("")
	if err != nil || got.ICCID != newer {
		t.Fatalf("reserved %+v %v; want the newer IN_STOCK SIM, never the older LOST one", got, err)
	}
	h, err := u.History(ctx, tenant, brand, older)
	if err != nil || len(h) != 1 || h[0].FromState != "UNRECORDED" || h[0].ToState != "LOST" || h[0].UploadReference != "stock-count-2026-12-19" {
		t.Fatalf("history %+v %v", h, err)
	}
}
