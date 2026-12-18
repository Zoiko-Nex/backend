package refund

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	paymentDomain "zoikonex/payments/internal/domain/payment"
	"zoikonex/payments/internal/domain/provider"
	domain "zoikonex/payments/internal/domain/refund"
	pgstore "zoikonex/payments/internal/repository/postgres"
)

// Runs against a migrated database: INTEGRATION_TEST_DSN=postgres://... go test ./...
// These exercise the real row lock on the payment intent, which the in-memory
// tests can only stand in for.

func refundDBUsecase(t *testing.T) (*pgxpool.Pool, RefundUsecase, *fakeGateway, *paymentDomain.PaymentIntent) {
	t.Helper()
	dsn := os.Getenv("INTEGRATION_TEST_DSN")
	if dsn == "" {
		t.Skip("INTEGRATION_TEST_DSN not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)

	payments := pgstore.NewPaymentRepository(pool)
	now := time.Now().UTC()
	pi := &paymentDomain.PaymentIntent{
		TenantID: uuid.NewString(), DataResidencyRegion: "us-east-1",
		AccountID: uuid.NewString(), CustomerID: uuid.NewString(),
		PaymentRail: "CARD", ProviderName: "STRIPE", ProviderPaymentID: "prov_pay_" + uuid.NewString(),
		Status: paymentDomain.StatusCaptured, AmountMinorUnits: 1000, CurrencyCode: "USD",
		IdempotencyKey: uuid.NewString(), ImmutableAfterStatus: paymentDomain.StatusCaptured,
		Version: 1, CreatedAt: now, UpdatedAt: now, CapturedAt: &now,
	}
	if err := payments.Create(ctx, pi); err != nil {
		t.Fatalf("create intent: %v", err)
	}
	gw := &fakeGateway{refundResult: provider.RefundResult{Accepted: true, ProviderRefundID: "prov_rf"}}
	uc := NewRefundUsecase(pgstore.NewRefundRepository(pool), payments, pgstore.NewOutboxRepository(pool),
		gw, pgstore.NewTxManager(pool), &fakeEvidence{evidenceID: uuid.NewString()})
	return pool, uc, gw, pi
}

func refundRows(t *testing.T, pool *pgxpool.Pool, pi *paymentDomain.PaymentIntent) (rows int, reserved int64) {
	t.Helper()
	if err := pool.QueryRow(context.Background(),
		`SELECT count(*), COALESCE(SUM(refund_amount_minor_units) FILTER (WHERE status <> 'FAILED'), 0)
		 FROM payments.refunds WHERE tenant_id = $1::uuid AND payment_intent_id = $2::uuid`,
		pi.TenantID, pi.ID).Scan(&rows, &reserved); err != nil {
		t.Fatal(err)
	}
	return rows, reserved
}

// Concurrent refunds with different keys never reserve more than was captured.
func TestRefundDBConcurrentRefundsCannotOverRefund(t *testing.T) {
	pool, uc, gw, pi := refundDBUsecase(t)

	const n = 12
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = uc.CreateRefund(context.Background(), pi.TenantID, CreateInput{
				PaymentIntentID: pi.ID, RefundAmountMinor: 300, CurrencyCode: "USD",
				ReasonCode: "CUSTOMER_REQUEST", IdempotencyKey: fmt.Sprintf("%s-%d", pi.ID, i),
			})
		}(i)
	}
	wg.Wait()

	ok := 0
	for _, err := range errs {
		switch {
		case err == nil:
			ok++
		case errors.Is(err, paymentDomain.ErrAmountExceeds):
		default:
			t.Errorf("unexpected error: %v", err)
		}
	}
	if ok != 3 {
		t.Errorf("300 of 1000 fits three times, %d succeeded", ok)
	}
	if rows, reserved := refundRows(t, pool, pi); rows != 3 || reserved != 900 {
		t.Errorf("expected 3 refunds totalling 900, got %d totalling %d", rows, reserved)
	}
	if got := len(gw.requests()); got != 3 {
		t.Errorf("expected 3 provider calls, got %d", got)
	}
}

