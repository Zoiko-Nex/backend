package postgres

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"zoikonex/order-management-provisioning/internal/domain/outbox"
)

type outboxRepository struct {
	pool *pgxpool.Pool
}

func NewOutboxRepository(pool *pgxpool.Pool) outbox.OutboxRepository {
	return &outboxRepository{pool: pool}
}

type eventEnvelope struct {
	EventID       string          `json:"event_id"`
	EventType     string          `json:"event_type"`
	AggregateID   string          `json:"aggregate_id"`
	AggregateType string          `json:"aggregate_type"`
	OccurredAt    time.Time       `json:"occurred_at"`
	Payload       json.RawMessage `json:"payload"`
}

// canonicalEventName matches domain.entity.action.vN (CLAUDE.md §10): lower
// snake_case segments, at least three before the version.
var canonicalEventName = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*){2,}\.v[1-9][0-9]*$`)

// ErrNonCanonicalEventName is returned for an event type that is not a
// versioned domain.entity.action.vN name.
var ErrNonCanonicalEventName = fmt.Errorf("outbox: event type is not a canonical domain.entity.action.vN name")

// eventName returns the name an event is stored and published under.
//
// The domain already names every event it emits canonically
// (ordering.order.activated.v1, provisioning.record.activated.v1, …), so the
// name is published exactly as the domain gave it. Anything else is refused,
// which fails the transaction writing the state change: a name that consumers
// cannot route is a bug to surface, not to rewrite. (The previous mapping
// rewrote every unrecognised name into ordering.unknown.<name>.v1, which turned
// every order, provisioning and SIM event into an unroutable one.)
func eventName(eventType string) (string, error) {
	if !canonicalEventName.MatchString(eventType) {
		return "", fmt.Errorf("%w: %q", ErrNonCanonicalEventName, eventType)
	}
	return eventType, nil
}

func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func (r *outboxRepository) Create(ctx context.Context, msg *outbox.Outbox) error {
	db := GetQueryer(ctx, r.pool)

	name, err := eventName(msg.EventType)
	if err != nil {
		return err
	}
	payload := json.RawMessage(msg.PayloadJSON)
	envelope := eventEnvelope{
		EventID:       newUUID(),
		EventType:     name,
		AggregateID:   msg.AggregateID,
		AggregateType: msg.AggregateType,
		OccurredAt:    time.Now().UTC(),
		Payload:       payload,
	}
	envelopeJSON, err := json.Marshal(envelope)
	if err != nil {
		return fmt.Errorf("outbox marshal envelope: %w", err)
	}

	_, err = db.Exec(ctx, `
		INSERT INTO ordering.outbox (
			outbox_id, aggregate_id, aggregate_type,
			event_type, payload_json, status, created_at
		) VALUES (
			gen_random_uuid(), $1, $2,
			$3, $4, 'PENDING', NOW()
		)
	`,
		msg.AggregateID, msg.AggregateType,
		name, string(envelopeJSON),
	)
	if err != nil {
		return fmt.Errorf("outbox insert: %w", err)
	}
	return nil
}

// ─── Relay store ─────────────────────────────────────────────────────────────

// Relay defaults. The lease must outlast a whole batch's publishing, because a
// claim older than it is taken again by another relay (a duplicate publish,
// which consumers absorb by event_id, but still a waste).
const (
	DefaultOutboxClaimLease  = 5 * time.Minute
	DefaultOutboxMaxAttempts = 20
	outboxMaxBackoff         = 5 * time.Minute
	outboxLastErrorMaxLength = 1000
)

// OutboxRelayStore is the relay's side of the outbox: it claims rows, and
// records each publish's outcome. Delivery is at least once.
type OutboxRelayStore struct {
	pool        *pgxpool.Pool
	lease       time.Duration
	maxAttempts int
}

// NewOutboxRelayStore builds the relay store. A non-positive lease or attempt
// limit takes the default.
func NewOutboxRelayStore(pool *pgxpool.Pool, lease time.Duration, maxAttempts int) *OutboxRelayStore {
	if lease <= 0 {
		lease = DefaultOutboxClaimLease
	}
	if maxAttempts <= 0 {
		maxAttempts = DefaultOutboxMaxAttempts
	}
	return &OutboxRelayStore{pool: pool, lease: lease, maxAttempts: maxAttempts}
}

// ClaimPending claims up to limit rows for publishing, oldest first.
//
// The rows are locked with FOR UPDATE SKIP LOCKED and marked PUBLISHING inside
// one transaction, so a concurrent relay neither waits on them nor reads them,
// and once committed the claim outlives the transaction. A row is claimable when
// it is PENDING and past its backoff, or PUBLISHING with a claim older than the
// lease: its relay stopped between claiming and recording the outcome, so the
// event may or may not have been published and is published again.
func (s *OutboxRelayStore) ClaimPending(ctx context.Context, limit int) ([]outbox.Outbox, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("outbox claim: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	rows, err := tx.Query(ctx, `
		WITH next AS (
			SELECT outbox_id
			  FROM ordering.outbox
			 WHERE (status = 'PENDING' AND (available_at IS NULL OR available_at <= NOW()))
			    OR (status = 'PUBLISHING' AND claimed_at < NOW() - make_interval(secs => $2))
			 ORDER BY created_at ASC
			 LIMIT $1
			 FOR UPDATE SKIP LOCKED
		)
		UPDATE ordering.outbox o
		   SET status = 'PUBLISHING', claimed_at = NOW()
		  FROM next
		 WHERE o.outbox_id = next.outbox_id
		RETURNING o.outbox_id, o.aggregate_id, o.aggregate_type,
		          o.event_type, o.payload_json, o.status, o.created_at
	`, limit, s.lease.Seconds())
	if err != nil {
		return nil, fmt.Errorf("outbox claim: %w", err)
	}
	var msgs []outbox.Outbox
	for rows.Next() {
		var m outbox.Outbox
		if err := rows.Scan(
			&m.ID, &m.AggregateID, &m.AggregateType,
			&m.EventType, &m.PayloadJSON, &m.Status, &m.CreatedAt,
		); err != nil {
			rows.Close()
			return nil, fmt.Errorf("outbox claim scan: %w", err)
		}
		msgs = append(msgs, m)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("outbox claim: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("outbox claim: commit: %w", err)
	}
	// UPDATE … RETURNING does not keep the CTE's order.
	sort.SliceStable(msgs, func(i, j int) bool { return msgs[i].CreatedAt.Before(msgs[j].CreatedAt) })
	return msgs, nil
}

// MarkProcessed records a successful publish of a claimed row.
func (s *OutboxRelayStore) MarkProcessed(ctx context.Context, id string) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE ordering.outbox
		   SET status = 'PROCESSED', processed_at = NOW(), claimed_at = NULL, available_at = NULL
		 WHERE outbox_id = $1::uuid AND status = 'PUBLISHING'
	`, id)
	if err != nil {
		return fmt.Errorf("outbox mark_processed: %w", err)
	}
	return nil
}

