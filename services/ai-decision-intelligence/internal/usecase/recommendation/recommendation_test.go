package recommendation

import (
	"context"
	"testing"

	"github.com/zoiko/zoikonex/services/ai-decision-intelligence/internal/domain/recommendation"
)

type mockRepo struct {
	created bool
}

func (m *mockRepo) Create(ctx context.Context, reco *recommendation.Recommendation) error {
	m.created = true
	return nil
}
func (m *mockRepo) GetByID(ctx context.Context, tenantID, id string) (*recommendation.Recommendation, error) {
	return nil, nil
}
func (m *mockRepo) ListByTarget(ctx context.Context, tenantID, targetType, targetID string) ([]recommendation.Recommendation, error) {
	return nil, nil
}
func (m *mockRepo) UpdateStatus(ctx context.Context, tenantID, id, status, updatedBy string) error {
	return nil
}

type mockOutboxRepo struct {
	created bool
}

func (m *mockOutboxRepo) Create(ctx context.Context, entry *recommendation.OutboxEntry) error {
	m.created = true
	return nil
}

type mockTxm struct{}

func (m *mockTxm) WithinTransaction(ctx context.Context, fn func(ctx context.Context) error) error {
	return fn(ctx)
}

func TestCreateRecommendation(t *testing.T) {
	repo := &mockRepo{}
	outbox := &mockOutboxRepo{}
	txm := &mockTxm{}
	uc := NewUsecase(repo, outbox, txm)

	input := CreateRecommendationInput{
		TenantID: "tnt_1",
		RecommendedAction: "BLOCK",
	}

	reco, err := uc.Create(context.Background(), input)

	if err != nil {
		t.Fatalf("Expected no error, got %v", err)
	}

	if !repo.created {
		t.Error("Expected recommendation to be created in repo")
	}

	if !outbox.created {
		t.Error("Expected outbox entry to be created")
	}

	if reco.Status != "DRAFTED" {
		t.Errorf("Expected status DRAFTED, got %s", reco.Status)
	}
}
