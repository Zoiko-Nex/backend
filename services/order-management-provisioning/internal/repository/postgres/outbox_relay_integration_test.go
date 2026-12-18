//go:build integration

package postgres_test

// Database-backed tests for the outbox relay store (migration 000007): claiming
// in a transaction, disjoint claims across concurrent relays, reclaiming after a
// stopped relay's lease, retry with backoff, and parking after the attempt limit.
//
//	OMP_INTEGRATION_DSN='postgres://…/omp?sslmode=disable' \
//	  go test -tags integration ./internal/repository/postgres/ -run IntegrationOutbox -v

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	pgstore "zoikonex/order-management-provisioning/internal/repository/postgres"
)

// relayClaimAll is larger than any test database's outbox, so a claim reaches
// the rows a test inserted however many older rows other tests left behind.
const relayClaimAll = 100000

func insertOutboxRow(t *testing.T, e env) string {
	t.Helper()
	var id string
	if err := e.pool.QueryRow(context.Background(), `
		INSERT INTO ordering.outbox (aggregate_id, aggregate_type, event_type, payload_json)
		VALUES ($1, 'it-relay', 'ordering.order.created.v1', '{}')
		RETURNING outbox_id::text`, uuid()).Scan(&id); err != nil {
		t.Fatalf("insert outbox row: %v", err)
	}
	return id
}

func outboxRow(t *testing.T, e env, id string) (status string, retries int, lastError string, available bool) {
	t.Helper()
	if err := e.pool.QueryRow(context.Background(), `
		SELECT status, retry_count, COALESCE(last_error, ''), (available_at IS NULL OR available_at <= NOW())
		  FROM ordering.outbox WHERE outbox_id = $1::uuid`, id).Scan(&status, &retries, &lastError, &available); err != nil {
		t.Fatalf("read outbox row: %v", err)
	}
	return
}

func claimedIDs(t *testing.T, store *pgstore.OutboxRelayStore, limit int) map[string]bool {
	t.Helper()
	msgs, err := store.ClaimPending(context.Background(), limit)
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	out := map[string]bool{}
	for _, m := range msgs {
		out[m.ID] = true
	}
	return out
}

// The outbox stores and publishes the name the domain gave the event, in the
// column the relay routes on and in the envelope consumers read.
func TestIntegrationOutboxStoresCanonicalEventNames(t *testing.T) {
	e := setup(t)
	o := newOrder(t, e, uuid())
	var column, envelope string
	if err := e.pool.QueryRow(context.Background(), `
		SELECT event_type, payload_json->>'event_type'
		  FROM ordering.outbox WHERE aggregate_id = $1`, o.OrderID).Scan(&column, &envelope); err != nil {
		t.Fatalf("read the order's outbox row: %v", err)
	}
	if column != "ordering.order.created.v1" || envelope != column {
		t.Fatalf("stored as %q / envelope %q; want ordering.order.created.v1 in both", column, envelope)
	}
}

// Relays running at the same time never claim the same row, and between them
// claim every row.
func TestIntegrationOutboxConcurrentRelaysClaimDisjointRows(t *testing.T) {
	e := setup(t)
	mine := map[string]bool{}
	for range 40 {
		mine[insertOutboxRow(t, e)] = true
	}

	const relays = 4
	var mu sync.Mutex
	claims := map[string]int{}
	var wg sync.WaitGroup
	for range relays {
		wg.Add(1)
		go func() {
			defer wg.Done()
			store := pgstore.NewOutboxRelayStore(e.pool, time.Hour, 0)
			for {
				msgs, err := store.ClaimPending(context.Background(), 3)
				if err != nil {
					t.Errorf("claim: %v", err)
					return
				}
				if len(msgs) == 0 {
					return
				}
				mu.Lock()
				for _, m := range msgs {
					claims[m.ID]++
				}
				mu.Unlock()
			}
		}()
	}
	wg.Wait()

	for id := range mine {
		switch n := claims[id]; n {
		case 1:
		case 0:
			t.Errorf("row %s was never claimed", id)
		default:
			t.Errorf("row %s was claimed %d times", id, n)
		}
		if status, _, _, _ := outboxRow(t, e, id); status != "PUBLISHING" {
			t.Errorf("claimed row %s is %s, want PUBLISHING", id, status)
		}
	}
}

