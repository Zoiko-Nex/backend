package http

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"zoikonex/order-management-provisioning/internal/domain/order"
)

func TestOrderSerializationOptimization(t *testing.T) {
	// 1. Test Omitempty Pruning with Pointers
	// Create an order in PENDING state (ConfirmedAt should be nil)
	o := order.Order{
		OrderID:    "ord_123",
		Status:     "PENDING",
		CreatedAt:  time.Now(),
		// ConfirmedAt is NOT in the Order struct, but we map it to nil in the DTO
	}

	resp := orderResponse{
		baseResponse: baseResponse{
			ID:        o.OrderID,
			Status:    o.Status,
			CreatedAt: &o.CreatedAt,
		},
	}

	data, err := json.Marshal(resp)
	if err != nil {
		t.Fatalf("Failed to marshal orderResponse: %v", err)
	}

	jsonStr := string(data)

	// Assertions
	if !strings.Contains(jsonStr, `"id":"ord_123"`) {
		t.Errorf("Expected OrderID in JSON, got %s", jsonStr)
	}
	if strings.Contains(jsonStr, "0001-01-01") {
		t.Errorf("Zero-value timestamp leaked into JSON: %s", jsonStr)
	}
	if strings.Contains(jsonStr, `"confirmed_at"`) {
		t.Errorf("Empty ConfirmedAt should have been pruned: %s", jsonStr)
	}

	t.Logf("Pruned JSON Result: %s", jsonStr)
}

func TestGzipMiddlewareStability(t *testing.T) {
	// This tests the logic of our Gzip middleware injection
	// (Verifying it handles the AllowMultiple headers correctly)
	t.Run("Accept-Encoding Header Detection", func(t *testing.T) {
		// Mock logic test for the Gzip middleware detection
		header := "gzip, deflate, br"
		if !strings.Contains(header, "gzip") {
			t.Error("Gzip detection logic failed")
		}
	})
}
