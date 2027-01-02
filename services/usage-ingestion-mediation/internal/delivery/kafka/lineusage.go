// Package kafka reads other services' events.
package kafka

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/zoiko/zoikonex/packages/platform/eventfeed"

	dom "zoikonex/usage-ingestion-mediation/internal/domain/lineusage"
)

const lineUsageEvent = "ordering.line.usage_read.v1"

// Recorder keeps a reading; repeating one is harmless.
type Recorder interface {
	Record(ctx context.Context, r dom.Reading) error
}

// LineUsage follows ordering's daily readings at the carrier.
func LineUsage(to Recorder) eventfeed.Feed {
	return eventfeed.Feed{Topic: "ordering-events", Group: "usage-ingestion-line-usage", Alert: "LINE_USAGE_NOT_RECORDED",
		Handle: func(ctx context.Context, value []byte) error { return handleLineUsage(ctx, to, value) },
		Final:  func(err error) bool { return errors.Is(err, dom.ErrInvalid) }}
}

func handleLineUsage(ctx context.Context, to Recorder, value []byte) error {
	var e struct {
		EventType string          `json:"event_type"`
		Payload   json.RawMessage `json:"payload"`
	}
	if err := json.Unmarshal(value, &e); err != nil {
		return fmt.Errorf("%w: the event is not readable: %v", dom.ErrInvalid, err)
	}
	if e.EventType != lineUsageEvent {
		return nil
	}
	var p struct {
		TenantID string    `json:"tenant_id"`
		BrandID  string    `json:"brand_id"`
		SIMID    string    `json:"sim_id"`
		Internal bool      `json:"internal"`
		ReadAt   time.Time `json:"read_at"`
		Buckets  []struct {
			Category  string `json:"category"`
			Scope     string `json:"scope"`
			Reference string `json:"provider_reference"`
			Used      struct {
				Amount string `json:"amount"`
				Unit   string `json:"unit"`
			} `json:"used"`
		} `json:"buckets"`
	}
	if err := json.Unmarshal(e.Payload, &p); err != nil {
		return fmt.Errorf("%w: the reading is not readable: %v", dom.ErrInvalid, err)
	}
	for _, id := range []string{p.TenantID, p.BrandID, p.SIMID} {
		if uuid.Validate(id) != nil {
			return fmt.Errorf("%w: the reading is incomplete", dom.ErrInvalid)
		}
	}
	r := dom.Reading{TenantID: p.TenantID, BrandID: p.BrandID, Line: p.SIMID, Internal: p.Internal, ReadAt: p.ReadAt}
	for _, b := range p.Buckets {
		r.Buckets = append(r.Buckets, dom.Bucket{Category: b.Category, Scope: b.Scope, Reference: b.Reference, Amount: b.Used.Amount, Unit: b.Used.Unit})
	}
	return to.Record(ctx, r)
}
