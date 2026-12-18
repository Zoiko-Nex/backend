package invocation

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	dominv "zoikonex/integration-ecosystem/internal/domain/invocation"
)

// How a request is answered when its Idempotency-Key was claimed first by
// another one. A claim never settled is "in progress" while its request could
// still be running and "outcome unknown" once it cannot be; neither sends
// anything, and a settled claim replays the recorded result whatever its age.
func TestReplayClaimDistinguishesInProgressFromOutcomeUnknown(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	recorded, _ := json.Marshal(Result{InvocationID: "inv-1", Outcome: dominv.OutcomeSuccess})

	cases := []struct {
		name  string
		claim dominv.KeyClaim
		want  error
	}{
		{"in flight, just claimed", dominv.KeyClaim{Fingerprint: "f", State: dominv.KeyInFlight, CreatedAt: now.Add(-time.Minute)}, ErrIdempotencyInProgress},
		{"in flight, at the threshold", dominv.KeyClaim{Fingerprint: "f", State: dominv.KeyInFlight, CreatedAt: now.Add(-StaleClaimAfter)}, ErrIdempotencyInProgress},
		{"in flight, past the threshold", dominv.KeyClaim{Fingerprint: "f", State: dominv.KeyInFlight, CreatedAt: now.Add(-StaleClaimAfter - time.Second)}, ErrIdempotencyOutcomeUnknown},
		{"in flight, age unknown", dominv.KeyClaim{Fingerprint: "f", State: dominv.KeyInFlight}, ErrIdempotencyInProgress},
		{"stale but another request", dominv.KeyClaim{Fingerprint: "other", State: dominv.KeyInFlight, CreatedAt: now.Add(-time.Hour)}, ErrIdempotencyKeyReused},
	}
	for _, c := range cases {
		claim := c.claim
		if res, err := replayClaim(&claim, "f", now); !errors.Is(err, c.want) || res != nil {
			t.Errorf("%s: (%v, %v), want (nil, %v)", c.name, res, err, c.want)
		}
	}

	old := dominv.KeyClaim{Fingerprint: "f", State: dominv.KeyCompleted, ResultJSON: recorded, CreatedAt: now.Add(-24 * time.Hour)}
	res, err := replayClaim(&old, "f", now)
	if err != nil || res == nil || !res.Replayed || res.InvocationID != "inv-1" {
		t.Fatalf("a settled claim must replay its result at any age: %+v, %v", res, err)
	}
}
