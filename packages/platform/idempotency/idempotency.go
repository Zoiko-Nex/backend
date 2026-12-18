// Package idempotency provides a server-side idempotency key store for ZoikoNex services.
//
// Consumers of the outbox (ZN-ADR-010) and HTTP/gRPC handlers that accept
// client-supplied Idempotency-Key headers use this store to detect and safely
// deduplicate repeated requests.
//
// Usage:
//
//	store := idempotency.NewRedisStore(redisClient, "billing-invoice", 72*time.Hour)
//
//	result, found, err := store.GetOrLock(ctx, key)
//	if found {
//	    return result, nil // return cached response
//	}
//	// process request...
//	err = store.Complete(ctx, key, response)
package idempotency

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// ErrLockConflict is returned when another request is currently processing the same key.
var ErrLockConflict = errors.New("idempotency: key is locked by a concurrent request")

// ErrKeyExpired is returned when the stored result has expired.
var ErrKeyExpired = errors.New("idempotency: key has expired")

// ErrOutcomeUnknown is returned for a key still LOCKED long after any request
// could hold it: the process running the request stopped between taking the
// lock and recording the response. Whether the request's effect was committed
// is unknown, so it is neither replayed nor run again. The caller must check
// the resource's state and, if needed, retry with a new key.
var ErrOutcomeUnknown = errors.New("idempotency: the request holding this key was interrupted; its outcome is unknown")

// StaleLockAfter is how long a LOCKED key can belong to a request that is
// still running. HTTP write timeouts are 10–70 s, but a write timeout ends the
// response, not the handler, so what bounds a live request is the calls it
// makes. The longest is an integration-ecosystem provider read, bounded in
// code (invocation.MaxAttemptsCeiling, MaxAttemptTimeout, the 30 s backoff cap
// and the 60 s Nexus login limit): at most 3 attempts of 2 minutes, 2 backoffs
// and 2 logins, about 9 minutes; a write, attempted once and renewed once on a
// refused token, about 6 minutes. CONNECTOR_MAX_ATTEMPTS above 3 is refused at
// startup. A lock older than this was left by a stopped process. If a
// request ever did run longer, the answer errs safe: the retry is told the
// outcome is unknown, never run again.
const StaleLockAfter = 15 * time.Minute

// StaleLock is a key left LOCKED by an interrupted request.
type StaleLock struct {
	TenantID  string
	Key       string
	CreatedAt time.Time
}

// StaleLockLister is implemented by durable stores that can list keys left
// LOCKED since before a cutoff. The Sweeper reports them; nothing releases
// them, because the interrupted request's effect may have been committed.
type StaleLockLister interface {
	ListStaleLocks(ctx context.Context, lockedBefore time.Time, limit int) ([]StaleLock, error)
}

// ErrFingerprintMismatch is returned when a key is replayed with a different
// request payload than the one that originally acquired it (P1-4). The caller
// must reject this with 422, never return the original response.
var ErrFingerprintMismatch = errors.New("idempotency: key reused with a different request payload")

// Status represents the current state of an idempotency key entry.
type Status string

const (
	// StatusLocked means a request is currently being processed.
	StatusLocked Status = "LOCKED"
	// StatusCompleted means a response is stored and can be returned.
	StatusCompleted Status = "COMPLETED"
)

// Entry holds the stored state for an idempotency key.
type Entry struct {
	Key         string          `json:"key"`
	ServiceID   string          `json:"service_id"`
	Status      Status          `json:"status"`
	Fingerprint string          `json:"fingerprint"`
	StatusCode  int             `json:"status_code,omitempty"`
	ResultJSON  json.RawMessage `json:"result,omitempty"`
	CreatedAt   time.Time       `json:"created_at"`
	CompletedAt *time.Time      `json:"completed_at,omitempty"`
}

