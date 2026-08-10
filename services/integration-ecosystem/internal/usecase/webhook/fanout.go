package webhook

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	domwh "zoikonex/integration-ecosystem/internal/domain/webhook"
)

var ErrEventIncomplete = errors.New("event_type and tenant_id are required")

// Event is the platform event envelope from the Gap Analysis pack Appendix A.
//
// EventID is the field that makes the whole chain safe: our retry may cross a
// receiver's slow success, so they dedupe on it (P1-4). It is also the uniqueness
// key on webhook_deliveries, which makes fan-out itself idempotent — replaying
// the same event cannot queue a second delivery.
type Event struct {
	EventID       string          `json:"event_id"`
	EventType     string          `json:"event_type"`
	EventVersion  string          `json:"event_version,omitempty"`
	OccurredAt    time.Time       `json:"occurred_at"`
	PublishedAt   time.Time       `json:"published_at"`
	Producer      string          `json:"producer_service,omitempty"`
	TenantID      string          `json:"tenant_id"`
	BrandID       string          `json:"brand_id,omitempty"`
	Jurisdiction  string          `json:"jurisdiction_code,omitempty"`
	CorrelationID string          `json:"correlation_id,omitempty"`
	CausationID   string          `json:"causation_id,omitempty"`
	TraceID       string          `json:"trace_id,omitempty"`
	SchemaVersion string          `json:"schema_version,omitempty"`
	EvidenceID    string          `json:"evidence_id,omitempty"`
	Payload       json.RawMessage `json:"payload"`
}

// FanoutResult reports what queuing an event produced.
type FanoutResult struct {
	EventID       string   `json:"event_id"`
	Matched       int      `json:"matched_subscriptions"`
	Queued        int      `json:"queued_deliveries"`
	AlreadyQueued int      `json:"already_queued"`
	DeliveryIDs   []string `json:"delivery_ids,omitempty"`
}

// FanoutUsecase turns a platform event into per-subscription deliveries.
type FanoutUsecase interface {
	Publish(ctx context.Context, ev Event) (*FanoutResult, error)
}

type fanoutUsecase struct {
	subs       domwh.SubscriptionRepository
	deliveries domwh.DeliveryRepository
	logger     *slog.Logger
	newID      func() string
}

func NewFanoutUsecase(
	subs domwh.SubscriptionRepository,
	deliveries domwh.DeliveryRepository,
	logger *slog.Logger,
	newID func() string,
) FanoutUsecase {
	return &fanoutUsecase{subs: subs, deliveries: deliveries, logger: logger, newID: newID}
}

// Publish queues the event for every matching subscription in the event's tenant.
//
// Note what it does NOT do: send anything. Queuing and sending are separated so a
// slow or dead tenant endpoint can never slow down, or fail, the domain operation
// that produced the event. The dispatcher picks the rows up asynchronously.
func (u *fanoutUsecase) Publish(ctx context.Context, ev Event) (*FanoutResult, error) {
	if ev.EventType == "" || ev.TenantID == "" {
		return nil, ErrEventIncomplete
	}
	if ev.EventID == "" {
		ev.EventID = "evt_" + u.newID()
	}
	if ev.OccurredAt.IsZero() {
		ev.OccurredAt = time.Now().UTC()
	}
	ev.PublishedAt = time.Now().UTC()
	if len(ev.Payload) == 0 {
		ev.Payload = json.RawMessage(`{}`)
	}

	subs, err := u.subs.ListActiveForEvent(ctx, ev.TenantID, ev.EventType)
	if err != nil {
		return nil, err
	}

	result := &FanoutResult{EventID: ev.EventID, Matched: len(subs)}
	if len(subs) == 0 {
		return result, nil
	}

	// The body is serialised once and stored per delivery. Storing the rendered
	// envelope rather than re-rendering at send time means a retry six attempts
	// later transmits byte-identical content — which matters, because the HMAC is
	// computed over these exact bytes.
	body, err := json.Marshal(ev)
	if err != nil {
		return nil, fmt.Errorf("failed to render event envelope: %w", err)
	}

	for i := range subs {
		sub := subs[i]
		d := domwh.NewDelivery(sub.SubscriptionID, sub.TenantID, sub.DataResidencyRegion,
			ev.EventID, ev.EventType, string(body), ev.CorrelationID)

		created, err := u.deliveries.Create(ctx, d)
		if err != nil {
			// One bad subscription must not sink the whole fan-out: the others are
			// still queued and this one is logged for follow-up.
			u.logger.ErrorContext(ctx, "failed to queue webhook delivery",
				slog.String("subscription_id", sub.SubscriptionID),
				slog.String("event_id", ev.EventID),
				slog.String("error", err.Error()))
			continue
		}
		if !created {
			result.AlreadyQueued++
			continue
		}
		result.Queued++
		result.DeliveryIDs = append(result.DeliveryIDs, d.DeliveryID)
	}
	return result, nil
}
