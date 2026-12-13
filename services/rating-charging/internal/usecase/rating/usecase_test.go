package rating

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/zoiko/zoikonex/services/rating-charging/internal/domain/rating"
)

func newTestUsecase(repo *fakeRatingRepository) *ratingUsecase {
	return &ratingUsecase{
		repo:      repo,
		txManager: &fakeTxManager{repo: repo},
		catalogue: unitCatalogue(),
		accounts:  usAccounts{},
	}
}

func seedActiveBalance(repo *fakeRatingRepository, tenantID, subscriberID, accountID, customerID, currency string, balance int64) *rating.BalanceAccount {
	ba := &rating.BalanceAccount{
		BalanceAccountID:    uuid.NewString(),
		TenantID:            tenantID,
		BrandID:             nilUUID,
		DataResidencyRegion: "us-east-1",
		SubscriberID:        subscriberID,
		AccountID:           accountID,
		CustomerID:          customerID,
		BalanceMinorUnits:   balance,
		ReservedMinorUnits:  0,
		CurrencyCode:        currency,
		Status:              "ACTIVE",
		Version:             1,
	}
	repo.seedBalanceAccount(ba)
	return ba
}

// ─── CreateBalanceAccount ───────────────────────────────────────────────────

func TestCreateBalanceAccount(t *testing.T) {
	tenantID := uuid.NewString()
	subscriberID := uuid.NewString()
	accountID := uuid.NewString()
	customerID := uuid.NewString()

	t.Run("success creates an ACTIVE account with zero reserved", func(t *testing.T) {
		repo := newFakeRatingRepository()
		u := newTestUsecase(repo)

		ba, err := u.CreateBalanceAccount(context.Background(), tenantID, "", subscriberID, accountID, customerID, "USD", 5000)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if ba.Status != "ACTIVE" {
			t.Fatalf("expected ACTIVE status, got %q", ba.Status)
		}
		if ba.ReservedMinorUnits != 0 {
			t.Fatalf("expected zero reserved, got %d", ba.ReservedMinorUnits)
		}
		if ba.BrandID != nilUUID {
			t.Fatalf("expected brand_id to default to nil UUID, got %q", ba.BrandID)
		}
		if ba.BalanceMinorUnits != 5000 {
			t.Fatalf("expected balance 5000, got %d", ba.BalanceMinorUnits)
		}
	})

	t.Run("invalid tenant id rejected as ErrInvalidInput", func(t *testing.T) {
		repo := newFakeRatingRepository()
		u := newTestUsecase(repo)
		_, err := u.CreateBalanceAccount(context.Background(), "not-a-uuid", "", subscriberID, accountID, customerID, "USD", 0)
		if !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput, got %v", err)
		}
	})

	t.Run("missing currency code rejected", func(t *testing.T) {
		repo := newFakeRatingRepository()
		u := newTestUsecase(repo)
		_, err := u.CreateBalanceAccount(context.Background(), tenantID, "", subscriberID, accountID, customerID, "", 0)
		if !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput, got %v", err)
		}
	})

	t.Run("invalid brand id rejected", func(t *testing.T) {
		repo := newFakeRatingRepository()
		u := newTestUsecase(repo)
		_, err := u.CreateBalanceAccount(context.Background(), tenantID, "not-a-uuid", subscriberID, accountID, customerID, "USD", 0)
		if !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput, got %v", err)
		}
	})

	t.Run("zero initial balance is valid", func(t *testing.T) {
		repo := newFakeRatingRepository()
		u := newTestUsecase(repo)
		ba, err := u.CreateBalanceAccount(context.Background(), tenantID, "", subscriberID, accountID, customerID, "USD", 0)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if ba.BalanceMinorUnits != 0 {
			t.Fatalf("expected zero balance, got %d", ba.BalanceMinorUnits)
		}
	})
}

// ─── ReservePrepaid ─────────────────────────────────────────────────────────

