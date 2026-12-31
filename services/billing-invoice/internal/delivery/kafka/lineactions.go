package kafka

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"
	"github.com/zoiko/zoikonex/packages/platform/contextkeys"
	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
)

const lineActionEvent = "ordering.line_action.completed.v1"

// LineChanger brings a plan in step with its line; repeating one is harmless.
type LineChanger interface {
	ApplyLineAction(ctx context.Context, a dom.LineAction) error
}

// LineActions follows changes to lines that the carrier has made.
func LineActions(c LineChanger) Feed {
	return Feed{Topic: "ordering-events", Group: "billing-invoice-line-actions", Alert: "LINE_ACTION_NOT_APPLIED",
		Handle: func(ctx context.Context, value []byte) error { return handleLineAction(ctx, c, value) }, Final: final}
}

func handleLineAction(ctx context.Context, c LineChanger, value []byte) error {
	// Ordering names its events in event_type and puts the tenant in the payload.
	var e struct {
		EventType string          `json:"event_type"`
		Payload   json.RawMessage `json:"payload"`
	}
	if err := json.Unmarshal(value, &e); err != nil {
		return dom.Invalid("the event is not readable: %v", err)
	}
	if e.EventType != lineActionEvent {
		return nil
	}
	var a dom.LineAction
	if err := json.Unmarshal(e.Payload, &a); err != nil {
		return dom.Invalid("the line change is not readable: %v", err)
	}
	switch a.Kind {
	case dom.LineSuspend, dom.LineResume, dom.LineChangePlan, dom.LineTurnOff:
	default:
		return nil
	}
	if a.SubscriptionID == "" { // billing had no plan for the line
		return nil
	}
	for _, id := range []string{a.ID, a.TenantID, a.BrandID, a.SubscriptionID} {
		if uuid.Validate(id) != nil {
			return dom.Invalid("line change %s is incomplete", a.ID)
		}
	}
	if a.FinishedAt.IsZero() || (a.Kind == dom.LineChangePlan && (a.ProductID == "" || a.PriceRuleID == "")) {
		return dom.Invalid("line change %s is incomplete", a.ID)
	}
	ctx = contextkeys.WithTenantID(ctx, a.TenantID)
	if a.CorrelationID != "" {
		ctx = contextkeys.WithCorrelationID(ctx, a.CorrelationID)
	}
	return c.ApplyLineAction(ctx, a)
}
