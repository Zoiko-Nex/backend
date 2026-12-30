package postgres_test

import (
	"context"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/identity-tenancy/internal/domain/mfa"
	"zoikonex/identity-tenancy/internal/repository/postgres"
	mfaUC "zoikonex/identity-tenancy/internal/usecase/mfa"
)

func TestStepUpAgainstPostgreSQL(t *testing.T) {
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
	u := mfaUC.NewUsecase(postgres.NewMFARepository(pool), postgres.NewTenantPolicyRepository(pool), postgres.NewOutboxRepository(pool), postgres.NewTxManager(pool))
	secret, err := mfa.GenerateSecret()
	if err != nil {
		t.Fatal(err)
	}
	person := func(secret *string) string {
		id := uuid.NewString()
		if _, err := pool.Exec(ctx, `INSERT INTO credential.authenticators (identity_id, password_hash, mfa_secret, mfa_enrolled_at)
			VALUES ($1::uuid, 'x', $2::varchar, CASE WHEN $2::varchar IS NOT NULL THEN NOW() END)`, id, secret); err != nil {
			t.Fatal(err)
		}
		return id
	}
	tenant := uuid.NewString()
	right := func() string {
		c, err := mfa.Code(secret, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	confirm := func(id, code string) error { return u.StepUp(ctx, id, tenant, "billing.write-off", code) }

	me := person(&secret)
	if err := confirm(me, right()); err != nil {
		t.Fatalf("the right code: %v", err)
	}
	if err := confirm(person(nil), right()); !errors.Is(err, mfa.ErrNotEnrolled) {
		t.Fatalf("no second factor: %v", err)
	}
	// Ten guesses at the same time: only five are looked at.
	var wg sync.WaitGroup
	var mu sync.Mutex
	wrong, stopped := 0, 0
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := confirm(me, "not-a-code")
			mu.Lock()
			defer mu.Unlock()
			switch {
			case errors.Is(err, mfa.ErrInvalidCode):
				wrong++
			case errors.Is(err, mfa.ErrTooManyAttempts):
				stopped++
			default:
				t.Errorf("a wrong code: %v", err)
			}
		}()
	}
	wg.Wait()
	if wrong != mfa.MaxChallengeAttempts || stopped != 10-mfa.MaxChallengeAttempts {
		t.Fatalf("%d looked at, %d stopped", wrong, stopped)
	}
	if err := confirm(me, right()); !errors.Is(err, mfa.ErrTooManyAttempts) {
		t.Fatalf("the right code after too many wrong ones: %v", err)
	}
	if err := confirm(person(&secret), right()); err != nil {
		t.Fatalf("someone else was stopped too: %v", err)
	}
}