// A claimed row is not handed out again while its claim is live. A claim older
// than the lease (its relay stopped before recording an outcome) is.
func TestIntegrationOutboxStaleClaimIsReclaimed(t *testing.T) {
	e := setup(t)
	store := pgstore.NewOutboxRelayStore(e.pool, time.Hour, 0)
	id := insertOutboxRow(t, e)

	if !claimedIDs(t, store, relayClaimAll)[id] {
		t.Fatal("a pending row was not claimed")
	}
	if claimedIDs(t, store, relayClaimAll)[id] {
		t.Fatal("a row under a live claim was claimed again")
	}
	if _, err := e.pool.Exec(context.Background(),
		`UPDATE ordering.outbox SET claimed_at = NOW() - INTERVAL '2 hours' WHERE outbox_id = $1::uuid`, id); err != nil {
		t.Fatal(err)
	}
	if !claimedIDs(t, store, relayClaimAll)[id] {
		t.Fatal("a claim older than the lease was not taken again")
	}
}

// A failed publish returns the row to PENDING after a backoff, keeping the
// error, and the row is parked as FAILED once it reaches the attempt limit.
func TestIntegrationOutboxFailedPublishIsRetriedThenParked(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	store := pgstore.NewOutboxRelayStore(e.pool, time.Hour, 2)
	id := insertOutboxRow(t, e)

	claimedIDs(t, store, relayClaimAll)
	if err := store.MarkFailed(ctx, id, "kafka: broker unavailable"); err != nil {
		t.Fatal(err)
	}
	status, retries, lastError, available := outboxRow(t, e, id)
	if status != "PENDING" || retries != 1 || lastError != "kafka: broker unavailable" || available {
		t.Fatalf("after one failure: status=%s retries=%d error=%q available=%v; want PENDING, 1, the error, backing off",
			status, retries, lastError, available)
	}
	if claimedIDs(t, store, relayClaimAll)[id] {
		t.Fatal("a row was claimed again before its backoff ended")
	}

	if _, err := e.pool.Exec(ctx,
		`UPDATE ordering.outbox SET available_at = NOW() - INTERVAL '1 second' WHERE outbox_id = $1::uuid`, id); err != nil {
		t.Fatal(err)
	}
	if !claimedIDs(t, store, relayClaimAll)[id] {
		t.Fatal("a row past its backoff was not claimed")
	}
	if err := store.MarkFailed(ctx, id, "kafka: broker unavailable"); err != nil {
		t.Fatal(err)
	}
	if status, retries, _, _ := outboxRow(t, e, id); status != "FAILED" || retries != 2 {
		t.Fatalf("at the attempt limit: status=%s retries=%d; want FAILED, 2", status, retries)
	}
	if claimedIDs(t, store, relayClaimAll)[id] {
		t.Fatal("a parked row was claimed")
	}
}

// Only a claimed row is marked processed, and a processed row is never claimed.
func TestIntegrationOutboxProcessedOnlyFromAClaim(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	store := pgstore.NewOutboxRelayStore(e.pool, time.Hour, 0)
	id := insertOutboxRow(t, e)

	if err := store.MarkProcessed(ctx, id); err != nil {
		t.Fatal(err)
	}
	if status, _, _, _ := outboxRow(t, e, id); status != "PENDING" {
		t.Fatalf("an unclaimed row was marked %s", status)
	}
	claimedIDs(t, store, relayClaimAll)
	if err := store.MarkProcessed(ctx, id); err != nil {
		t.Fatal(err)
	}
	var status string
	var processed bool
	if err := e.pool.QueryRow(ctx,
		`SELECT status, processed_at IS NOT NULL FROM ordering.outbox WHERE outbox_id = $1::uuid`, id).Scan(&status, &processed); err != nil {
		t.Fatal(err)
	}
	if status != "PROCESSED" || !processed {
		t.Fatalf("status=%s processed_at set=%v; want PROCESSED with processed_at", status, processed)
	}
	if claimedIDs(t, store, relayClaimAll)[id] {
		t.Fatal("a processed row was claimed")
	}
}

// A long publish error is cut to fit, never through a multi-byte character:
// Postgres refuses invalid UTF-8, and the failure would go unrecorded.
func TestIntegrationOutboxLongErrorIsCutOnACharacter(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	store := pgstore.NewOutboxRelayStore(e.pool, time.Hour, 5)
	id := insertOutboxRow(t, e)
	claimedIDs(t, store, relayClaimAll)

	reason := "x" + strings.Repeat("é", 1000) // byte 1000 falls inside a character
	if err := store.MarkFailed(ctx, id, reason); err != nil {
		t.Fatalf("mark failed: %v", err)
	}
	status, retries, lastError, _ := outboxRow(t, e, id)
	if status != "PENDING" || retries != 1 || len(lastError) == 0 || len(lastError) > 1000 || !utf8.ValidString(lastError) {
		t.Fatalf("status=%s retries=%d error length=%d valid=%v; want PENDING, 1, a valid error of at most 1000 bytes",
			status, retries, len(lastError), utf8.ValidString(lastError))
	}
}
