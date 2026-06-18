package kafka

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/IBM/sarama"
	"zoikonex/fraud-risk/internal/usecase/risksignal"
)

// ─── Kafka Consumer Group Handler ───────────────────────────────────────────

// ConsumerGroupHandler implements sarama.ConsumerGroupHandler.
type ConsumerGroupHandler struct {
	logger        *slog.Logger
	signalUsecase risksignal.RiskSignalUsecase
	ready         chan bool
}

// NewConsumerGroupHandler creates a new handler for Kafka event consumption.
func NewConsumerGroupHandler(logger *slog.Logger, signalUsecase risksignal.RiskSignalUsecase) *ConsumerGroupHandler {
	return &ConsumerGroupHandler{
		logger:        logger,
		signalUsecase: signalUsecase,
		ready:         make(chan bool),
	}
}

// Setup is run at the beginning of a new session, before ConsumeClaim.
func (h *ConsumerGroupHandler) Setup(sarama.ConsumerGroupSession) error {
	close(h.ready)
	return nil
}

// Cleanup is run at the end of a session, once all ConsumeClaim goroutines have exited.
func (h *ConsumerGroupHandler) Cleanup(sarama.ConsumerGroupSession) error {
	return nil
}

// ConsumeClaim must start a consumer loop of ConsumerGroupClaim's Messages().
func (h *ConsumerGroupHandler) ConsumeClaim(session sarama.ConsumerGroupSession, claim sarama.ConsumerGroupClaim) error {
	for {
		select {
		case msg, ok := <-claim.Messages():
			if !ok {
				return nil
			}

			h.logger.Debug("Kafka message received",
				slog.String("topic", msg.Topic),
				slog.Int64("offset", msg.Offset),
			)

			if err := h.handleMessage(session.Context(), msg); err != nil {
				h.logger.Error("Failed to handle Kafka message",
					slog.String("topic", msg.Topic),
					slog.Int64("offset", msg.Offset),
					slog.Any("error", err),
				)
				// ZN-ADR Event Rule: Idempotent consumers keep moving.
				// In production, we'd send to DLQ here.
			}

			session.MarkMessage(msg, "")

		case <-session.Context().Done():
			return nil
		}
	}
}

// handleMessage deserializes the ZoikoNex standard event envelope and triggers scoring.
func (h *ConsumerGroupHandler) handleMessage(ctx context.Context, msg *sarama.ConsumerMessage) error {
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

	return err
}

// ─── Consumer Lifecycle ──────────────────────────────────────────────────────

// StartConsumer starts a sarama ConsumerGroup in a background goroutine.
func StartConsumer(ctx context.Context, brokers []string, groupID string, topics []string, handler *ConsumerGroupHandler) error {
	config := sarama.NewConfig()
	config.Version = sarama.V3_6_0_0 // Use latest stable version
	config.Consumer.Offsets.Initial = sarama.OffsetOldest
	config.Consumer.Return.Errors = true

	client, err := sarama.NewConsumerGroup(brokers, groupID, config)
	if err != nil {
		return fmt.Errorf("failed to create consumer group: %w", err)
	}

	go func() {
		defer func() { _ = client.Close() }()
		for {
			// This method will block until the session is over
			if err := client.Consume(ctx, topics, handler); err != nil {
				handler.logger.Error("Kafka consumer error", slog.Any("error", err))
				time.Sleep(5 * time.Second) // Backoff
			}
			if ctx.Err() != nil {
				return
			}
			handler.ready = make(chan bool)
		}
	}()

	<-handler.ready // Await setup
	handler.logger.Info("Kafka consumer started", 
		slog.Any("topics", topics), 
		slog.String("group", groupID))
	
	return nil
}