// Concurrent requests with one key create one refund and send it to the
// provider once: a request that finds another sending it is refused as in
// progress, and one that gets the lock after it settled returns the outcome.
func TestRefundDBConcurrentSameKeyCreatesOneRefund(t *testing.T) {
	pool, uc, gw, pi := refundDBUsecase(t)
	key := "same-" + pi.ID

	var wg sync.WaitGroup
	ids := make([]string, 8)
	for i := range ids {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			rf, err := uc.CreateRefund(context.Background(), pi.TenantID, CreateInput{
				PaymentIntentID: pi.ID, RefundAmountMinor: 1000, CurrencyCode: "USD",
				ReasonCode: "CUSTOMER_REQUEST", IdempotencyKey: key,
			})
			switch {
			case errors.Is(err, domain.ErrRefundInProgress):
			case err != nil:
				t.Errorf("unexpected error: %v", err)
			default:
				ids[i] = rf.ID
			}
		}(i)
	}
	wg.Wait()

	if rows, reserved := refundRows(t, pool, pi); rows != 1 || reserved != 1000 {
		t.Fatalf("expected one refund of 1000, got %d totalling %d", rows, reserved)
	}
	var refundID string
	if err := pool.QueryRow(context.Background(),
		`SELECT refund_id::text FROM payments.refunds WHERE tenant_id = $1::uuid AND payment_intent_id = $2::uuid`,
		pi.TenantID, pi.ID).Scan(&refundID); err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		if id != "" && id != refundID {
			t.Errorf("every request should return refund %s, got %s", refundID, id)
		}
	}
	reqs := gw.requests()
	if len(reqs) != 1 {
		t.Fatalf("expected exactly one provider refund, got %d", len(reqs))
	}
	if reqs[0].RefundID != refundID || reqs[0].IdempotencyKey != key {
		t.Errorf("provider call for %s/%s, want %s/%s", reqs[0].RefundID, reqs[0].IdempotencyKey, refundID, key)
	}
	var status string
	var events int
	if err := pool.QueryRow(context.Background(),
		`SELECT status, (SELECT count(*) FROM payments.payment_events WHERE payment_intent_id = $1::uuid AND event_type = 'REFUND')
		 FROM payments.payment_intents WHERE payment_intent_id = $1::uuid`, pi.ID).Scan(&status, &events); err != nil {
		t.Fatal(err)
	}
	if status != paymentDomain.StatusRefunded || events != 1 {
		t.Errorf("expected REFUNDED with one REFUND event, got %s with %d", status, events)
	}

	// A retry after the outcome is recorded returns it and sends nothing.
	rf, err := uc.CreateRefund(context.Background(), pi.TenantID, CreateInput{
		PaymentIntentID: pi.ID, RefundAmountMinor: 1000, CurrencyCode: "USD",
		ReasonCode: "CUSTOMER_REQUEST", IdempotencyKey: key,
	})
	if err != nil || rf.ID != refundID || rf.Status != domain.StatusCompleted {
		t.Fatalf("retry: %+v, %v", rf, err)
	}
	if got := len(gw.requests()); got != 1 {
		t.Errorf("a retry of a completed refund must not call the provider, got %d calls", got)
	}
}