func TestReservePrepaid(t *testing.T) {
	tenantID := uuid.NewString()
	subscriberID := uuid.NewString()
	accountID := uuid.NewString()
	customerID := uuid.NewString()

	t.Run("success reserves and auto-authorises", func(t *testing.T) {
		repo := newFakeRatingRepository()
		seedActiveBalance(repo, tenantID, subscriberID, accountID, customerID, "USD", 1000)
		u := newTestUsecase(repo)

		res, err := u.ReservePrepaid(context.Background(), tenantID, subscriberID, "idem-1", "USD", 300, "cause-1", "corr-1", "trace-1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Status != rating.OCSStatusAuthorised {
			t.Fatalf("expected auto-authorised reservation, got status %q", res.Status)
		}
		if res.ReservedMinorUnits != 300 {
			t.Fatalf("expected reserved amount 300, got %d", res.ReservedMinorUnits)
		}

		ba := repo.balanceForSubscriber(tenantID, subscriberID)
		if ba.ReservedMinorUnits != 300 {
			t.Fatalf("expected balance's reserved_minor_units to be 300, got %d", ba.ReservedMinorUnits)
		}
		if ba.BalanceMinorUnits != 1000 {
			t.Fatalf("balance itself must not move on reserve, only reserved hold; got %d", ba.BalanceMinorUnits)
		}
		// Two outbox events: reserved + authorised.
		if got := repo.outboxCount(); got != 2 {
			t.Fatalf("expected 2 outbox events (reserved + authorised), got %d", got)
		}
	})

	t.Run("insufficient available balance rejected, no reservation created", func(t *testing.T) {
		repo := newFakeRatingRepository()
		seedActiveBalance(repo, tenantID, subscriberID, accountID, customerID, "USD", 100)
		u := newTestUsecase(repo)

		_, err := u.ReservePrepaid(context.Background(), tenantID, subscriberID, "idem-2", "USD", 500, "cause-1", "corr-1", "trace-1")
		if err == nil {
			t.Fatalf("expected insufficient balance error")
		}
		if !strings.Contains(err.Error(), "insufficient available balance") {
			t.Fatalf("expected insufficient balance error, got %v", err)
		}

		ba := repo.balanceForSubscriber(tenantID, subscriberID)
		if ba.ReservedMinorUnits != 0 {
			t.Fatalf("expected no reservation hold on failure, got %d", ba.ReservedMinorUnits)
		}
		if got := repo.outboxCount(); got != 0 {
			t.Fatalf("expected no outbox writes on failed reservation, got %d", got)
		}
	})

	t.Run("reserving exactly the available balance succeeds (boundary)", func(t *testing.T) {
		repo := newFakeRatingRepository()
		seedActiveBalance(repo, tenantID, subscriberID, accountID, customerID, "USD", 500)
		u := newTestUsecase(repo)

		res, err := u.ReservePrepaid(context.Background(), tenantID, subscriberID, "idem-3", "USD", 500, "cause-1", "corr-1", "trace-1")
		if err != nil {
			t.Fatalf("unexpected error reserving exactly available balance: %v", err)
		}
		if res.ReservedMinorUnits != 500 {
			t.Fatalf("expected reserved 500, got %d", res.ReservedMinorUnits)
		}
	})

	t.Run("second reservation is limited by amount already held", func(t *testing.T) {
		repo := newFakeRatingRepository()
		seedActiveBalance(repo, tenantID, subscriberID, accountID, customerID, "USD", 500)
		u := newTestUsecase(repo)

		if _, err := u.ReservePrepaid(context.Background(), tenantID, subscriberID, "idem-a", "USD", 400, "cause-1", "corr-1", "trace-1"); err != nil {
			t.Fatalf("first reservation failed: %v", err)
		}
		// only 100 left available
		_, err := u.ReservePrepaid(context.Background(), tenantID, subscriberID, "idem-b", "USD", 200, "cause-1", "corr-1", "trace-1")
		if err == nil {
			t.Fatalf("expected second reservation to fail: only 100 minor units available")
		}
	})

	t.Run("duplicate idempotency key returns the existing reservation without re-reserving", func(t *testing.T) {
		repo := newFakeRatingRepository()
		seedActiveBalance(repo, tenantID, subscriberID, accountID, customerID, "USD", 1000)
		u := newTestUsecase(repo)

		first, err := u.ReservePrepaid(context.Background(), tenantID, subscriberID, "idem-dup", "USD", 300, "cause-1", "corr-1", "trace-1")
		if err != nil {
			t.Fatalf("first reservation failed: %v", err)
		}

		second, err := u.ReservePrepaid(context.Background(), tenantID, subscriberID, "idem-dup", "USD", 300, "cause-2", "corr-2", "trace-2")
		if err != nil {
			t.Fatalf("duplicate reservation call failed: %v", err)
		}

		if first.ReservationID != second.ReservationID {
			t.Fatalf("expected same reservation to be returned for duplicate idempotency key, got %s vs %s", first.ReservationID, second.ReservationID)
		}

		ba := repo.balanceForSubscriber(tenantID, subscriberID)
		if ba.ReservedMinorUnits != 300 {
			t.Fatalf("expected reserved amount to be charged only once (300), got %d", ba.ReservedMinorUnits)
		}
		// No new outbox events should be created for the replayed idempotent call.
		if got := repo.outboxCount(); got != 2 {
			t.Fatalf("expected outbox count to remain at 2 (from first call only), got %d", got)
		}
	})

	t.Run("different idempotency keys create independent reservations", func(t *testing.T) {
		repo := newFakeRatingRepository()
		seedActiveBalance(repo, tenantID, subscriberID, accountID, customerID, "USD", 1000)
		u := newTestUsecase(repo)

		first, err := u.ReservePrepaid(context.Background(), tenantID, subscriberID, "idem-x", "USD", 100, "cause-1", "corr-1", "trace-1")
		if err != nil {
			t.Fatalf("first reservation failed: %v", err)
		}
		second, err := u.ReservePrepaid(context.Background(), tenantID, subscriberID, "idem-y", "USD", 100, "cause-2", "corr-2", "trace-2")
		if err != nil {
			t.Fatalf("second reservation failed: %v", err)
		}
		if first.ReservationID == second.ReservationID {
			t.Fatalf("expected distinct reservations for distinct idempotency keys")
		}
	})

	t.Run("no balance account for subscriber", func(t *testing.T) {
		repo := newFakeRatingRepository()
		u := newTestUsecase(repo)
		_, err := u.ReservePrepaid(context.Background(), tenantID, "unknown-subscriber", "idem-z", "USD", 100, "cause-1", "corr-1", "trace-1")
		if err == nil || !strings.Contains(err.Error(), "balance account not found") {
			t.Fatalf("expected balance account not found error, got %v", err)
		}
	})

	t.Run("inactive balance account rejected", func(t *testing.T) {
		repo := newFakeRatingRepository()
		ba := seedActiveBalance(repo, tenantID, subscriberID, accountID, customerID, "USD", 1000)
		ba.Status = "SUSPENDED"
		repo.seedBalanceAccount(ba)
		u := newTestUsecase(repo)

		_, err := u.ReservePrepaid(context.Background(), tenantID, subscriberID, "idem-susp", "USD", 100, "cause-1", "corr-1", "trace-1")
		if err == nil || !strings.Contains(err.Error(), "not active") {
			t.Fatalf("expected inactive account error, got %v", err)
		}
	})

	t.Run("zero amount reservation succeeds trivially", func(t *testing.T) {
		repo := newFakeRatingRepository()
		seedActiveBalance(repo, tenantID, subscriberID, accountID, customerID, "USD", 0)
		u := newTestUsecase(repo)

		res, err := u.ReservePrepaid(context.Background(), tenantID, subscriberID, "idem-zero", "USD", 0, "cause-1", "corr-1", "trace-1")
		if err != nil {
			t.Fatalf("unexpected error reserving zero amount: %v", err)
		}
		if res.ReservedMinorUnits != 0 {
			t.Fatalf("expected zero reserved amount, got %d", res.ReservedMinorUnits)
		}
	})
}

