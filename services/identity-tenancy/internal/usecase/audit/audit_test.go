package audit

import (
	"context"
	"errors"
	"testing"
	"time"

	"zoikonex/identity-tenancy/internal/domain/audit"
)

func TestAuditUsecase_CreateAuditTrail(t *testing.T) {
	t.Run("uses seed signature for the first log in a tenant", func(t *testing.T) {
		repo := &fakeAuditTrailRepo{}
		uc := NewAuditUsecase(repo, &fakeOutboxRepo{})

		trail, err := uc.CreateAuditTrail(context.Background(), "log_1", "tn_1", "UserCreated", "usr_1", "User", "1.2.3.4", "curl", "{}")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if trail.RowSignature == "" {
			t.Errorf("expected row signature to be set")
		}
		want := trail.CalculateRowSignature("e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855")
		if trail.RowSignature != want {
			t.Errorf("expected signature chained from seed value")
		}
	})

	t.Run("chains from the preceding tenant log's signature", func(t *testing.T) {
		repo := &fakeAuditTrailRepo{}
		uc := NewAuditUsecase(repo, &fakeOutboxRepo{})

		first, err := uc.CreateAuditTrail(context.Background(), "log_1", "tn_1", "UserCreated", "usr_1", "User", "1.2.3.4", "curl", "{}")
		if err != nil {
			t.Fatalf("unexpected error creating first log: %v", err)
		}

		second, err := uc.CreateAuditTrail(context.Background(), "log_2", "tn_1", "UserUpdated", "usr_1", "User", "1.2.3.4", "curl", "{}")
		if err != nil {
			t.Fatalf("unexpected error creating second log: %v", err)
		}

		want := second.CalculateRowSignature(first.RowSignature)
		if second.RowSignature != want {
			t.Errorf("expected second log's signature to chain from the first")
		}
	})

	t.Run("invalid trail is rejected before persistence", func(t *testing.T) {
		repo := &fakeAuditTrailRepo{}
		uc := NewAuditUsecase(repo, &fakeOutboxRepo{})

		_, err := uc.CreateAuditTrail(context.Background(), "log_1", "tn_1", "", "usr_1", "User", "1.2.3.4", "curl", "{}")
		if err == nil {
			t.Fatalf("expected error for missing event type")
		}
		if len(repo.trails) != 0 {
			t.Errorf("expected no trail persisted on validation failure")
		}
	})

	t.Run("repository failure propagates", func(t *testing.T) {
		repo := &fakeAuditTrailRepo{createErr: errors.New("db unavailable")}
		uc := NewAuditUsecase(repo, &fakeOutboxRepo{})

		_, err := uc.CreateAuditTrail(context.Background(), "log_1", "tn_1", "UserCreated", "usr_1", "User", "1.2.3.4", "curl", "{}")
		if err == nil {
			t.Fatalf("expected error from repository failure")
		}
	})
}