// The dispatch lock holds across connection pools, as it must across
// replicas; it is free again once unlocked, and a lost connection gives it up.
func TestRefundDBDispatchLockAcrossReplicas(t *testing.T) {
	dsn := os.Getenv("INTEGRATION_TEST_DSN")
	if dsn == "" {
		t.Skip("INTEGRATION_TEST_DSN not set")
	}
	ctx := context.Background()
	open := func() *pgxpool.Pool {
		p, err := pgxpool.New(ctx, dsn)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	poolA, poolB := open(), open()
	t.Cleanup(poolA.Close)
	t.Cleanup(poolB.Close)
	repoA, repoB := pgstore.NewRefundRepository(poolA), pgstore.NewRefundRepository(poolB)
	tenant, refundID := uuid.NewString(), uuid.NewString()

	unlockA, ok, err := repoA.TryLockDispatch(ctx, tenant, refundID)
	if err != nil || !ok {
		t.Fatalf("first lock: ok=%v err=%v", ok, err)
	}
	if _, ok, err := repoB.TryLockDispatch(ctx, tenant, refundID); err != nil || ok {
		t.Fatalf("a second replica must not get a held lock: ok=%v err=%v", ok, err)
	}
	if u, ok, err := repoB.TryLockDispatch(ctx, tenant, uuid.NewString()); err != nil || !ok {
		t.Fatalf("another refund must not be blocked: ok=%v err=%v", ok, err)
	} else {
		u()
	}
	if u, ok, err := repoB.TryLockDispatch(ctx, uuid.NewString(), refundID); err != nil || !ok {
		t.Fatalf("the same refund id in another tenant must not be blocked: ok=%v err=%v", ok, err)
	} else {
		u()
	}
	unlockA()
	unlockA() // a second unlock is harmless
	unlockB, ok, err := repoB.TryLockDispatch(ctx, tenant, refundID)
	if err != nil || !ok {
		t.Fatalf("lock after unlock: ok=%v err=%v", ok, err)
	}
	// The holder's connection is lost without unlocking: Postgres ends the
	// session and the lock with it. (The key is the repository's own.)
	var killed int
	if err := poolA.QueryRow(ctx, `
		SELECT count(pg_terminate_backend(l.pid))
		FROM pg_locks l, (SELECT hashtextextended($1, 0) AS k) h
		WHERE l.locktype = 'advisory' AND l.granted AND l.objsubid = 1
		  AND l.classid::bigint = ((h.k >> 32) & 4294967295)
		  AND l.objid::bigint = (h.k & 4294967295)`,
		"payments.refund_dispatch:"+tenant+":"+refundID).Scan(&killed); err != nil || killed != 1 {
		t.Fatalf("terminate the holder: killed=%d err=%v", killed, err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		u, ok, err := repoA.TryLockDispatch(ctx, tenant, refundID)
		if err != nil {
			t.Fatal(err)
		}
		if ok {
			u()
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the lock was not given up when its connection closed")
		}
		time.Sleep(50 * time.Millisecond)
	}
	// Unlocking on the dead connection cannot be confirmed; it discards the
	// connection instead of returning it to the pool, and does not fail.
	unlockB()
	if u, ok, err := repoB.TryLockDispatch(ctx, tenant, refundID); err != nil || !ok {
		t.Fatalf("replica B after its connection was replaced: ok=%v err=%v", ok, err)
	} else {
		u()
	}
}

// A refund left PENDING by a provider error holds its amount and is completed,
// not duplicated, by a retry with the same key.
func TestRefundDBPendingReservationIsResumed(t *testing.T) {
	pool, uc, gw, pi := refundDBUsecase(t)
	ctx := context.Background()
	in := CreateInput{PaymentIntentID: pi.ID, RefundAmountMinor: 600, CurrencyCode: "USD",
		ReasonCode: "CUSTOMER_REQUEST", IdempotencyKey: "resume-" + pi.ID}

	gw.set(provider.RefundResult{}, errors.New("network timeout"))
	if _, err := uc.CreateRefund(ctx, pi.TenantID, in); !errors.Is(err, provider.ErrProviderUnavailable) {
		t.Fatalf("expected ErrProviderUnavailable, got %v", err)
	}
	other := in
	other.IdempotencyKey, other.RefundAmountMinor = "other-"+pi.ID, 500
	if _, err := uc.CreateRefund(ctx, pi.TenantID, other); !errors.Is(err, paymentDomain.ErrAmountExceeds) {
		t.Fatalf("expected ErrAmountExceeds while 600 is reserved, got %v", err)
	}

	gw.set(provider.RefundResult{Accepted: true, ProviderRefundID: "prov_rf_resume"}, nil)
	rf, err := uc.CreateRefund(ctx, pi.TenantID, in)
	if err != nil {
		t.Fatalf("retry: %v", err)
	}
	if rf.Status != domain.StatusCompleted {
		t.Errorf("expected COMPLETED, got %s", rf.Status)
	}
	if rows, reserved := refundRows(t, pool, pi); rows != 1 || reserved != 600 {
		t.Errorf("expected one refund of 600, got %d totalling %d", rows, reserved)
	}
	reqs := gw.requests()
	if len(reqs) != 2 || reqs[0].RefundID != reqs[1].RefundID || reqs[0].IdempotencyKey != reqs[1].IdempotencyKey {
		t.Errorf("the retry must reuse the refund id and provider key: %+v", reqs)
	}
}

// Dispatch locks never take the whole pool. With two connections, concurrent
// refunds held at the provider would each hold one connection for the lock
// and wait for a second to settle; unbounded, they would wait for good.
func TestRefundDBDispatchLocksLeaveConnectionsToSettle(t *testing.T) {
	dsn := os.Getenv("INTEGRATION_TEST_DSN")
	if dsn == "" {
		t.Skip("INTEGRATION_TEST_DSN not set")
	}
	sep := "?"
	if strings.Contains(dsn, "?") {
		sep = "&"
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn+sep+"pool_max_conns=2")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)

	payments := pgstore.NewPaymentRepository(pool)
	now := time.Now().UTC()
	pi := &paymentDomain.PaymentIntent{
		TenantID: uuid.NewString(), DataResidencyRegion: "us-east-1",
		AccountID: uuid.NewString(), CustomerID: uuid.NewString(),
		PaymentRail: "CARD", ProviderName: "STRIPE", ProviderPaymentID: "prov_pay_" + uuid.NewString(),
		Status: paymentDomain.StatusCaptured, AmountMinorUnits: 1000, CurrencyCode: "USD",
		IdempotencyKey: uuid.NewString(), ImmutableAfterStatus: paymentDomain.StatusCaptured,
		Version: 1, CreatedAt: now, UpdatedAt: now, CapturedAt: &now,
	}
	if err := payments.Create(ctx, pi); err != nil {
		t.Fatalf("create intent: %v", err)
	}
	gw := &fakeGateway{
		refundResult: provider.RefundResult{Accepted: true, ProviderRefundID: "prov_rf"},
		entered:      make(chan struct{}, 8),
		release:      make(chan struct{}),
	}
	uc := NewRefundUsecase(pgstore.NewRefundRepository(pool), payments, pgstore.NewOutboxRepository(pool),
		gw, pgstore.NewTxManager(pool), &fakeEvidence{evidenceID: uuid.NewString()})

	const n = 4
	callCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		go func(i int) {
			_, err := uc.CreateRefund(callCtx, pi.TenantID, CreateInput{
				PaymentIntentID: pi.ID, RefundAmountMinor: 100, CurrencyCode: "USD",
				ReasonCode: "CUSTOMER_REQUEST", IdempotencyKey: fmt.Sprintf("slots-%s-%d", pi.ID, i),
			})
			errs <- err
		}(i)
	}
	// Let the first dispatch reach the provider and the others queue, then
	// let every provider call answer.
	<-gw.entered
	time.Sleep(200 * time.Millisecond)
	close(gw.release)
	for i := 0; i < n; i++ {
		if err := <-errs; err != nil {
			t.Errorf("refund %d: %v", i, err)
		}
	}
	if rows, reserved := refundRows(t, pool, pi); rows != n || reserved != 100*n {
		t.Errorf("expected %d refunds totalling %d, got %d totalling %d", n, 100*n, rows, reserved)
	}
	if got := len(gw.requests()); got != n {
		t.Errorf("expected %d provider calls, got %d", n, got)
	}
}
