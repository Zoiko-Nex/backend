package postgres

import (
	"context"
	"fmt"
	"math/rand"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/order-management-provisioning/internal/domain/activation"
)

// ListActive (carrier to billing check). Needs INTEGRATION_TEST_DSN migrated
// to 000009; skips without it.
func TestListActiveReturnsOnlyTheTenantsActiveLines(t *testing.T) {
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
	tenant, other, brand := uuid.NewString(), uuid.NewString(), uuid.NewString()

	add := func(tenantID, status string) (string, string) {
		t.Helper()
		iccid := fmt.Sprintf("8901240198%010d", rand.Int63n(1e10))
		var simID string
		if err := pool.QueryRow(ctx, `INSERT INTO ordering.sim_records (tenant_id, brand_id, iccid, sim_type, status)
			VALUES ($1::uuid, $2::uuid, $3, 'ESIM', 'ACTIVATED') RETURNING sim_id::text`, tenantID, brand, iccid).Scan(&simID); err != nil {
			t.Fatalf("sim: %v", err)
		}
		id := uuid.NewString()
		var confirmedBy, msisdn any = "", ""
		var confirmedAt any
		if status == activation.StatusActive {
			confirmedBy, msisdn, confirmedAt = "provider", "5553335555", time.Now()
		}
		if _, err := pool.Exec(ctx, `INSERT INTO ordering.order_activations (activation_id, tenant_id, brand_id,
			external_order_reference, request_fingerprint, order_id, provisioning_id, customer_id, account_id, product_id,
			sim_type, sim_id, plan_reference, billing_reference, postal_code, payment_provider, payment_authorization_ref,
			payment_amount_minor, payment_currency, status, deadline_at, confirmed_by, msisdn, confirmed_at,
			carrier_verification, expected_provider_plan, expected_provider_billing_code, catalogue_mapping_fingerprint,
			catalogue_mapping_verified_at, carrier_codes_verified_at)
			VALUES ($1::uuid, $2::uuid, $3::uuid, $4, 'fp', $5::uuid, $6::uuid, $7::uuid, $8::uuid, $9::uuid,
			        'ESIM', $10::uuid, 'DXM0001', '84800011', '10001', 'stripe', $11, 1000, 'USD', $12, NOW() + interval '1 hour',
			        $13, $14, $15,
			        -- A VERIFIED carrier snapshot (migration 000016; synthetic codes and fingerprint).
			        'VERIFIED', 'SYN-IT-PLAN', 'SYN-IT-BILLING', 'sha256:0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f', NOW(), NOW())`,
			id, tenantID, brand, "ext-"+id, uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(),
			simID, "pay-"+id, status, confirmedBy, msisdn, confirmedAt); err != nil {
			t.Fatalf("activation: %v", err)
		}
		return id, iccid
	}
	active, iccid := add(tenant, activation.StatusActive)
	add(tenant, activation.StatusSubmitted)
	add(other, activation.StatusActive)

	repo := NewActivationRepository(pool).(interface {
		ListActive(context.Context, string, string, int) ([]*activation.Activation, error)
	})
	list, err := repo.ListActive(ctx, tenant, "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].ActivationID != active || list[0].ICCID != iccid || list[0].MSISDN != "5553335555" ||
		list[0].PlanReference != "DXM0001" {
		t.Fatalf("%d lines: %+v", len(list), list)
	}
	if after, _ := repo.ListActive(ctx, tenant, active, 10); len(after) != 0 {
		t.Fatal("the cursor must page past the last line")
	}

	month := time.Now().UTC()
	start := time.Date(month.Year(), month.Month(), 1, 0, 0, 0, 0, time.UTC)
	f, err := NewActivationRepository(pool).Figures(ctx, tenant, brand, start, start.AddDate(0, 1, 0))
	if err != nil {
		t.Fatal(err)
	}
	// Both SIMs of the tenant are in service; one activation was confirmed.
	if len(f.Months) != 1 || f.Months[0].NewLines != 1 || f.Months[0].Month != month.Format("2006-01") || f.LinesActive != 2 || f.LinesSuspended != 0 {
		t.Fatalf("figures %+v", f)
	}
	if f, err := NewActivationRepository(pool).Figures(ctx, tenant, brand, start.AddDate(0, -1, 0), start); err != nil || len(f.Months) != 0 {
		t.Fatalf("the month before %+v, %v", f, err)
	}
}