// ─── DebitPrepaid ───────────────────────────────────────────────────────────

func TestDebitPrepaid(t *testing.T) {
	tenantID := uuid.NewString()
	subscriberID := uuid.NewString()
	accountID := uuid.NewString()
	customerID := uuid.NewString()

	setupAuthorisedReservation := func(t *testing.T, initialBalance, reserveAmount int64) (*fakeRatingRepository, *ratingUsecase, *rating.OCSReservation) {
		t.Helper()
		repo := newFakeRatingRepository()
		seedActiveBalance(repo, tenantID, subscriberID, accountID, customerID, "USD", initialBalance)
		u := newTestUsecase(repo)
		res, err := u.ReservePrepaid(context.Background(), tenantID, subscriberID, uuid.NewString(), "USD", reserveAmount, "cause-1", "corr-1", "trace-1")
		if err != nil {
			t.Fatalf("setup: reservation failed: %v", err)
		}
		return repo, u, res
	}

	t.Run("success debits full reserved amount and releases the hold", func(t *testing.T) {
		repo, u, res := setupAuthorisedReservation(t, 1000, 300)

		err := u.DebitPrepaid(context.Background(), tenantID, res.ReservationID, 300, "ev-1", "cause-2", "corr-2")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		ba := repo.balanceForSubscriber(tenantID, subscriberID)
		if ba.ReservedMinorUnits != 0 {
			t.Fatalf("expected reserved hold released to 0, got %d", ba.ReservedMinorUnits)
		}
		if ba.BalanceMinorUnits != 700 {
			t.Fatalf("expected balance debited to 700, got %d", ba.BalanceMinorUnits)
		}
	})

	t.Run("partial debit releases full hold but only debits actual usage", func(t *testing.T) {
		repo, u, res := setupAuthorisedReservation(t, 1000, 300)

		err := u.DebitPrepaid(context.Background(), tenantID, res.ReservationID, 120, "ev-1", "cause-2", "corr-2")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		ba := repo.balanceForSubscriber(tenantID, subscriberID)
		if ba.ReservedMinorUnits != 0 {
			t.Fatalf("expected full reservation hold released, got %d", ba.ReservedMinorUnits)
		}
		if ba.BalanceMinorUnits != 880 {
			t.Fatalf("expected balance debited only by actual usage (120), got %d", ba.BalanceMinorUnits)
		}
	})

	t.Run("debit exceeding reserved amount rejected (overspend guard)", func(t *testing.T) {
		repo, u, res := setupAuthorisedReservation(t, 1000, 300)

		err := u.DebitPrepaid(context.Background(), tenantID, res.ReservationID, 500, "ev-1", "cause-2", "corr-2")
		if err == nil || !strings.Contains(err.Error(), "exceeds reserved amount") {
			t.Fatalf("expected overspend rejection, got %v", err)
		}

		ba := repo.balanceForSubscriber(tenantID, subscriberID)
		if ba.ReservedMinorUnits != 300 {
			t.Fatalf("expected reserved hold untouched after rejected debit, got %d", ba.ReservedMinorUnits)
		}
		if ba.BalanceMinorUnits != 1000 {
			t.Fatalf("expected balance untouched after rejected debit, got %d", ba.BalanceMinorUnits)
		}
	})

	t.Run("negative debit amount rejected", func(t *testing.T) {
		_, u, res := setupAuthorisedReservation(t, 1000, 300)

		err := u.DebitPrepaid(context.Background(), tenantID, res.ReservationID, -1, "ev-1", "cause-2", "corr-2")
		if err == nil || !strings.Contains(err.Error(), "non-negative") {
			t.Fatalf("expected non-negative amount error, got %v", err)
		}
	})

	t.Run("debiting zero is valid (session ended with no usage)", func(t *testing.T) {
		repo, u, res := setupAuthorisedReservation(t, 1000, 300)

		err := u.DebitPrepaid(context.Background(), tenantID, res.ReservationID, 0, "ev-1", "cause-2", "corr-2")
		if err != nil {
			t.Fatalf("unexpected error debiting zero: %v", err)
		}
		ba := repo.balanceForSubscriber(tenantID, subscriberID)
		if ba.BalanceMinorUnits != 1000 {
			t.Fatalf("expected balance unchanged when debiting zero, got %d", ba.BalanceMinorUnits)
		}
		if ba.ReservedMinorUnits != 0 {
			t.Fatalf("expected reservation hold fully released even for zero debit, got %d", ba.ReservedMinorUnits)
		}
	})

	t.Run("reservation not found", func(t *testing.T) {
		repo := newFakeRatingRepository()
		u := newTestUsecase(repo)
		err := u.DebitPrepaid(context.Background(), tenantID, "missing-reservation", 100, "ev-1", "cause-2", "corr-2")
		if err == nil || !strings.Contains(err.Error(), "reservation not found") {
			t.Fatalf("expected reservation not found error, got %v", err)
		}
	})

	t.Run("missing evidence id rejected by domain rule", func(t *testing.T) {
		_, u, res := setupAuthorisedReservation(t, 1000, 300)
		err := u.DebitPrepaid(context.Background(), tenantID, res.ReservationID, 100, "", "cause-2", "corr-2")
		if !errors.Is(err, rating.ErrMissingEvidenceID) {
			t.Fatalf("expected ErrMissingEvidenceID, got %v", err)
		}
	})

	t.Run("debiting an already-debited reservation fails (no double debit)", func(t *testing.T) {
		_, u, res := setupAuthorisedReservation(t, 1000, 300)
		if err := u.DebitPrepaid(context.Background(), tenantID, res.ReservationID, 300, "ev-1", "cause-2", "corr-2"); err != nil {
			t.Fatalf("first debit failed: %v", err)
		}
		err := u.DebitPrepaid(context.Background(), tenantID, res.ReservationID, 300, "ev-2", "cause-3", "corr-3")
		if !errors.Is(err, rating.ErrInvalidTransition) {
			t.Fatalf("expected ErrInvalidTransition on double debit, got %v", err)
		}
	})

	t.Run("debiting an expired reservation fails and does not mutate balance", func(t *testing.T) {
		repo := newFakeRatingRepository()
		seedActiveBalance(repo, tenantID, subscriberID, accountID, customerID, "USD", 1000)
		u := newTestUsecase(repo)
		res, err := u.ReservePrepaid(context.Background(), tenantID, subscriberID, uuid.NewString(), "USD", 300, "cause-1", "corr-1", "trace-1")
		if err != nil {
			t.Fatalf("setup reservation failed: %v", err)
		}
		// Force expiry into the past directly on the stored reservation.
		stored, _ := repo.GetOCSReservation(context.Background(), tenantID, res.ReservationID)
		past := time.Now().UTC().Add(-1 * time.Minute)
		stored.ExpiresAt = &past
		_ = repo.UpdateOCSReservation(context.Background(), stored)

		err = u.DebitPrepaid(context.Background(), tenantID, res.ReservationID, 300, "ev-1", "cause-2", "corr-2")
		if !errors.Is(err, rating.ErrReservationExpired) {
			t.Fatalf("expected ErrReservationExpired, got %v", err)
		}

		ba := repo.balanceForSubscriber(tenantID, subscriberID)
		if ba.ReservedMinorUnits != 300 {
			t.Fatalf("expected reservation hold untouched after failed expired debit, got %d", ba.ReservedMinorUnits)
		}
	})

	t.Run("concurrent debits against same balance: only one should win in a single tx-managed pass", func(t *testing.T) {
		// This exercises the fake's optimistic locking under concurrent usecase
		// calls. Two goroutines attempt to debit two independent reservations
		// against the same balance account concurrently; both are legitimate
		// (separate reservations), and the final balance must reflect both debits
		// exactly with no lost update.
		repo := newFakeRatingRepository()
		seedActiveBalance(repo, tenantID, subscriberID, accountID, customerID, "USD", 1000)
		u := newTestUsecase(repo)

		res1, err := u.ReservePrepaid(context.Background(), tenantID, subscriberID, uuid.NewString(), "USD", 200, "cause-1", "corr-1", "trace-1")
		if err != nil {
			t.Fatalf("reserve 1 failed: %v", err)
		}
		res2, err := u.ReservePrepaid(context.Background(), tenantID, subscriberID, uuid.NewString(), "USD", 300, "cause-1", "corr-1", "trace-1")
		if err != nil {
			t.Fatalf("reserve 2 failed: %v", err)
		}

		var wg sync.WaitGroup
		errs := make(chan error, 2)
		wg.Add(2)
		go func() {
			defer wg.Done()
			errs <- u.DebitPrepaid(context.Background(), tenantID, res1.ReservationID, 200, "ev-1", "cause-2", "corr-2")
		}()
		go func() {
			defer wg.Done()
			errs <- u.DebitPrepaid(context.Background(), tenantID, res2.ReservationID, 300, "ev-2", "cause-3", "corr-3")
		}()
		wg.Wait()
		close(errs)

		for e := range errs {
			if e != nil {
				t.Fatalf("unexpected error from concurrent debit: %v", e)
			}
		}

		ba := repo.balanceForSubscriber(tenantID, subscriberID)
		if ba.BalanceMinorUnits != 500 {
			t.Fatalf("expected balance 1000-200-300=500 with no lost update, got %d", ba.BalanceMinorUnits)
		}
		if ba.ReservedMinorUnits != 0 {
			t.Fatalf("expected all reservation holds released, got %d", ba.ReservedMinorUnits)
		}
	})
}

