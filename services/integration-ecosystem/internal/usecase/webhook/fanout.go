package webhook

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"

	domwh "zoikonex/integration-ecosystem/internal/domain/webhook"
)

var (
	ErrEventIncomplete = errors.New("event_id, event_type and tenant_id are required in the canonical envelope")
	ErrEventNotObject  = errors.New("canonical event must be a JSON object")
)

// Event is a ROUTING VIEW over the canonical envelope — not a definition of it.
//
// ED-2026-08 §7 and DEF-02 are emphatic here: the canonical event body is the
// locked v1.0 15-field envelope from v3.0 and its schema registry, and this
// directive "intentionally does not restate those fifteen fields, preventing an
// accidental schema fork."
//
// So this layer does not declare envelope fields. It keeps the publisher's exact
// bytes in Canonical and reads only the three values it needs to route and
// deduplicate. Whatever v3.0 defines is what is transmitted, unchanged, byte for
// byte, on the first attempt and on every retry.
//
// An earlier implementation declared its own 15-field struct here. That was a
// fork: it silently dropped idempotency_key, and any future v3.0 field would have
// been erased on the way out.
type Event struct {
	// Canonical is the envelope exactly as the publishing domain produced it.
	Canonical json.RawMessage

	// Routing fields, read from Canonical — never authored here.
	EventID       string
	EventType     string
	TenantID      string
	CorrelationID string
}

// FanoutResult reports what queuing an event produced.
type FanoutResult struct {
	EventID       string   `json:"event_id"`
	Matched       int      `json:"matched_subscriptions"`
	Queued        int      `json:"queued_deliveries"`
	AlreadyQueued int      `json:"already_queued"`
	DeliveryIDs   []string `json:"delivery_ids,omitempty"`
}

// FanoutUsecase turns a canonical platform event into per-subscription deliveries.
type FanoutUsecase interface {
	// Publish queues an event for delivery. raw is the canonical envelope.
	Publish(ctx context.Context, raw json.RawMessage, callerTenantID string, allowCrossTenant bool) (*FanoutResult, error)
}

type fanoutUsecase struct {
	subs       domwh.SubscriptionRepository
	deliveries domwh.DeliveryRepository
	logger     *slog.Logger
}

func NewFanoutUsecase(
	subs domwh.SubscriptionRepository,
	deliveries domwh.DeliveryRepository,
	logger *slog.Logger,
) FanoutUsecase {
	return &fanoutUsecase{subs: subs, deliveries: deliveries, logger: logger}
}

// ParseEvent extracts the routing view without reshaping the envelope.
//
// It reads event_id / event_type / tenant_id and tolerates the two spellings the
// platform documents use for the type — CLAUDE.md §10 shows `event_name`, the Gap
// Pack Appendix A shows `event_type`. Reading both avoids guessing which one v3.0
// locked, and neither is rewritten in the transmitted body.
func ParseEvent(raw json.RawMessage) (Event, error) {
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(raw, &probe); err != nil {
		return Event{}, ErrEventNotObject
	}

	str := func(keys ...string) string {
		for _, k := range keys {
			if v, ok := probe[k]; ok {
				var s string
				if err := json.Unmarshal(v, &s); err == nil && s != "" {
					return s
				}
			}
		}
		return ""
	}

	ev := Event{
		Canonical:     raw,
		EventID:       str("event_id"),
		EventType:     str("event_type", "event_name"),
		TenantID:      str("tenant_id"),
		CorrelationID: str("correlation_id"),
	}
	if ev.EventID == "" || ev.EventType == "" || ev.TenantID == "" {
		return ev, ErrEventIncomplete
	}
	return ev, nil
}

// Publish queues the event for every matching subscription in its tenant.
//
// Note what it does NOT do: send anything, or generate any missing envelope
// field. Queuing and sending are separated so a slow tenant endpoint can never
// delay the domain operation that produced the event (§7.4), and a missing
// event_id is an error rather than something this layer invents — the canonical
// identifier is the publisher's responsibility and consumers dedupe on it (§7.1).
func (u *fanoutUsecase) Publish(ctx context.Context, raw json.RawMessage, callerTenantID string, allowCrossTenant bool) (*FanoutResult, error) {
	ev, err := ParseEvent(raw)
	if err != nil {
		return nil, err
	}
	// A publisher may only fan out inside its own tenant unless it holds
	// platform authority.
	if ev.TenantID != callerTenantID && !allowCrossTenant {
		return nil, fmt.Errorf("cannot publish events for another tenant")
	}

	subs, err := u.subs.ListActiveForEvent(ctx, ev.TenantID, ev.EventType)
	if err != nil {
		return nil, err
	}

	result := &FanoutResult{EventID: ev.EventID, Matched: len(subs)}
	if len(subs) == 0 {
		return result, nil
	}

	// The publisher's exact bytes are stored per delivery, so a retry twenty
	// hours later transmits byte-identical content. That matters twice over: the
	// HMAC is computed over these bytes, and §7.1 requires the event body be
	// immutable across retries.
	body := string(ev.Canonical)

	for i := range subs {
		sub := subs[i]
		d := domwh.NewDelivery(
			sub.SubscriptionID, sub.TenantID, sub.DataResidencyRegion,
			ev.EventID, ev.EventType, body, ev.CorrelationID,
			sub.EndpointVersion, sub.ReplayRetentionDays,
		)

		created, err := u.deliveries.Create(ctx, d)
		if err != nil {
			// One bad subscription must not sink the fan-out; the rest are still
			// queued and this one is logged for follow-up.
			u.logger.ErrorContext(ctx, "failed to queue webhook delivery",
				slog.String("subscription_id", sub.SubscriptionID),
				slog.String("event_id", ev.EventID),
				slog.String("error", err.Error()))
			continue
		}
		if !created {
			// Uniqueness on (subscription_id, event_id) makes fan-out itself
			// idempotent: replaying the same event cannot queue a duplicate.
			result.AlreadyQueued++
			continue
		}
		result.Queued++
		result.DeliveryIDs = append(result.DeliveryIDs, d.DeliveryID)
	}
	return result, nil
}
