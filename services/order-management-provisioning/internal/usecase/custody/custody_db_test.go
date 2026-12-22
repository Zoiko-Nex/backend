//go:build integration

package custody

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/order-management-provisioning/internal/domain/activation"
	dom "zoikonex/order-management-provisioning/internal/domain/custody"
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

func integrationPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("OMP_INTEGRATION_DSN")
	if dsn == "" {
		t.Skip("OMP_INTEGRATION_DSN not set")
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// addSIM stores a synthetic SIM as given (ICCID text untouched) and returns its id.
func addSIM(t *testing.T, pool *pgxpool.Pool, tenant, brand, iccid, verification string, hoursAgo int) string {
	t.Helper()
	var id string
	if err := pool.QueryRow(context.Background(), `INSERT INTO ordering.sim_records (tenant_id, brand_id, iccid, sim_type, status,
		provider_verification, created_at) VALUES ($1::uuid, $2::uuid, $3, 'PHYSICAL', 'INVENTORY', $4,
		NOW() - make_interval(hours => $5)) RETURNING sim_id::text`, tenant, brand, iccid, verification, hoursAgo).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func syntheticPrefix() string { return fmt.Sprintf("8901240197%08d", rand.Intn(100000000)) }

// spaced and dashed write a synthetic ICCID the way people type it.
func spaced(s string) string { return group(s, " ") }
func dashed(s string) string { return group(s, "-") }
func group(s, sep string) string {
	var parts []string
	for len(s) > 4 {
		parts = append(parts, s[:4])
		s = s[4:]
	}
	return strings.Join(append(parts, s), sep)
}

func custodyOf(t *testing.T, pool *pgxpool.Pool, simID string) (iccid, state, status string) {
	t.Helper()
	if err := pool.QueryRow(context.Background(), `SELECT iccid, custody_state, status FROM ordering.sim_records
		WHERE sim_id = $1::uuid`, simID).Scan(&iccid, &state, &status); err != nil {
		t.Fatal(err)
	}
	return
}

// Custody is read and changed only within the caller's tenant and brand: the
// same ICCID asked for by another brand (or tenant) reads as an empty history,
// like an ICCID nobody holds, and a change from that brand is refused as not
// found and leaves the SIM as it was.
func TestIntegrationCustodyHistoryIsBrandScoped(t *testing.T) {
	pool := integrationPool(t)
	ctx := context.Background()
	tenant, otherTenant, brandA, brandB := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	iccid := syntheticPrefix() + "01"
	simID := addSIM(t, pool, tenant, brandA, iccid, "VERIFIED", 1)
	u := New(pgstore.NewCustodyRepository(pool), pgstore.NewOutboxRepository(pool), pgstore.NewTxManager(pool))

	if out, err := u.Record(ctx, tenant, brandA, "count-a", "ops-a", []Change{{ICCID: iccid, CustodyState: "IN_STOCK", Reason: "counted"}}); err != nil || !out[0].Applied {
		t.Fatalf("brand A intake %+v %v", out, err)
	}
	for _, c := range []struct{ name, tenant, brand string }{
		{"another brand", tenant, brandB}, {"another tenant", otherTenant, brandA},
	} {
		h, err := u.History(ctx, c.tenant, c.brand, iccid)
		if err != nil || len(h) != 0 {
			t.Fatalf("%s read brand A's custody history: %+v %v", c.name, h, err)
		}
		out, err := u.Record(ctx, c.tenant, c.brand, "count-b", "ops-b", []Change{{ICCID: iccid, CustodyState: "LOST", Reason: "not found"}})
		if err != nil || out[0].Applied || out[0].Refusal != dom.ErrSIMNotFound.Error() {
			t.Fatalf("%s changed brand A's custody: %+v %v", c.name, out, err)
		}
	}
	if _, state, _ := custodyOf(t, pool, simID); state != "IN_STOCK" {
		t.Fatalf("custody %s; another brand's change must not apply", state)
	}
	if _, err := u.History(ctx, tenant, "", iccid); !errors.Is(err, dom.ErrBrandRequired) {
		t.Fatalf("history without a brand: %v", err)
	}
	h, err := u.History(ctx, tenant, brandA, iccid)
	if err != nil || len(h) != 1 || h[0].ToState != "IN_STOCK" || h[0].CreatedBy != "ops-a" {
		t.Fatalf("brand A history %+v %v", h, err)
	}
}

// An ICCID asked for with spaces or dashes finds the stored SIM, and so does a
// plain ICCID for a SIM stored with spaces or dashes (legacy POST /v1/sims).
// Matching uses migration 000011's identity; the stored ICCID is not rewritten.
func TestIntegrationCustodyResolvesFormattedICCIDs(t *testing.T) {
	pool := integrationPool(t)
	ctx := context.Background()
	tenant, brand := uuid.NewString(), uuid.NewString()
	prefix := syntheticPrefix()
	plain, legacy := prefix+"01", prefix+"02"
	plainID := addSIM(t, pool, tenant, brand, plain, "VERIFIED", 2)
	legacyStored := spaced(legacy[:8]) + "-" + dashed(legacy[8:])
	legacyID := addSIM(t, pool, tenant, brand, legacyStored, "VERIFIED", 1)
	u := New(pgstore.NewCustodyRepository(pool), pgstore.NewOutboxRepository(pool), pgstore.NewTxManager(pool))

	out, err := u.Record(ctx, tenant, brand, "count-fmt", "ops", []Change{
		{ICCID: spaced(plain), CustodyState: "IN_STOCK", Reason: "counted"},
		{ICCID: legacy, CustodyState: "IN_STOCK", Reason: "counted"},
		{ICCID: dashed(plain), CustodyState: "QUARANTINED", Reason: "damaged packaging"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for i, o := range out {
		if !o.Applied {
			t.Fatalf("change %d refused: %+v", i, o)
		}
	}
	if out[0].ICCID != plain || out[1].ICCID != legacy {
		t.Fatalf("outcomes echo %q, %q; want the ICCID identity", out[0].ICCID, out[1].ICCID)
	}
	if iccid, state, _ := custodyOf(t, pool, plainID); iccid != plain || state != "QUARANTINED" {
		t.Fatalf("plain SIM %q %s", iccid, state)
	}
	if iccid, state, _ := custodyOf(t, pool, legacyID); iccid != legacyStored || state != "IN_STOCK" {
		t.Fatalf("legacy SIM %q %s; the stored ICCID must stay as it was", iccid, state)
	}
	for _, ask := range []string{plain, spaced(plain), dashed(plain), " " + spaced(plain) + " "} {
		h, err := u.History(ctx, tenant, brand, ask)
		if err != nil || len(h) != 2 || h[0].ToState != "IN_STOCK" || h[1].ToState != "QUARANTINED" || h[0].ICCID != plain {
			t.Fatalf("history of the plain SIM asked as %q: %+v %v", ask, h, err)
		}
	}
	for _, ask := range []string{legacy, spaced(legacy), legacyStored} {
		h, err := u.History(ctx, tenant, brand, ask)
		if err != nil || len(h) != 1 || h[0].ICCID != legacyStored {
			t.Fatalf("history of the legacy SIM asked as %q: %+v %v", ask, h, err)
		}
	}
}

// Custody recording leaves reservation eligibility as it is: a provider-VERIFIED
// INVENTORY SIM whose custody is still UNRECORDED is reservable, named or not;
// an UNVERIFIED SIM, a LOST SIM and a RETIRED SIM never are; and reserving a SIM
// does not change its custody.
func TestIntegrationReservationEligibilityByVerificationAndCustody(t *testing.T) {
	pool := integrationPool(t)
	ctx := context.Background()
	tenant, brand := uuid.NewString(), uuid.NewString()
	prefix := syntheticPrefix()
	unverified, lost, retired, unrecorded, named := prefix+"01", prefix+"02", prefix+"03", prefix+"04", prefix+"05"
	ids := map[string]string{}
	for i, c := range []struct{ iccid, verification string }{
		{unverified, "UNVERIFIED"}, {lost, "VERIFIED"}, {retired, "VERIFIED"}, {unrecorded, "VERIFIED"}, {named, "VERIFIED"},
	} {
		ids[c.iccid] = addSIM(t, pool, tenant, brand, c.iccid, c.verification, 10-i) // oldest first
	}
	u := New(pgstore.NewCustodyRepository(pool), pgstore.NewOutboxRepository(pool), pgstore.NewTxManager(pool))
	out, err := u.Record(ctx, tenant, brand, "count-elig", "ops", []Change{
		{ICCID: lost, CustodyState: "LOST", Reason: "not on the shelf"},
		{ICCID: retired, CustodyState: "RETIRED", Reason: "destroyed"},
	})
	if err != nil || !out[0].Applied || !out[1].Applied {
		t.Fatalf("custody %+v %v", out, err)
	}

	repo := pgstore.NewActivationRepository(pool)
	reserve := func(iccid string) (*activation.ReservedSIM, error) {
		return repo.ReserveSIM(ctx, activation.SIMReservation{
			TenantID: tenant, BrandID: brand, SIMType: "PHYSICAL", ICCID: iccid, OrderID: uuid.NewString(),
			ProvisioningID: uuid.NewString(), CustomerID: uuid.NewString(), AccountID: uuid.NewString(), Actor: "test"})
	}
	for name, iccid := range map[string]string{"UNVERIFIED": unverified, "LOST": lost, "RETIRED": retired} {
		if got, err := reserve(iccid); !errors.Is(err, activation.ErrSIMNotAvailable) {
			t.Fatalf("a %s SIM named by the customer was reserved: %+v %v", name, got, err)
		}
		if _, _, status := custodyOf(t, pool, ids[iccid]); status != "INVENTORY" {
			t.Fatalf("%s SIM status %s after a refused reservation", name, status)
		}
	}
	if got, err := reserve(named); err != nil || got.ICCID != named {
		t.Fatalf("named VERIFIED UNRECORDED SIM: %+v %v; want it reserved", got, err)
	}
	if got, err := reserve(""); err != nil || got.ICCID != unrecorded {
		t.Fatalf("unnamed reservation took %+v %v; want the VERIFIED UNRECORDED SIM, never an older ineligible one", got, err)
	}
	if got, err := reserve(""); !errors.Is(err, activation.ErrNoSIMAvailable) {
		t.Fatalf("only ineligible SIMs remain, yet %+v %v was reserved", got, err)
	}
	for _, iccid := range []string{named, unrecorded} {
		if _, state, status := custodyOf(t, pool, ids[iccid]); state != "UNRECORDED" || status != "ASSIGNED" {
			t.Fatalf("reserved SIM custody %s status %s; reservation must not change custody", state, status)
		}
	}
}