// ─── ExpireStaleReservations ────────────────────────────────────────────────

func TestExpireStaleReservations(t *testing.T) {
	tenantID := uuid.NewString()
	subscriberID := uuid.NewString()
	accountID := uuid.NewString()
	customerID := uuid.NewString()

	t.Run("expires a RESERVED reservation whose window passed and releases the hold", func(t *testing.T) {
		repo := newFakeRatingRepository()
		seedActiveBalance(repo, tenantID, subscriberID, accountID, customerID, "USD", 1000)

		// Build a RESERVED (not authorised) reservation directly, bypassing
		// ReservePrepaid's auto-authorise, to test the timeout-release path.
		res := &rating.OCSReservation{}
		_, err := res.Request(uuid.NewString(), tenantID, nilUUID, uuid.NewString(), subscriberID, accountID, customerID,
			"", "", uuid.NewString(), "USD", "HALF_UP", "us-east-1", "US",
			"cause-1", "corr-1", "trace-1", "rating-charging", "system", 400)
		if err != nil {
			t.Fatalf("setup Request failed: %v", err)
		}
		past := time.Now().UTC().Add(-1 * time.Minute)
		if _, err := res.Reserve(past, "cause-1", "system"); err != nil {
			t.Fatalf("setup Reserve failed: %v", err)
		}
		if err := repo.CreateOCSReservation(context.Background(), res); err != nil {
			t.Fatalf("setup create reservation failed: %v", err)
		}
		ba := repo.balanceForSubscriber(tenantID, subscriberID)
		ba.ReservedMinorUnits = 400
		repo.seedBalanceAccount(ba)

		u := newTestUsecase(repo)
		count, err := u.ExpireStaleReservations(context.Background(), 10)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if count != 1 {
			t.Fatalf("expected 1 reservation expired, got %d", count)
		}

		updated, _ := repo.GetOCSReservation(context.Background(), tenantID, res.ReservationID)
		if updated.Status != rating.OCSStatusTimedOut {
			t.Fatalf("expected TIMED_OUT status, got %q", updated.Status)
		}

		gotBa := repo.balanceForSubscriber(tenantID, subscriberID)
		if gotBa.ReservedMinorUnits != 0 {
			t.Fatalf("expected reserved hold released to 0, got %d", gotBa.ReservedMinorUnits)
		}
	})

	t.Run("AUTHORISED-but-expired reservations are skipped, not force-expired", func(t *testing.T) {
		repo := newFakeRatingRepository()
		seedActiveBalance(repo, tenantID, subscriberID, accountID, customerID, "USD", 1000)
		u := newTestUsecase(repo)

		res, err := u.ReservePrepaid(context.Background(), tenantID, subscriberID, uuid.NewString(), "USD", 300, "cause-1", "corr-1", "trace-1")
		if err != nil {
			t.Fatalf("setup reservation failed: %v", err)
		}
		// res is now AUTHORISED (auto-authorised). Force its expiry into the past.
		stored, _ := repo.GetOCSReservation(context.Background(), tenantID, res.ReservationID)
		past := time.Now().UTC().Add(-1 * time.Minute)
		stored.ExpiresAt = &past
		_ = repo.UpdateOCSReservation(context.Background(), stored)

		count, err := u.ExpireStaleReservations(context.Background(), 10)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if count != 0 {
			t.Fatalf("expected AUTHORISED-but-expired reservation to be skipped, got count=%d", count)
		}

		unchanged, _ := repo.GetOCSReservation(context.Background(), tenantID, res.ReservationID)
		if unchanged.Status != rating.OCSStatusAuthorised {
			t.Fatalf("expected status to remain AUTHORISED, got %q", unchanged.Status)
		}
	})

	t.Run("no expired reservations returns zero without error", func(t *testing.T) {
		repo := newFakeRatingRepository()
		u := newTestUsecase(repo)
		count, err := u.ExpireStaleReservations(context.Background(), 10)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if count != 0 {
			t.Fatalf("expected 0, got %d", count)
		}
	})
}