// Store defines the idempotency store interface.
// Implementations: RedisStore (production), MemoryStore (tests).
type Store interface {
	// GetOrLock returns an existing completed entry if found, or acquires a lock
	// for the given key so the caller can process the request exclusively.
	// fingerprint binds the key to a specific request payload (P1-4).
	// Returns (entry, true, nil) if a completed result with a matching fingerprint exists.
	// Returns (nil, false, nil) if the lock was acquired (no existing result).
	// Returns (nil, false, ErrLockConflict) if another request holds the lock.
	// Returns (nil, false, ErrFingerprintMismatch) if the key exists with a different fingerprint.
	GetOrLock(ctx context.Context, tenantID, key, fingerprint string) (*Entry, bool, error)

	// Complete stores the result + HTTP status for a completed request and releases the lock.
	Complete(ctx context.Context, tenantID, key string, statusCode int, result json.RawMessage) error

	// Release releases a lock without storing a result (on processing failure).
	Release(ctx context.Context, tenantID, key string) error

	// IsProcessed checks whether an event_id has been processed (for event consumer dedup).
	// Separate from GetOrLock which is for API-level idempotency.
	IsProcessed(ctx context.Context, serviceID, eventID string) (bool, error)

	// MarkProcessed records that an event_id has been processed.
	MarkProcessed(ctx context.Context, serviceID, eventID string) error
}

// MemoryStore is an in-process idempotency store for unit testing.
// NOT suitable for production (not distributed).
type MemoryStore struct {
	ttl     time.Duration
	entries map[string]*Entry
	events  map[string]bool
}

// NewMemoryStore creates a MemoryStore with the given TTL.
func NewMemoryStore(ttl time.Duration) *MemoryStore {
	return &MemoryStore{
		ttl:     ttl,
		entries: make(map[string]*Entry),
		events:  make(map[string]bool),
	}
}

func (m *MemoryStore) storeKey(tenantID, key string) string {
	return fmt.Sprintf("%s:%s", tenantID, key)
}

func (m *MemoryStore) GetOrLock(ctx context.Context, tenantID, key, fingerprint string) (*Entry, bool, error) {
	k := m.storeKey(tenantID, key)
	if e, ok := m.entries[k]; ok {
		if e.Fingerprint != "" && e.Fingerprint != fingerprint {
			return nil, false, ErrFingerprintMismatch
		}
		if e.Status == StatusLocked {
			return nil, false, ErrLockConflict
		}
		if e.Status == StatusCompleted {
			return e, true, nil
		}
	}
	m.entries[k] = &Entry{
		Key:         key,
		ServiceID:   tenantID,
		Status:      StatusLocked,
		Fingerprint: fingerprint,
		CreatedAt:   time.Now().UTC(),
	}
	return nil, false, nil
}

func (m *MemoryStore) Complete(ctx context.Context, tenantID, key string, statusCode int, result json.RawMessage) error {
	k := m.storeKey(tenantID, key)
	now := time.Now().UTC()
	fp := ""
	if e, ok := m.entries[k]; ok {
		fp = e.Fingerprint
	}
	m.entries[k] = &Entry{
		Key:         key,
		ServiceID:   tenantID,
		Status:      StatusCompleted,
		Fingerprint: fp,
		StatusCode:  statusCode,
		ResultJSON:  result,
		CreatedAt:   now,
		CompletedAt: &now,
	}
	return nil
}

func (m *MemoryStore) Release(ctx context.Context, tenantID, key string) error {
	delete(m.entries, m.storeKey(tenantID, key))
	return nil
}

func (m *MemoryStore) IsProcessed(ctx context.Context, serviceID, eventID string) (bool, error) {
	return m.events[fmt.Sprintf("%s:%s", serviceID, eventID)], nil
}

func (m *MemoryStore) MarkProcessed(ctx context.Context, serviceID, eventID string) error {
	m.events[fmt.Sprintf("%s:%s", serviceID, eventID)] = true
	return nil
}
