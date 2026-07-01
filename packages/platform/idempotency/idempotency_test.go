package idempotency

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestMemoryStore_LockThenReplay(t *testing.T) {
	s := NewMemoryStore(time.Hour)
	ctx := context.Background()
	const tenant, key, fp = "t1", "idem-1", "fp-abc"

	// First call acquires the lock (no cached result yet).
	entry, found, err := s.GetOrLock(ctx, tenant, key, fp)
	if err != nil || found || entry != nil {
		t.Fatalf("first GetOrLock: want (nil,false,nil), got (%v,%v,%v)", entry, found, err)
	}

	// A concurrent call with the same key+fingerprint sees the lock as a conflict.
	if _, _, err := s.GetOrLock(ctx, tenant, key, fp); err != ErrLockConflict {
		t.Fatalf("concurrent GetOrLock: want ErrLockConflict, got %v", err)
	}

	// Complete caches the response; replay returns it.
	if err := s.Complete(ctx, tenant, key, 201, json.RawMessage(`{"id":"x"}`)); err != nil {
		t.Fatalf("Complete: %v", err)
	}
	entry, found, err = s.GetOrLock(ctx, tenant, key, fp)
	if err != nil || !found {
		t.Fatalf("replay: want cached hit, got found=%v err=%v", found, err)
	}
	if entry.StatusCode != 201 || string(entry.ResultJSON) != `{"id":"x"}` {
		t.Fatalf("replay payload mismatch: %+v", entry)
	}
}

func TestMemoryStore_FingerprintMismatchRejected(t *testing.T) {
	s := NewMemoryStore(time.Hour)
	ctx := context.Background()
	const tenant, key = "t1", "idem-2"

	if _, _, err := s.GetOrLock(ctx, tenant, key, "fp-original"); err != nil {
		t.Fatalf("initial lock: %v", err)
	}
	// Same key, DIFFERENT payload fingerprint → must be rejected, never replayed.
	if _, _, err := s.GetOrLock(ctx, tenant, key, "fp-different"); err != ErrFingerprintMismatch {
		t.Fatalf("want ErrFingerprintMismatch, got %v", err)
	}
}

func TestMemoryStore_ReleaseAllowsRetry(t *testing.T) {
	s := NewMemoryStore(time.Hour)
	ctx := context.Background()
	const tenant, key, fp = "t1", "idem-3", "fp"

	if _, _, err := s.GetOrLock(ctx, tenant, key, fp); err != nil {
		t.Fatalf("lock: %v", err)
	}
	if err := s.Release(ctx, tenant, key); err != nil {
		t.Fatalf("release: %v", err)
	}
	// After release the key is free to be re-acquired (handler failed, client retries).
	if _, found, err := s.GetOrLock(ctx, tenant, key, fp); err != nil || found {
		t.Fatalf("post-release lock: want fresh lock, got found=%v err=%v", found, err)
	}
}

func TestFingerprint_StableAndPayloadSensitive(t *testing.T) {
	a := Fingerprint("POST", "/v1/invoices", []byte(`{"amount":100}`))
	b := Fingerprint("POST", "/v1/invoices", []byte(`{"amount":100}`))
	c := Fingerprint("POST", "/v1/invoices", []byte(`{"amount":200}`))
	d := Fingerprint("POST", "/v1/credit-notes", []byte(`{"amount":100}`))
	if a != b {
		t.Fatal("fingerprint not stable for identical input")
	}
	if a == c {
		t.Fatal("fingerprint should differ when body differs")
	}
	if a == d {
		t.Fatal("fingerprint should differ when path differs")
	}
}
