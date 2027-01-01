package kafka

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"
	"github.com/zoiko/zoikonex/packages/platform/contextkeys"
	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
)

const (
	lineAllocationEvent = "ordering.line_allocation.changed.v1"
	lineTakenOutEvent   = "ordering.line.adoption_undone.v1"
)

// InternalMarker keeps which lines are the group's own; repeating one is harmless.
type InternalMarker interface {
	SetInternalLine(ctx context.Context, l dom.InternalLine) error
}

// InternalLines follows which lines ordering says are internal.
func InternalLines(m InternalMarker) Feed {
	return Feed{Topic: "ordering-events", Group: "billing-invoice-internal-lines", Alert: "INTERNAL_LINE_NOT_APPLIED",
		Handle: func(ctx context.Context, value []byte) error { return handleInternalLine(ctx, m, value) }, Final: final}
}

func handleInternalLine(ctx context.Context, m InternalMarker, value []byte) error {
	var e struct {
		EventType string          `json:"event_type"`
		Payload   json.RawMessage `json:"payload"`
	}
	if err := json.Unmarshal(value, &e); err != nil {
		return dom.Invalid("the event is not readable: %v", err)
	}
	if e.EventType != lineAllocationEvent && e.EventType != lineTakenOutEvent {
		return nil
	}
	var p struct {
		TenantID      string    `json:"tenant_id"`
		BrandID       string    `json:"brand_id"`
		SIMID         string    `json:"sim_id"`
		Internal      bool      `json:"internal"`
		ChangedBy     string    `json:"changed_by"`
		CorrelationID string    `json:"correlation_id"`
		Timestamp     time.Time `json:"timestamp"`
	}
	if err := json.Unmarshal(e.Payload, &p); err != nil {
		return dom.Invalid("the line is not readable: %v", err)
	}
	for _, id := range []string{p.TenantID, p.BrandID, p.SIMID} {
		if uuid.Validate(id) != nil {
			return dom.Invalid("the word on line %s is incomplete", p.SIMID)
		}
	}
	if p.Timestamp.IsZero() {
		return dom.Invalid("the word on line %s is incomplete", p.SIMID)
	}
	if p.ChangedBy == "" {
		p.ChangedBy = "service:order-management-provisioning"
	}
	ctx = contextkeys.WithTenantID(ctx, p.TenantID)
	if p.CorrelationID != "" {
		ctx = contextkeys.WithCorrelationID(ctx, p.CorrelationID)
	}
	return m.SetInternalLine(ctx, dom.InternalLine{TenantID: p.TenantID, BrandID: p.BrandID, LineReference: p.SIMID, Actor: p.ChangedBy,
		CorrelationID: p.CorrelationID, Internal: p.Internal && e.EventType == lineAllocationEvent, ChangedAt: p.Timestamp})
}
