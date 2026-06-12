package outbox

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"time"

	"github.com/confluentinc/confluent-kafka-go/v2/kafka"
)

// Relay is a background worker that polls the outbox_events table and publishes
// unpublished events to the Kafka broker. It implements the Outbox Pattern
// to guarantee at-least-once delivery (ZN-ADR-010).
type Relay struct {
	db           *sql.DB
	producer     *kafka.Producer
	topic        string
	pollInterval time.Duration
	batchSize    int
	schemaName   string
}

// NewRelay creates a new outbox Relay.
func NewRelay(db *sql.DB, brokers, topic, schemaName string) (*Relay, error) {
	p, err := kafka.NewProducer(&kafka.ConfigMap{
		"bootstrap.servers": brokers,
		"acks":              "all",
		"enable.idempotence": true,
	})
	if err != nil {
		return nil, fmt.Errorf("outbox.NewRelay: failed to create producer: %w", err)
	}

	return &Relay{
		db:           db,
		producer:     p,
		topic:        topic,
		pollInterval: 2 * time.Second,
		batchSize:    100,
		schemaName:   schemaName,
	}, nil
}

// Start begins polling the outbox table until the context is cancelled.
// It is designed to be run in a goroutine.
func (r *Relay) Start(ctx context.Context) {
	ticker := time.NewTicker(r.pollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			r.producer.Flush(5000)
			r.producer.Close()
			return
		case <-ticker.C:
			if err := r.processBatch(ctx); err != nil {
				log.Printf("[Outbox Relay] Error processing batch: %v\n", err)
			}
		}
	}
}

// processBatch locks a batch of unpublished events, attempts to publish them,
// and marks them as processed.
func (r *Relay) processBatch(ctx context.Context) error {
	// 1. Begin transaction to lock events using FOR UPDATE SKIP LOCKED
	// This ensures multiple relay instances can run concurrently without grabbing the same rows.
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	query := fmt.Sprintf(`
		SELECT event_id, event_type, payload
		FROM %s.outbox_events
		WHERE processed_at IS NULL
		ORDER BY created_at ASC
		LIMIT $1
		FOR UPDATE SKIP LOCKED
	`, r.schemaName)

	rows, err := tx.QueryContext(ctx, query, r.batchSize)
	if err != nil {
		return err
	}
	defer rows.Close()

	var eventsToMark []string

	for rows.Next() {
		var eventID, eventType string
		var payload []byte
		if err := rows.Scan(&eventID, &eventType, &payload); err != nil {
			return err
		}

		// 2. Publish to Kafka
		// Real implementation would interact with Confluent Schema Registry here to serialize the payload
		msg := &kafka.Message{
			TopicPartition: kafka.TopicPartition{Topic: &r.topic, Partition: kafka.PartitionAny},
			Key:            []byte(eventID),
			Value:          payload,
			Headers: []kafka.Header{
				{Key: "event_type", Value: []byte(eventType)},
			},
		}

		deliveryChan := make(chan kafka.Event)
		err = r.producer.Produce(msg, deliveryChan)
		if err != nil {
			log.Printf("[Outbox Relay] Failed to enqueue event %s: %v\n", eventID, err)
			continue
		}

		e := <-deliveryChan
		m := e.(*kafka.Message)
		if m.TopicPartition.Error != nil {
			log.Printf("[Outbox Relay] Delivery failed for event %s: %v\n", eventID, m.TopicPartition.Error)
			continue
		}
		
		eventsToMark = append(eventsToMark, eventID)
	}

	if len(eventsToMark) == 0 {
		return nil
	}

	// 3. Mark successfully published events as processed
	updateQuery := fmt.Sprintf(`
		UPDATE %s.outbox_events
		SET processed_at = NOW()
		WHERE event_id = ANY($1)
	`, r.schemaName)
	
	// Convert slice of strings to something pq or pgx accepts (array)
	// For simplicity, we can do it via a loop or standard postgres array format
	// Assuming a standard db driver, we need an array parameter
	// Here we just use a generic format compatible with standard sql.DB mapping.
	// In production, `pgtype.TextArray` or `pq.Array` would be used.
	// For this abstraction we'll build a query with IN clauses or execute individually.
	
	stmt, err := tx.PrepareContext(ctx, fmt.Sprintf(`
		UPDATE %s.outbox_events
		SET processed_at = NOW()
		WHERE event_id = $1
	`, r.schemaName))
	if err != nil {
		return err
	}
	defer stmt.Close()

	for _, id := range eventsToMark {
		if _, err := stmt.ExecContext(ctx, id); err != nil {
			log.Printf("[Outbox Relay] Failed to mark event %s as processed: %v\n", id, err)
			return err
		}
	}

	// 4. Commit transaction
	return tx.Commit()
}
