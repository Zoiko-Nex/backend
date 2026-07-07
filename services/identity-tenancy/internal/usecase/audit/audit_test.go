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
