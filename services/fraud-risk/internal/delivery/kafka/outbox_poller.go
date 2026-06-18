package kafka

import (
	"context"
	"log/slog"
	"time"

	"github.com/IBM/sarama"
	"zoikonex/fraud-risk/internal/domain/fraudcase"
)

// ─── Transactional Outbox Poller ───────────────────────────────────────────
// Pattern: ZN-ADR-007 reliable event delivery via transactional outbox.
// This worker polls the database for pending events and pushes them to Kafka.

type OutboxPoller struct {
	logger     *slog.Logger
	repo       fraudcase.OutboxRepository
	producer   sarama.SyncProducer
	interval   time.Duration
	batchSize  int
}

// NewOutboxPoller creates a background worker that processes the outbox table.
func NewOutboxPoller(
	logger *slog.Logger,
	repo fraudcase.OutboxRepository,
	brokers []string,
	interval time.Duration,
	batchSize int,
) (*OutboxPoller, error) {
	var producer sarama.SyncProducer
	if len(brokers) > 0 {
		config := sarama.NewConfig()
		config.Producer.Return.Successes = true
		config.Producer.RequiredAcks = sarama.WaitForAll // High reliability
		config.Producer.Retry.Max = 5

		p, err := sarama.NewSyncProducer(brokers, config)
		if err != nil {
			return nil, err
		}
		producer = p
	}

	return &OutboxPoller{
		logger:    logger,
		repo:      repo,
		producer:  producer,
		interval:  interval,
		batchSize: batchSize,
	}, nil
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
		// If Kafka is disabled (dev mode), just mark as processed
		if p.producer == nil {
			_ = p.repo.MarkProcessed(ctx, msg.ID)
			continue
		}

		// ZN-ADR Event Rule: topic naming domain.entity.action.v1
		// We use the EventType (already versioned from domain) as the topic.
		topic := msg.EventType

		kafkaMsg := &sarama.ProducerMessage{
			Topic: topic,
			Key:   sarama.StringEncoder(msg.AggregateID),
			Value: sarama.StringEncoder(msg.PayloadJSON),
		}

		_, _, err := p.producer.SendMessage(kafkaMsg)
		if err != nil {
			p.logger.Error("Failed to publish outbox event to Kafka",
				slog.String("id", msg.ID),
				slog.String("type", msg.EventType),
				slog.Any("error", err),
			)
			// Increment retry count in DB (logic usually handled by a dedicated update method)
			// For simplicity here, we leave it pending for the next poll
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
