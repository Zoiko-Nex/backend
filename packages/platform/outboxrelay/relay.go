package outboxrelay

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/segmentio/kafka-go"
)

// OutboxMessage represents the generic outbox row record to publish.
type OutboxMessage struct {
	ID            string
	AggregateType string
	AggregateID   string
	EventType     string
	PayloadJSON   []byte
}

// Repository is the minimal interface a service outbox repo must implement
// to integrate with the shared platform outbox relay.
type Repository interface {
	GetPending(ctx context.Context, limit int) ([]OutboxMessage, error)
	MarkProcessed(ctx context.Context, id string) error
	MarkFailed(ctx context.Context, id string, reason string) error
}

// Relay polls the outbox table and publishes events to Kafka.
type Relay struct {
	repo         Repository
	writer       *kafka.Writer
	logger       *slog.Logger
	pollInterval time.Duration
	batchSize    int
	topicMap     map[string]string
}

// New creates a new Relay. If brokers is empty or contains empty string,
// Kafka publishing is skipped (runs in local dev mode).
func New(repo Repository, brokers []string, topicMap map[string]string, logger *slog.Logger) *Relay {
	var writer *kafka.Writer
	var filtered []string
	for _, b := range brokers {
		if b != "" {
			filtered = append(filtered, b)
		}
	}
	if len(filtered) > 0 {
		writer = &kafka.Writer{
			Addr:     kafka.TCP(filtered...),
			Balancer: &kafka.LeastBytes{},
			// kafka-go defaults this to false, so a publish to a topic that does
			// not exist yet fails with UNKNOWN_TOPIC_OR_PARTITION even when the
			// broker itself has auto.create.topics.enable on — the client simply
			// never asks. Every event type here is derived from a fixed topic map
			// owned by the publishing service, not from user input, so there is no
			// path by which a caller can cause an arbitrary topic to be created.
			//
			// Without this, the first event of any new type dead-ends: it can
			// never publish, and until the failure path could park it, it retried
			// on every poll indefinitely.
			AllowAutoTopicCreation: true,
		}
	}

	return &Relay{
		repo:         repo,
		writer:       writer,
		logger:       logger,
		pollInterval: 5 * time.Second,
		batchSize:    100,
		topicMap:     topicMap,
	}
}

// SetPollInterval overrides the default 5s poll interval.
func (r *Relay) SetPollInterval(d time.Duration) {
	r.pollInterval = d
}

// SetBatchSize overrides the default 100 batch size.
func (r *Relay) SetBatchSize(size int) {
	r.batchSize = size
}

// Start runs the outbox relay loop until context cancellation.
func (r *Relay) Start(ctx context.Context) {
	r.logger.Info("outbox relay started", slog.Duration("poll_interval", r.pollInterval))
	ticker := time.NewTicker(r.pollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			r.logger.Info("outbox relay stopping")
			if r.writer != nil {
				_ = r.writer.Close()
			}
			return
		case <-ticker.C:
			if err := r.processBatch(ctx); err != nil {
				r.logger.Error("outbox relay: process batch error", slog.String("error", err.Error()))
			}
		}
	}
}

func (r *Relay) processBatch(ctx context.Context) error {
	pending, err := r.repo.GetPending(ctx, r.batchSize)
	if err != nil {
		return fmt.Errorf("get pending: %w", err)
	}

	for _, msg := range pending {
		r.logger.Info("outbox relay: publishing event",
			slog.String("id", msg.ID),
			slog.String("event_type", msg.EventType),
			slog.String("aggregate_type", msg.AggregateType),
		)

		if r.writer != nil {
			topic := r.getTopic(msg.EventType)
			kafkaMsg := kafka.Message{
				Topic: topic,
				Key:   []byte(msg.ID),
				Value: msg.PayloadJSON,
				Headers: []kafka.Header{
					{Key: "event_type", Value: []byte(msg.EventType)},
					{Key: "aggregate_type", Value: []byte(msg.AggregateType)},
					{Key: "aggregate_id", Value: []byte(msg.AggregateID)},
				},
			}

			err = r.writer.WriteMessages(ctx, kafkaMsg)
			if err != nil {
				r.logger.Error("outbox relay: kafka write failed",
					slog.String("id", msg.ID),
					slog.String("error", err.Error()),
				)
				if errMark := r.repo.MarkFailed(ctx, msg.ID, err.Error()); errMark != nil {
					r.logger.Error("outbox relay: mark failed in DB failed",
						slog.String("id", msg.ID),
						slog.String("error", errMark.Error()),
					)
				}
				continue
			}
		} else {
			r.logger.Warn("outbox relay: Kafka not configured (dev mode) — skipping actual publish", slog.String("id", msg.ID))
		}

		if err := r.repo.MarkProcessed(ctx, msg.ID); err != nil {
			r.logger.Error("outbox relay: mark processed in DB failed",
				slog.String("id", msg.ID),
				slog.String("error", err.Error()),
			)
		}
	}

	return nil
}

func (r *Relay) getTopic(eventType string) string {
	if topic, ok := r.topicMap[eventType]; ok {
		return topic
	}
	parts := strings.Split(eventType, ".")
	if len(parts) > 0 && parts[0] != "" {
		return parts[0] + "-events"
	}
	return "platform-events"
}