// ─── RatePostpaidUsage ──────────────────────────────────────────────────────

func TestRatePostpaidUsage(t *testing.T) {
	tenantID := uuid.NewString()
	accountID := uuid.NewString()
	customerID := uuid.NewString()
	subscriberID := uuid.NewString()
	billCycleID := uuid.NewString()

	baseInput := func(amount int64) *RatePostpaidInput {
		return &RatePostpaidInput{
			TenantID:          tenantID,
			BrandID:           nilUUID,
			NormalisedUsageID: uuid.NewString(),
			RawRecordID:       uuid.NewString(),
			SubscriberID:      subscriberID,
			AccountID:         accountID,
			CustomerID:        customerID,
			ProductID:         uuid.NewString(),
			CatalogVersionID:  "cat_v1",
			CurrencyCode:      "USD",
			UsageType:         "DATA",
			// The test catalogue prices UNITS at 1 minor unit each, so the
			// rated amount equals the quantity.
			Quantity:          strconv.FormatInt(amount, 10),
			QuantityUnit:      "UNITS",
			UsageOccurredAt:   time.Now().UTC(),
			BillCycleID:       billCycleID,
			EvidenceID:        "ev-1",
			CausationID:       "cause-1",
			CorrelationID:     "corr-1",
			TraceID:           "trace-1",
		}
	}

	t.Run("first usage creates a new OPEN accumulation", func(t *testing.T) {
		repo := newFakeRatingRepository()
		u := newTestUsecase(repo)

		rc, err := u.RatePostpaidUsage(context.Background(), baseInput(150))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rc.BillCycleAccumulationID == "" {
			t.Fatalf("expected accumulation id to be linked to rated charge")
		}

		acc, err := repo.GetAccumulation(context.Background(), tenantID, billCycleID, accountID)
		if err != nil {
			t.Fatalf("unexpected error fetching accumulation: %v", err)
		}
		if acc == nil {
			t.Fatalf("expected accumulation to be created")
		}
		if acc.TotalAmountMinorUnits != 150 {
			t.Fatalf("expected accumulation total 150, got %d", acc.TotalAmountMinorUnits)
		}
		if acc.ChargeCount != 1 {
			t.Fatalf("expected charge count 1, got %d", acc.ChargeCount)
		}
		if acc.Status != "OPEN" {
			t.Fatalf("expected OPEN status, got %q", acc.Status)
		}
	})

	t.Run("second usage in same cycle accumulates onto the existing record", func(t *testing.T) {
		repo := newFakeRatingRepository()
		u := newTestUsecase(repo)

		if _, err := u.RatePostpaidUsage(context.Background(), baseInput(150)); err != nil {
			t.Fatalf("first usage failed: %v", err)
		}
		if _, err := u.RatePostpaidUsage(context.Background(), baseInput(250)); err != nil {
			t.Fatalf("second usage failed: %v", err)
		}

		acc, err := repo.GetAccumulation(context.Background(), tenantID, billCycleID, accountID)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if acc.TotalAmountMinorUnits != 400 {
			t.Fatalf("expected accumulated total 400, got %d", acc.TotalAmountMinorUnits)
		}
		if acc.ChargeCount != 2 {
			t.Fatalf("expected charge count 2, got %d", acc.ChargeCount)
		}
	})

	t.Run("each rated usage call appends an immutable RatedCharge (Class A, no overwrite)", func(t *testing.T) {
		repo := newFakeRatingRepository()
		u := newTestUsecase(repo)

		if _, err := u.RatePostpaidUsage(context.Background(), baseInput(150)); err != nil {
			t.Fatalf("first usage failed: %v", err)
		}
		if _, err := u.RatePostpaidUsage(context.Background(), baseInput(250)); err != nil {
			t.Fatalf("second usage failed: %v", err)
		}

		if len(repo.ratedCharges) != 2 {
			t.Fatalf("expected 2 distinct rated charge records appended, got %d", len(repo.ratedCharges))
		}
		if repo.ratedCharges[0].RatedChargeID == repo.ratedCharges[1].RatedChargeID {
			t.Fatalf("expected distinct rated charge ids for each usage event")
		}
	})

	t.Run("missing evidence id rejected by domain rule", func(t *testing.T) {
		repo := newFakeRatingRepository()
		u := newTestUsecase(repo)
		input := baseInput(100)
		input.EvidenceID = ""
		_, err := u.RatePostpaidUsage(context.Background(), input)
		if !errors.Is(err, rating.ErrMissingEvidenceID) {
			t.Fatalf("expected ErrMissingEvidenceID, got %v", err)
		}
	})

	t.Run("missing catalog version id rejected (ZN-ADR-008)", func(t *testing.T) {
		repo := newFakeRatingRepository()
		u := newTestUsecase(repo)
		input := baseInput(100)
		input.CatalogVersionID = ""
		_, err := u.RatePostpaidUsage(context.Background(), input)
		if err == nil {
			t.Fatalf("expected error for missing catalog_version_id")
		}
	})

	t.Run("negative quantity rejected", func(t *testing.T) {
		repo := newFakeRatingRepository()
		u := newTestUsecase(repo)
		input := baseInput(-1)
		_, err := u.RatePostpaidUsage(context.Background(), input)
		if !errors.Is(err, ErrInvalidQuantity) {
			t.Fatalf("expected ErrInvalidQuantity, got %v", err)
		}
	})

	t.Run("failure rolls back: no partial accumulation left behind", func(t *testing.T) {
		repo := newFakeRatingRepository()
		u := newTestUsecase(repo)

		// First succeed, to create the accumulation baseline.
		if _, err := u.RatePostpaidUsage(context.Background(), baseInput(100)); err != nil {
			t.Fatalf("first usage failed: %v", err)
		}

		// Now force the next accumulation update to fail; the tx wrapper must roll
		// back so the rated charge / outbox / accumulation are consistent.
		repo.updateBalanceErr = nil // not used in this path but kept explicit
		badInput := baseInput(50)
		badInput.EvidenceID = "" // triggers AppendRatedCharge failure AFTER accumulation would be read

		before, _ := repo.GetAccumulation(context.Background(), tenantID, billCycleID, accountID)

		_, err := u.RatePostpaidUsage(context.Background(), badInput)
		if err == nil {
			t.Fatalf("expected failure for missing evidence id")
		}

		after, _ := repo.GetAccumulation(context.Background(), tenantID, billCycleID, accountID)
		if after.TotalAmountMinorUnits != before.TotalAmountMinorUnits || after.ChargeCount != before.ChargeCount {
			t.Fatalf("expected accumulation unchanged after failed usage: before=%+v after=%+v", before, after)
		}
	})

	t.Run("different bill cycles get independent accumulations", func(t *testing.T) {
		repo := newFakeRatingRepository()
		u := newTestUsecase(repo)

		input1 := baseInput(100)
		input2 := baseInput(200)
		input2.BillCycleID = uuid.NewString()

		if _, err := u.RatePostpaidUsage(context.Background(), input1); err != nil {
			t.Fatalf("usage in cycle 1 failed: %v", err)
		}
		if _, err := u.RatePostpaidUsage(context.Background(), input2); err != nil {
			t.Fatalf("usage in cycle 2 failed: %v", err)
		}

		acc1, _ := repo.GetAccumulation(context.Background(), tenantID, billCycleID, accountID)
		acc2, _ := repo.GetAccumulation(context.Background(), tenantID, input2.BillCycleID, accountID)

		if acc1.TotalAmountMinorUnits != 100 {
			t.Fatalf("expected cycle 1 total 100, got %d", acc1.TotalAmountMinorUnits)
		}
		if acc2.TotalAmountMinorUnits != 200 {
			t.Fatalf("expected cycle 2 total 200, got %d", acc2.TotalAmountMinorUnits)
		}
	})

	t.Run("zero amount usage (free/zero-rated) accumulates without error", func(t *testing.T) {
		repo := newFakeRatingRepository()
		u := newTestUsecase(repo)

		rc, err := u.RatePostpaidUsage(context.Background(), baseInput(0))
		if err != nil {
			t.Fatalf("unexpected error for zero amount usage: %v", err)
		}
		if rc.AmountMinorUnits != 0 {
			t.Fatalf("expected zero amount, got %d", rc.AmountMinorUnits)
		}
	})
}

