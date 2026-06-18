package kafka

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"zoikonex/fraud-risk/internal/usecase/risksignal"
)

// ─── Kafka Abstractions ─────────────────────────────────────────────────────
// These interfaces decouple the consumer from any specific Kafka client library.
// In production, implement these using sarama, confluent-kafka-go, or franz-go.

// Message represents a single consumed Kafka message.
type Message struct {
	Topic     string
	Partition int32
	Offset    int64
	Key       []byte
	Value     []byte
}

// Consumer defines the contract for consuming messages from Kafka topics.
type Consumer interface {
	// Subscribe begins consuming from the given topics in a consumer group.
	// Messages are delivered to the handler function.
	// Blocks until the context is canceled.
	Subscribe(ctx context.Context, topics []string, handler func(ctx context.Context, msg Message) error) error
	Close() error
}

// ─── Event Handler ──────────────────────────────────────────────────────────

// EventHandler processes cross-domain Kafka events and triggers AI scoring.
type EventHandler struct {
	logger        *slog.Logger
	signalUsecase risksignal.RiskSignalUsecase
}

// NewEventHandler creates a new handler for Kafka event consumption.
func NewEventHandler(logger *slog.Logger, signalUsecase risksignal.RiskSignalUsecase) *EventHandler {
	return &EventHandler{
		logger:        logger,
		signalUsecase: signalUsecase,
	}
}

// HandleMessage deserializes the ZoikoNex standard event envelope and triggers scoring.
func (h *EventHandler) HandleMessage(ctx context.Context, msg Message) error {
	h.logger.Debug("Kafka message received",
		slog.String("topic", msg.Topic),
		slog.Int64("offset", msg.Offset),
	)

	// Standard ZoikoNex V2.3 Event Envelope
	var envelope struct {
		EventName     string          `json:"event_name"`
		EventID       string          `json:"event_id"`
		OccurredAt    time.Time       `json:"occurred_at"`
		TenantID      string          `json:"tenant_id"`
		CorrelationID string          `json:"correlation_id"`
		Payload       json.RawMessage `json:"payload"`
	}

	if err := json.Unmarshal(msg.Value, &envelope); err != nil {
		return fmt.Errorf("failed to unmarshal event envelope: %w", err)
	}

	if envelope.TenantID == "" {
		return fmt.Errorf("missing tenant_id in event envelope")
	}

	// Trigger the AI scoring pipeline
	_, err := h.signalUsecase.ScoreAndIngest(
		ctx,
		envelope.TenantID,
		envelope.CorrelationID,
		envelope.EventName,
		string(envelope.Payload),
	)

	if err != nil {
		h.logger.Error("Failed to score event",
			slog.String("event", envelope.EventName),
			slog.String("tenant", envelope.TenantID),
			slog.Any("error", err),
		)
	}

	return err
}

// ─── Consumer Lifecycle ─────────────────────────────────────────────────────

// StartConsumer starts the Kafka consumer with the given handler.
// If no Consumer implementation is provided, logging a warning and returning nil
// allows the service to start without Kafka (dev mode).
func StartConsumer(ctx context.Context, consumer Consumer, topics []string, handler *EventHandler, logger *slog.Logger) error {
	if consumer == nil {
		logger.Warn("Kafka consumer is nil, skipping startup (dev mode)")
		return nil
	}

	go func() {
		for {
			if err := consumer.Subscribe(ctx, topics, handler.HandleMessage); err != nil {
				logger.Error("Kafka consumer error", slog.Any("error", err))
				time.Sleep(5 * time.Second) // Backoff
			}
			if ctx.Err() != nil {
				_ = consumer.Close()
				return
			}
		}
	}()

	logger.Info("Kafka consumer started", slog.Any("topics", topics))
	return nil
}
