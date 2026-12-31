// Package kafka receives the other services' events that change billing: payment
// settlements, missed-payment outcomes and changes to lines.
package kafka

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/zoiko/zoikonex/packages/platform/contextkeys"
	"github.com/zoiko/zoikonex/packages/platform/eventfeed"
	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
)

// Feed is one topic billing reads.
type Feed = eventfeed.Feed

type envelope struct {
	EventName     string          `json:"event_name"`
	TenantID      string          `json:"tenant_id"`
	CorrelationID string          `json:"correlation_id"`
	Payload       json.RawMessage `json:"payload"`
}

func open(value []byte) (envelope, error) {
	var e envelope
	if err := json.Unmarshal(value, &e); err != nil {
		return e, dom.Invalid("the event is not readable: %v", err)
	}
	return e, nil
}

func (e envelope) context(ctx context.Context) context.Context {
	ctx = contextkeys.WithTenantID(ctx, e.TenantID)
	if e.CorrelationID != "" {
		ctx = contextkeys.WithCorrelationID(ctx, e.CorrelationID)
	}
	return ctx
}

// final reports an error that trying again cannot fix.
func final(err error) bool {
	return errors.Is(err, dom.ErrInvalid) || errors.Is(err, dom.ErrNotFound) || errors.Is(err, dom.ErrConflict) ||
		errors.Is(err, dom.ErrPriceUnusable)
}
