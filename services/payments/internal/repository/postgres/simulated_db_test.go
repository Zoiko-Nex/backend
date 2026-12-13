package postgres

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/payments/internal/domain/payment"
	"zoikonex/payments/internal/domain/refund"
)

// Runs against a migrated database: INTEGRATION_TEST_DSN=postgres://... go test ./...
// The simulated flag must survive create, update and read for payments and refunds.
func TestSimulatedFlagRoundTrip(t *testing.T) {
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
	payments := NewPaymentRepository(pool)
	refunds := NewRefundRepository(pool)
	tenant := uuid.NewString()
	now := time.Now().UTC()

	pi := &payment.PaymentIntent{
		TenantID: tenant, DataResidencyRegion: "us-east-1",
		AccountID: uuid.NewString(), CustomerID: uuid.NewString(),
		PaymentRail: "CARD", ProviderName: "STRIPE", Status: payment.StatusCreated,
		AmountMinorUnits: 1000, CurrencyCode: "USD",
		IdempotencyKey: uuid.NewString(), ImmutableAfterStatus: payment.StatusCaptured,
		Version: 1, CreatedAt: now, UpdatedAt: now,
	}
	if err := payments.Create(ctx, pi); err != nil {
		t.Fatalf("create intent: %v", err)
	}
	got, err := payments.GetByID(ctx, tenant, pi.ID)
	if err != nil || got == nil {
		t.Fatalf("get intent: %v", err)
	}
	if got.Simulated {
		t.Fatal("new intent should not be simulated")
	}

	got.Status, got.ProviderPaymentID, got.Simulated, got.AuthorisedAt = payment.StatusAuthorised, "sim_1", true, &now
	got.Version++
	if err := payments.Update(ctx, got); err != nil {
		t.Fatalf("update intent: %v", err)
	}
	again, err := payments.GetByID(ctx, tenant, pi.ID)
	if err != nil || again == nil {
		t.Fatalf("get intent after update: %v", err)
	}
	if !again.Simulated {
		t.Error("simulated flag lost on update")
	}

	rf := &refund.Refund{
		PaymentIntentID: pi.ID, TenantID: tenant, DataResidencyRegion: "us-east-1",
		RefundAmountMinor: 400, CurrencyCode: "USD", ReasonCode: "CUSTOMER_REQUEST",
		ProviderRefundID: "simref_1", Status: refund.StatusCompleted,
		IdempotencyKey: uuid.NewString(), RequestedAt: now, CompletedAt: &now,
		Version: 1, Simulated: true,
	}
	if err := refunds.Create(ctx, rf); err != nil {
		t.Fatalf("create refund: %v", err)
	}
	gotRf, err := refunds.GetByID(ctx, tenant, rf.ID)
	if err != nil || gotRf == nil {
		t.Fatalf("get refund: %v", err)
	}
	if !gotRf.Simulated {
		t.Error("refund simulated flag lost on create")
	}
	gotRf.Simulated = false
	gotRf.Version++
	if err := refunds.Update(ctx, gotRf); err != nil {
		t.Fatalf("update refund: %v", err)
	}
	if r2, _ := refunds.GetByID(ctx, tenant, rf.ID); r2 == nil || r2.Simulated {
		t.Error("refund simulated flag not written on update")
	}
}
