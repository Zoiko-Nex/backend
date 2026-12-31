// Package kafka receives the other services' events that change a customer's
// records here.
package kafka

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/zoiko/zoikonex/packages/platform/eventfeed"

	dom "zoikonex/customer-account/internal/domain/lineprotection"
	"zoikonex/customer-account/internal/repository/postgres"
	uc "zoikonex/customer-account/internal/usecase/lineprotection"
)

const lineActionEvent = "ordering.line_action.completed.v1"

var errUnreadable = errors.New("the event cannot be read")

// NumberMover keeps a line's locks and PIN with the line.
type NumberMover interface {
	NumberChanged(ctx context.Context, in uc.NumberChange) error
}

// NumberChanges follows the lines that got a new number from the carrier. Until
// one is applied the new number is unknown here, so it is held, never released.
func NumberChanges(m NumberMover) eventfeed.Feed {
	return eventfeed.Feed{Topic: "ordering-events", Group: "customer-account-number-changes", Alert: "LINE_LOCK_NOT_MOVED",
		Handle: func(ctx context.Context, value []byte) error { return handleNumberChange(ctx, m, value) },
		Final: func(err error) bool {
			return errors.Is(err, errUnreadable) || errors.Is(err, dom.ErrInvalidMSISDN) || errors.Is(err, dom.ErrLineTaken)
		}}
}

func handleNumberChange(ctx context.Context, m NumberMover, value []byte) error {
	// Ordering names its events in event_type and puts the tenant in the payload.
	var e struct {
		EventType string          `json:"event_type"`
		Payload   json.RawMessage `json:"payload"`
	}
	if err := json.Unmarshal(value, &e); err != nil {
		return fmt.Errorf("%w: %v", errUnreadable, err)
	}
	if e.EventType != lineActionEvent {
		return nil
	}
	var a struct {
		Kind          string `json:"kind"`
		TenantID      string `json:"tenant_id"`
		CustomerID    string `json:"customer_id"`
		MSISDN        string `json:"msisdn"`
		NewMSISDN     string `json:"new_msisdn"`
		RequestedBy   string `json:"requested_by"`
		CorrelationID string `json:"correlation_id"`
	}
	if err := json.Unmarshal(e.Payload, &a); err != nil {
		return fmt.Errorf("%w: %v", errUnreadable, err)
	}
	if a.Kind != "CHANGE_NUMBER" {
		return nil
	}
	if uuid.Validate(a.TenantID) != nil || uuid.Validate(a.CustomerID) != nil {
		return fmt.Errorf("%w: it names no tenant or customer", errUnreadable)
	}
	ctx = context.WithValue(ctx, postgres.TenantIDKey, a.TenantID)
	if a.CorrelationID != "" {
		ctx = context.WithValue(ctx, postgres.CorrelationIDKey, a.CorrelationID)
	}
	return m.NumberChanged(ctx, uc.NumberChange{TenantID: a.TenantID, CustomerID: a.CustomerID, OldMSISDN: a.MSISDN,
		NewMSISDN: a.NewMSISDN, Actor: a.RequestedBy})
}