// MarkFailed records a failed publish of a claimed row. The row returns to
// PENDING after an exponential backoff (1 s doubling, capped at 5 min) and is
// parked as FAILED once it has failed maxAttempts times. A parked row keeps
// its last_error and is republished by setting it back to PENDING.
func (s *OutboxRelayStore) MarkFailed(ctx context.Context, id, reason string) error {
	if len(reason) > outboxLastErrorMaxLength {
		// Cut on a byte count, then drop a character split by the cut: Postgres
		// refuses invalid UTF-8, and a refused update would leave the row
		// claimed with its failure unrecorded.
		reason = strings.ToValidUTF8(reason[:outboxLastErrorMaxLength], "")
	}
	_, err := s.pool.Exec(ctx, `
		UPDATE ordering.outbox
		   SET retry_count  = retry_count + 1,
		       last_error   = $2,
		       claimed_at   = NULL,
		       status       = CASE WHEN retry_count + 1 >= $3 THEN 'FAILED' ELSE 'PENDING' END,
		       available_at = NOW() + make_interval(secs => LEAST(power(2, retry_count), $4))
		 WHERE outbox_id = $1::uuid AND status = 'PUBLISHING'
	`, id, reason, s.maxAttempts, outboxMaxBackoff.Seconds())
	if err != nil {
		return fmt.Errorf("outbox mark_failed: %w", err)
	}
	return nil
}