func TestPrepaidRetriesOnVersionConflict(t *testing.T) {
	tenantID := uuid.NewString()
	subscriberID := uuid.NewString()
	accountID := uuid.NewString()
	customerID := uuid.NewString()

	t.Run("reserve and debit succeed after transient version conflicts", func(t *testing.T) {
		repo := newFakeRatingRepository()
		seedActiveBalance(repo, tenantID, subscriberID, accountID, customerID, "USD", 1000)
		u := newTestUsecase(repo)

		repo.updateBalanceConflicts = 2
		res, err := u.ReservePrepaid(context.Background(), tenantID, subscriberID, uuid.NewString(), "USD", 300, "cause-1", "corr-1", "trace-1")
		if err != nil {
			t.Fatalf("reserve should succeed after retrying conflicts, got %v", err)
		}

		repo.updateBalanceConflicts = 2
		if err := u.DebitPrepaid(context.Background(), tenantID, res.ReservationID, 300, "ev-1", "cause-2", "corr-2"); err != nil {
			t.Fatalf("debit should succeed after retrying conflicts, got %v", err)
		}

		ba := repo.balanceForSubscriber(tenantID, subscriberID)
		if ba.BalanceMinorUnits != 700 || ba.ReservedMinorUnits != 0 {
			t.Fatalf("expected balance 700 reserved 0 (applied exactly once), got balance %d reserved %d", ba.BalanceMinorUnits, ba.ReservedMinorUnits)
		}
	})

	t.Run("persistent conflict gives up and leaves no partial state", func(t *testing.T) {
		repo := newFakeRatingRepository()
		seedActiveBalance(repo, tenantID, subscriberID, accountID, customerID, "USD", 1000)
		u := newTestUsecase(repo)

		res, err := u.ReservePrepaid(context.Background(), tenantID, subscriberID, uuid.NewString(), "USD", 300, "cause-1", "corr-1", "trace-1")
		if err != nil {
			t.Fatalf("reserve failed: %v", err)
		}

		repo.updateBalanceConflicts = maxVersionConflictAttempts
		err = u.DebitPrepaid(context.Background(), tenantID, res.ReservationID, 300, "ev-1", "cause-2", "corr-2")
		if !errors.Is(err, rating.ErrVersionConflict) {
			t.Fatalf("expected ErrVersionConflict after exhausting retries, got %v", err)
		}

		ba := repo.balanceForSubscriber(tenantID, subscriberID)
		if ba.BalanceMinorUnits != 1000 || ba.ReservedMinorUnits != 300 {
			t.Fatalf("expected untouched balance 1000 reserved 300, got balance %d reserved %d", ba.BalanceMinorUnits, ba.ReservedMinorUnits)
		}
	})
}