func TestAuditUsecase_ListAuditTrails(t *testing.T) {
	t.Run("filters by tenant", func(t *testing.T) {
		repo := &fakeAuditTrailRepo{trails: []audit.AuditTrail{
			{ID: "log_1", TenantID: "tn_1"},
			{ID: "log_2", TenantID: "tn_2"},
		}}
		uc := NewAuditUsecase(repo, &fakeOutboxRepo{})

		logs, _, err := uc.ListAuditTrails(context.Background(), "tn_1", "", "", time.Time{}, time.Time{}, 10, "")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(logs) != 1 || logs[0].ID != "log_1" {
			t.Fatalf("expected only tn_1's log, got %v", logs)
		}
	})

	t.Run("verifies the hash chain of a real multi-row history and accepts it", func(t *testing.T) {
		repo := &fakeAuditTrailRepo{}
		uc := NewAuditUsecase(repo, &fakeOutboxRepo{})
		ctx := context.Background()

		if _, err := uc.CreateAuditTrail(ctx, "log_1", "tn_1", "UserCreated", "usr_1", "User", "1.1.1.1", "curl", "{}"); err != nil {
			t.Fatalf("unexpected error creating log_1: %v", err)
		}
		if _, err := uc.CreateAuditTrail(ctx, "log_2", "tn_1", "UserActivated", "usr_1", "User", "1.1.1.1", "curl", "{}"); err != nil {
			t.Fatalf("unexpected error creating log_2: %v", err)
		}
		if _, err := uc.CreateAuditTrail(ctx, "log_3", "tn_1", "UserSuspended", "usr_1", "User", "1.1.1.1", "curl", "{}"); err != nil {
			t.Fatalf("unexpected error creating log_3: %v", err)
		}

		logs, _, err := uc.ListAuditTrails(ctx, "tn_1", "", "", time.Time{}, time.Time{}, 10, "")
		if err != nil {
			t.Fatalf("unexpected error on a genuine, untampered chain: %v", err)
		}
		if len(logs) != 3 {
			t.Fatalf("expected 3 logs, got %d", len(logs))
		}
	})

	t.Run("detects a tampered middle row and fails closed", func(t *testing.T) {
		// A 3-row chain so the tampered row has both a predecessor and a
		// successor within the fetched page: tampering log_2's payload
		// without recomputing its signature (exactly like a raw DB edit)
		// doesn't change log_2's stored RowSignature, but it DOES change
		// what log_3 recomputes when verifying against log_2's signature
		// only if log_2's own signature no longer matches what it should
		// be — so log_2's *own* verification against log_1 is what catches
		// it here (the newest tampered row always fails its own check).
		repo := &fakeAuditTrailRepo{}
		uc := NewAuditUsecase(repo, &fakeOutboxRepo{})
		ctx := context.Background()

		if _, err := uc.CreateAuditTrail(ctx, "log_1", "tn_1", "UserCreated", "usr_1", "User", "1.1.1.1", "curl", "{}"); err != nil {
			t.Fatalf("unexpected error creating log_1: %v", err)
		}
		if _, err := uc.CreateAuditTrail(ctx, "log_2", "tn_1", "UserActivated", "usr_1", "User", "1.1.1.1", "curl", "{}"); err != nil {
			t.Fatalf("unexpected error creating log_2: %v", err)
		}
		if _, err := uc.CreateAuditTrail(ctx, "log_3", "tn_1", "UserSuspended", "usr_1", "User", "1.1.1.1", "curl", "{}"); err != nil {
			t.Fatalf("unexpected error creating log_3: %v", err)
		}

		// Simulate tampering: directly rewrite log_2's payload without
		// recomputing its signature.
		for i := range repo.trails {
			if repo.trails[i].ID == "log_2" {
				repo.trails[i].PayloadJSON = `{"tampered":true}`
			}
		}

		_, _, err := uc.ListAuditTrails(ctx, "tn_1", "", "", time.Time{}, time.Time{}, 10, "")
		if !errors.Is(err, audit.ErrInvalidSignature) {
			t.Fatalf("expected ErrInvalidSignature for a tampered chain, got %v", err)
		}
	})

	t.Run("tampering the oldest row in a page is a known boundary limitation", func(t *testing.T) {
		// The oldest row returned in a page has no predecessor WITHIN that
		// page to verify it against, so tampering limited to that single
		// row (without touching anything newer) is not caught by this
		// page-local check. Documented here as a known limitation rather
		// than silently assumed: full-history verification from genesis
		// would be needed to close this gap.
		repo := &fakeAuditTrailRepo{}
		uc := NewAuditUsecase(repo, &fakeOutboxRepo{})
		ctx := context.Background()

		if _, err := uc.CreateAuditTrail(ctx, "log_1", "tn_1", "UserCreated", "usr_1", "User", "1.1.1.1", "curl", "{}"); err != nil {
			t.Fatalf("unexpected error creating log_1: %v", err)
		}
		if _, err := uc.CreateAuditTrail(ctx, "log_2", "tn_1", "UserActivated", "usr_1", "User", "1.1.1.1", "curl", "{}"); err != nil {
			t.Fatalf("unexpected error creating log_2: %v", err)
		}

		for i := range repo.trails {
			if repo.trails[i].ID == "log_1" {
				repo.trails[i].PayloadJSON = `{"tampered":true}`
			}
		}

		_, _, err := uc.ListAuditTrails(ctx, "tn_1", "", "", time.Time{}, time.Time{}, 10, "")
		if err != nil {
			t.Fatalf("expected no error (documented boundary limitation), got %v", err)
		}
	})
}

func TestAuditUsecase_ProcessPendingOutbox(t *testing.T) {
	t.Run("publishes and marks each pending message", func(t *testing.T) {
		outbox := &fakeOutboxRepo{messages: []audit.Outbox{
			{ID: "msg_1", EventType: "UserCreated"},
			{ID: "msg_2", EventType: "UserUpdated"},
		}}
		uc := NewAuditUsecase(&fakeAuditTrailRepo{}, outbox)

		var published []string
		err := uc.ProcessPendingOutbox(context.Background(), 10, func(msg *audit.Outbox) error {
			published = append(published, msg.ID)
			return nil
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(published) != 2 {
			t.Fatalf("expected 2 messages published, got %d", len(published))
		}
		if len(outbox.markedIDs) != 2 {
			t.Fatalf("expected 2 messages marked processed, got %d", len(outbox.markedIDs))
		}
	})

	t.Run("stops processing on first publish failure without marking it processed", func(t *testing.T) {
		outbox := &fakeOutboxRepo{messages: []audit.Outbox{
			{ID: "msg_1", EventType: "UserCreated"},
			{ID: "msg_2", EventType: "UserUpdated"},
		}}
		uc := NewAuditUsecase(&fakeAuditTrailRepo{}, outbox)

		callCount := 0
		err := uc.ProcessPendingOutbox(context.Background(), 10, func(msg *audit.Outbox) error {
			callCount++
			return errors.New("broker unavailable")
		})
		if err == nil {
			t.Fatalf("expected error from publish failure")
		}
		if callCount != 1 {
			t.Errorf("expected processing to stop after first failure, got %d calls", callCount)
		}
		if len(outbox.markedIDs) != 0 {
			t.Errorf("expected no messages marked processed on failure")
		}
	})
}
