// Package kafka receives the payment settlements that pay billing's invoices.
package kafka

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	kafkago "github.com/segmentio/kafka-go"
	"github.com/zoiko/zoikonex/packages/platform/contextkeys"
	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
)

const (
	topic           = "payment-events"
	group           = "billing-invoice-settlements"
	settlementEvent = "payment.settlement.recorded.v1"
)

// Settler records settled money against an invoice; repeating one is harmless.
type Settler interface {
	Settle(ctx context.Context, tenantID, invoiceID, settlementID string, amount int64, currency string, at time.Time) error
}

type envelope struct {
	EventName     string          `json:"event_name"`
	TenantID      string          `json:"tenant_id"`
	CorrelationID string          `json:"correlation_id"`
	Payload       json.RawMessage `json:"payload"`
}

type settlement struct {
	SettlementID     string    `json:"settlement_id"`
	InvoiceID        string    `json:"invoice_id"`
	AmountMinorUnits int64     `json:"invoice_amount_minor_units"`
	CurrencyCode     string    `json:"invoice_currency_code"`
	Simulated        bool      `json:"simulated"`
	SettledAt        time.Time `json:"settled_at"`
}

// Handle applies one message. A message that is not a real settlement of an
// invoice is skipped.
func Handle(ctx context.Context, s Settler, value []byte) error {
	var e envelope
	if err := json.Unmarshal(value, &e); err != nil {
		return dom.Invalid("the event is not readable: %v", err)
	}
	if e.EventName != settlementEvent {
		return nil
	}
	var p settlement
	if err := json.Unmarshal(e.Payload, &p); err != nil {
		return dom.Invalid("the settlement is not readable: %v", err)
	}
	if p.InvoiceID == "" || p.Simulated {
		return nil
	}
	if uuid.Validate(e.TenantID) != nil || uuid.Validate(p.InvoiceID) != nil {
		return dom.Invalid("tenant_id and invoice_id must be UUIDs")
	}
	ctx = contextkeys.WithTenantID(ctx, e.TenantID)
	if e.CorrelationID != "" {
		ctx = contextkeys.WithCorrelationID(ctx, e.CorrelationID)
	}
	return s.Settle(ctx, e.TenantID, p.InvoiceID, p.SettlementID, p.AmountMinorUnits, p.CurrencyCode, p.SettledAt)
}

// final reports an error that trying again cannot fix.
func final(err error) bool {
	return errors.Is(err, dom.ErrInvalid) || errors.Is(err, dom.ErrNotFound) || errors.Is(err, dom.ErrConflict)
}

// Run reads settlements until ctx ends. A message is acknowledged only once it
// is recorded. A temporary fault is retried on the same message; one that can
// never be recorded is raised as an alert for a person and passed over, so it
// does not hold up everyone else's payments.
func Run(ctx context.Context, brokers []string, s Settler, logger *slog.Logger) {
	r := kafkago.NewReader(kafkago.ReaderConfig{Brokers: brokers, GroupID: group, Topic: topic, StartOffset: kafkago.FirstOffset})
	defer func() { _ = r.Close() }()
	for ctx.Err() == nil {
		m, err := r.FetchMessage(ctx)
		if err != nil {
			wait(ctx, 5*time.Second)
			continue
		}
		for delay := time.Second; ; delay = min(2*delay, time.Minute) {
			err := Handle(ctx, s, m.Value)
			if err == nil {
				break
			}
			at := fmt.Sprintf("%d/%d", m.Partition, m.Offset)
			if final(err) {
				logger.Error("a payment could not be recorded on its invoice; check it by hand", slog.String("severity", "P1"),
					slog.String("alert", "SETTLEMENT_NOT_RECORDED"), slog.String("message_at", at), slog.String("error", err.Error()))
				break
			}
			logger.Error("could not record a payment; trying again", slog.String("message_at", at), slog.String("error", err.Error()))
			if wait(ctx, delay); ctx.Err() != nil {
				return
			}
		}
		if err := r.CommitMessages(ctx, m); err != nil && ctx.Err() == nil {
			logger.Error("could not acknowledge a payment event; it will be read again", slog.String("error", err.Error()))
		}
	}
}

func wait(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}
