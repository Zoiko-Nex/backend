package kafka

import (
	"context"
	"log/slog"
	"time"

	"zoikonex/fraud-risk/internal/domain/fraudcase"
)

// ─── Transactional Outbox Poller ───────────────────────────────────────────
// Pattern: ZN-ADR-007 reliable event delivery via transactional outbox.
// This worker polls the database for pending events and publishes them to Kafka.

// Producer defines the contract for publishing messages to Kafka.
// Implement this interface using sarama, confluent-kafka-go, or franz-go.
type Producer interface {
	// Publish sends a message to the given topic with the given key and value.
	Publish(ctx context.Context, topic string, key string, value []byte) error
	Close() error
}

// OutboxPoller is a background worker that processes the outbox table.
type OutboxPoller struct {
	logger    *slog.Logger
	repo      fraudcase.OutboxRepository
	producer  Producer
	interval  time.Duration
	batchSize int
}

// NewOutboxPoller creates a background worker that processes the outbox table.
// If producer is nil, events are marked as PROCESSED immediately (dev mode).
func NewOutboxPoller(
	logger *slog.Logger,
	repo fraudcase.OutboxRepository,
	producer Producer,
	interval time.Duration,
	batchSize int,
) *OutboxPoller {
	return &OutboxPoller{
		logger:    logger,
		repo:      repo,
		producer:  producer,
		interval:  interval,
		batchSize: batchSize,
	}
}

// Start runs the polling loop until the context is canceled.
func (p *OutboxPoller) Start(ctx context.Context) {
	p.logger.Info("Outbox poller started",
		slog.Duration("interval", p.interval),
		slog.Int("batch_size", p.batchSize))

	ticker := time.NewTicker(p.interval)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			p.processBatch(ctx)
		case <-ctx.Done():
			if p.producer != nil {
				_ = p.producer.Close()
			}
			p.logger.Info("Outbox poller stopped")
			return
		}
	}
}

func (p *OutboxPoller) processBatch(ctx context.Context) {
	messages, err := p.repo.GetPending(ctx, p.batchSize)
	if err != nil {
		p.logger.Error("Failed to fetch pending outbox items", slog.Any("error", err))
		return
	}

	for _, msg := range messages {
		// If Kafka producer is nil (dev mode), just mark as processed
		if p.producer == nil {
			_ = p.repo.MarkProcessed(ctx, msg.ID)
			continue
		}

		// ZN-ADR Event Rule: topic naming domain.entity.action.v1
		// We use the EventType (already versioned from domain) as the topic.
		err := p.producer.Publish(ctx, msg.EventType, msg.AggregateID, []byte(msg.PayloadJSON))
		if err != nil {
			p.logger.Error("Failed to publish outbox event to Kafka",
				slog.String("id", msg.ID),
				slog.String("type", msg.EventType),
				slog.Any("error", err),
			)
			// Leave as pending for retry on next poll
			continue
		}

		if err := p.repo.MarkProcessed(ctx, msg.ID); err != nil {
			p.logger.Error("Failed to mark outbox item as processed",
				slog.String("id", msg.ID),
				slog.Any("error", err),
			)
		}
	}
}
