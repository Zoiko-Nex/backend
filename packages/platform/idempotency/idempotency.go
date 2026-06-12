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
	Key        string          `json:"key"`
	ServiceID  string          `json:"service_id"`
	Status     Status          `json:"status"`
	ResultJSON json.RawMessage `json:"result,omitempty"`
	CreatedAt  time.Time       `json:"created_at"`
	CompletedAt *time.Time     `json:"completed_at,omitempty"`
}

// Store defines the idempotency store interface.
// Implementations: RedisStore (production), MemoryStore (tests).
type Store interface {
	// GetOrLock returns an existing completed entry if found, or acquires a lock
	// for the given key so the caller can process the request exclusively.
	// Returns (entry, true, nil) if a completed result exists.
	// Returns (nil, false, nil) if the lock was acquired (no existing result).
	// Returns (nil, false, ErrLockConflict) if another request holds the lock.
	GetOrLock(ctx context.Context, tenantID, key string) (*Entry, bool, error)

	// Complete stores the result for a completed request and releases the lock.
	Complete(ctx context.Context, tenantID, key string, result json.RawMessage) error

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

func (m *MemoryStore) GetOrLock(ctx context.Context, tenantID, key string) (*Entry, bool, error) {
	k := m.storeKey(tenantID, key)
	if e, ok := m.entries[k]; ok {
		if e.Status == StatusLocked {
			return nil, false, ErrLockConflict
		}
		if e.Status == StatusCompleted {
			return e, true, nil
		}
	}
	m.entries[k] = &Entry{
		Key:       key,
		ServiceID: tenantID,
		Status:    StatusLocked,
		CreatedAt: time.Now().UTC(),
	}
	return nil, false, nil
}

func (m *MemoryStore) Complete(ctx context.Context, tenantID, key string, result json.RawMessage) error {
	k := m.storeKey(tenantID, key)
	now := time.Now().UTC()
	m.entries[k] = &Entry{
		Key:         key,
		Status:      StatusCompleted,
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
