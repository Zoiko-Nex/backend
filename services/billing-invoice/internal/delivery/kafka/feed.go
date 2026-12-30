// Package kafka receives the other services' events that change billing: payment
// settlements, missed-payment outcomes and changes to lines.
package kafka

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	kafkago "github.com/segmentio/kafka-go"
	"github.com/zoiko/zoikonex/packages/platform/contextkeys"
	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
)

// Feed is one topic billing reads. Handle must be harmless when repeated. Alert
// names what a person looks for when an event can never be applied.
type Feed struct {
	Topic, Group, Alert string
	Handle              func(ctx context.Context, value []byte) error
}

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

// Run reads a feed until ctx ends. A message is acknowledged only once it
// is recorded. A temporary fault is retried on the same message; one that can
// never be recorded is raised as an alert for a person and passed over, so it
// does not hold up everyone else's.
func Run(ctx context.Context, brokers []string, f Feed, logger *slog.Logger) {
	r := kafkago.NewReader(kafkago.ReaderConfig{Brokers: brokers, GroupID: f.Group, Topic: f.Topic, StartOffset: kafkago.FirstOffset})
	defer func() { _ = r.Close() }()
	for ctx.Err() == nil {
		m, err := r.FetchMessage(ctx)
		if err != nil {
			wait(ctx, 5*time.Second)
			continue
		}
		for delay := time.Second; ; delay = min(2*delay, time.Minute) {
			err := f.Handle(ctx, m.Value)
			if err == nil {
				break
			}
			at := fmt.Sprintf("%d/%d", m.Partition, m.Offset)
			if final(err) {
				logger.Error("an event could not be applied to billing; check it by hand", slog.String("severity", "P1"),
					slog.String("alert", f.Alert), slog.String("message_at", at), slog.String("error", err.Error()))
				break
			}
			logger.Error("could not apply an event; trying again", slog.String("feed", f.Group), slog.String("message_at", at), slog.String("error", err.Error()))
			if wait(ctx, delay); ctx.Err() != nil {
				return
			}
		}
		if err := r.CommitMessages(ctx, m); err != nil && ctx.Err() == nil {
			logger.Error("could not acknowledge an event; it will be read again", slog.String("error", err.Error()))
		}
	}
}

func wait(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}
