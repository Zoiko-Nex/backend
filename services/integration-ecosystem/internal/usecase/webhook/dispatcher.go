package webhook

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	domwh "zoikonex/integration-ecosystem/internal/domain/webhook"
	dlqUC "zoikonex/integration-ecosystem/internal/usecase/dlq"
)

// Opener recovers a sealed signing secret. Mirror of Sealer, kept as an interface
// so the dispatcher can be tested with a trivial fake.
type Opener interface {
	Open(sealed string) (string, error)
}

// DispatcherConfig tunes the delivery worker.
type DispatcherConfig struct {
	// PollInterval is how often the queue is checked when it was empty last time.
	PollInterval time.Duration
	// BatchSize caps how many deliveries one tick claims.
	BatchSize int
	// Concurrency caps simultaneous outbound POSTs.
	Concurrency int
	// RequestTimeout bounds one delivery attempt.
	RequestTimeout time.Duration
	// PauseAfterFailures auto-pauses a subscription after this many consecutive
	// failures. 0 disables auto-pausing.
	PauseAfterFailures int
	// StaleInFlightAfter re-queues deliveries a crashed replica abandoned.
	StaleInFlightAfter time.Duration
}

// DefaultDispatcherConfig is deliberately modest: this is background work that
// must never starve the request path or stampede a recovering tenant endpoint.
func DefaultDispatcherConfig() DispatcherConfig {
	return DispatcherConfig{
		PollInterval:       5 * time.Second,
		BatchSize:          25,
		Concurrency:        8,
		RequestTimeout:     10 * time.Second,
		PauseAfterFailures: 20,
		StaleInFlightAfter: 5 * time.Minute,
	}
}

// Dispatcher delivers queued events to tenant endpoints.
//
// The contract it upholds:
//   - At-least-once. A delivery is claimed, attempted, then marked. A crash
//     between claim and mark leaves it IN_FLIGHT, and ReleaseStale returns it to
//     the queue — so an event is never silently dropped, and the receiver is
//     expected to dedupe on event_id.
//   - Bounded. Six attempts on a backoff schedule, then DEAD_LETTERED and handed
//     to the DLQ where a human can inspect and replay it.
//   - Isolated. A dead endpoint is auto-paused after PauseAfterFailures, so one
//     tenant cannot consume the worker pool indefinitely.
type Dispatcher struct {
	subs       domwh.SubscriptionRepository
	deliveries domwh.DeliveryRepository
	dlq        dlqUC.DLQUsecase
	opener     Opener
	client     *http.Client
	logger     *slog.Logger
	cfg        DispatcherConfig
	newID      func() string
}

func NewDispatcher(
	subs domwh.SubscriptionRepository,
	deliveries domwh.DeliveryRepository,
	dlq dlqUC.DLQUsecase,
	opener Opener,
	client *http.Client,
	logger *slog.Logger,
	cfg DispatcherConfig,
	newID func() string,
) *Dispatcher {
	if client == nil {
		client = &http.Client{}
	}
	if cfg.PollInterval <= 0 {
		cfg = DefaultDispatcherConfig()
	}
	return &Dispatcher{
		subs: subs, deliveries: deliveries, dlq: dlq, opener: opener,
		client: client, logger: logger, cfg: cfg, newID: newID,
	}
}

// Start runs until ctx is cancelled. Intended to be launched in a goroutine
// alongside the outbox relay in main.
func (d *Dispatcher) Start(ctx context.Context) {
	d.logger.Info("webhook dispatcher started",
		slog.Duration("poll_interval", d.cfg.PollInterval),
		slog.Int("batch_size", d.cfg.BatchSize),
		slog.Int("concurrency", d.cfg.Concurrency))

	// Recover anything a previous process left mid-flight before taking new work.
	if n, err := d.deliveries.ReleaseStale(ctx, d.cfg.StaleInFlightAfter); err != nil {
		d.logger.ErrorContext(ctx, "failed to release stale in-flight deliveries", slog.String("error", err.Error()))
	} else if n > 0 {
		d.logger.InfoContext(ctx, "released stale in-flight deliveries", slog.Int("count", n))
	}

	staleTicker := time.NewTicker(d.cfg.StaleInFlightAfter)
	defer staleTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			d.logger.Info("webhook dispatcher stopped")
			return
		case <-staleTicker.C:
			if _, err := d.deliveries.ReleaseStale(ctx, d.cfg.StaleInFlightAfter); err != nil {
				d.logger.ErrorContext(ctx, "stale release failed", slog.String("error", err.Error()))
			}
		default:
		}

		processed, err := d.RunOnce(ctx)
		if err != nil && !errors.Is(err, context.Canceled) {
			d.logger.ErrorContext(ctx, "dispatcher tick failed", slog.String("error", err.Error()))
		}

		// A full batch means there is probably more waiting, so loop straight away
		// rather than sleeping through a backlog.
		if processed >= d.cfg.BatchSize {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(d.cfg.PollInterval):
		}
	}
}

// RunOnce claims and processes one batch. Exported so a test (or an operator
// endpoint) can drive a single tick deterministically.
func (d *Dispatcher) RunOnce(ctx context.Context) (int, error) {
	claimed, err := d.deliveries.ClaimDue(ctx, d.cfg.BatchSize, time.Now().UTC())
	if err != nil {
		return 0, err
	}
	if len(claimed) == 0 {
		return 0, nil
	}

	sem := make(chan struct{}, max(1, d.cfg.Concurrency))
	var wg sync.WaitGroup

	for i := range claimed {
		delivery := claimed[i]
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			d.deliver(ctx, &delivery)
		}()
	}
	wg.Wait()
	return len(claimed), nil
}

// deliver performs one attempt and records the outcome.
func (d *Dispatcher) deliver(ctx context.Context, delivery *domwh.Delivery) {
	// Shutting down: hand the row back rather than attempting with a context
	// that is about to be cancelled.
	if ctx.Err() != nil {
		if err := d.deliveries.Requeue(ctx, delivery.DeliveryID); err != nil {
			d.logger.Error("failed to requeue delivery during shutdown", slog.String("delivery_id", delivery.DeliveryID))
		}
		return
	}

	sub, err := d.subs.GetForDispatch(ctx, delivery.SubscriptionID)
	if err != nil {
		d.logger.ErrorContext(ctx, "failed to load subscription for delivery",
			slog.String("delivery_id", delivery.DeliveryID), slog.String("error", err.Error()))
		d.fail(ctx, delivery, sub, 0, "could not load subscription: "+err.Error())
		return
	}
	if sub == nil {
		// Subscription deleted after the delivery was queued. Nothing to deliver
		// to, and no point retrying — terminate it rather than burning attempts.
		delivery.Status = domwh.DeliveryFailed
		delivery.Attempts = delivery.MaxAttempts
		delivery.Status = domwh.DeliveryDeadLettered
		delivery.ResponseSummary = "subscription no longer exists"
		if err := d.deliveries.Update(ctx, delivery); err != nil {
			d.logger.ErrorContext(ctx, "failed to close orphaned delivery", slog.String("error", err.Error()))
		}
		return
	}

	// Paused or disabled between queuing and dispatch: hold the delivery rather
	// than consuming an attempt, so resuming the subscription resumes its backlog.
	if sub.Status != domwh.StatusActive {
		delivery.Status = domwh.DeliveryPending
		delivery.NextAttemptAt = time.Now().UTC().Add(d.cfg.PollInterval * 12)
		delivery.ResponseSummary = "subscription is " + sub.Status
		if err := d.deliveries.Update(ctx, delivery); err != nil {
			d.logger.ErrorContext(ctx, "failed to hold delivery for paused subscription", slog.String("error", err.Error()))
		}
		return
	}

	secret, err := d.opener.Open(sub.SecretCiphertext)
	if err != nil {
		// A key rotation gone wrong would otherwise burn every delivery's attempt
		// budget against an unsolvable error, so this is logged loudly.
		d.logger.ErrorContext(ctx, "failed to open webhook signing secret — check WEBHOOK_SECRET_ENC_KEY",
			slog.String("subscription_id", sub.SubscriptionID), slog.String("error", err.Error()))
		d.fail(ctx, delivery, sub, 0, "signing secret could not be opened")
		return
	}

	body := []byte(delivery.PayloadJSON)
	signedAt := time.Now().UTC()
	signature, err := domwh.Sign(secret, body, signedAt)
	if err != nil {
		d.fail(ctx, delivery, sub, 0, "failed to sign payload: "+err.Error())
		return
	}

	attemptCtx, cancel := context.WithTimeout(ctx, d.cfg.RequestTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(attemptCtx, http.MethodPost, sub.CallbackURL, bytes.NewReader(body))
	if err != nil {
		d.fail(ctx, delivery, sub, 0, "invalid callback URL: "+err.Error())
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "ZoikoNex-Webhooks/1.0")
	req.Header.Set(domwh.SignatureHeader, signature)
	req.Header.Set(domwh.EventIDHeader, delivery.EventID)
	req.Header.Set(domwh.EventTypeHeader, delivery.EventType)
	req.Header.Set(domwh.DeliveryHeader, delivery.DeliveryID)
	// Attempt number lets a receiver distinguish a first delivery from a retry.
	req.Header.Set("X-ZoikoNex-Attempt", fmt.Sprintf("%d", delivery.Attempts+1))
	if delivery.CorrelationID != "" {
		req.Header.Set("X-Correlation-ID", delivery.CorrelationID)
	}

	resp, err := d.client.Do(req)
	if err != nil {
		d.fail(ctx, delivery, sub, 0, transportSummary(err))
		return
	}
	defer func() { _ = resp.Body.Close() }()

	// Read a bounded amount so a receiver echoing a huge body cannot hurt us, and
	// so the summary we store stays small.
	snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
	summary := strings.TrimSpace(string(snippet))
	if len(summary) > 400 {
		summary = summary[:400]
	}

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		delivery.RecordSuccess(resp.StatusCode, summary)
		if err := d.deliveries.Update(ctx, delivery); err != nil {
			d.logger.ErrorContext(ctx, "failed to mark delivery delivered", slog.String("error", err.Error()))
		}
		if _, err := d.subs.RecordOutcome(ctx, sub.SubscriptionID, true, "", d.cfg.PauseAfterFailures); err != nil {
			d.logger.ErrorContext(ctx, "failed to record subscription success", slog.String("error", err.Error()))
		}
		return
	}

	// A 4xx that is not explicitly temporal will never succeed on retry, so stop
	// now instead of spending five more attempts to reach the same conclusion.
	if !domwh.IsRetryableStatus(resp.StatusCode) {
		delivery.Attempts = delivery.MaxAttempts - 1
	}
	d.fail(ctx, delivery, sub, resp.StatusCode, fmt.Sprintf("HTTP %d: %s", resp.StatusCode, summary))
}

// fail records a failed attempt, schedules a retry or dead-letters, and updates
// the subscription's health counters.
func (d *Dispatcher) fail(ctx context.Context, delivery *domwh.Delivery, sub *domwh.Subscription, status int, summary string) {
	deadLettered := delivery.RecordFailure(status, summary)

	if deadLettered {
		// The event is not lost: it goes to the DLQ this domain already owns, where
		// /v1/dlq/{id}/reprocess can replay it after the endpoint is fixed.
		dlqID := d.newID()
		payload := fmt.Sprintf(
			`{"delivery_id":%q,"subscription_id":%q,"event_id":%q,"event_type":%q,"callback_url":%q,"attempts":%d}`,
			delivery.DeliveryID, delivery.SubscriptionID, delivery.EventID, delivery.EventType,
			callbackOf(sub), delivery.Attempts,
		)
		region := delivery.DataResidencyRegion
		tenantID := delivery.TenantID
		if err := d.dlq.EnqueueRecord(ctx, dlqUC.EnqueueRequest{
			DLQID:               dlqID,
			ConnectorID:         delivery.SubscriptionID, // subscription plays the connector role for outbound delivery
			TenantID:            tenantID,
			DataResidencyRegion: region,
			EventType:           "WebhookDeliveryFailed",
			PayloadJSON:         payload,
			FailureReason:       summary,
		}); err != nil {
			d.logger.ErrorContext(ctx, "failed to dead-letter webhook delivery",
				slog.String("delivery_id", delivery.DeliveryID), slog.String("error", err.Error()))
		} else {
			delivery.DLQID = dlqID
		}
	}

	if err := d.deliveries.Update(ctx, delivery); err != nil {
		d.logger.ErrorContext(ctx, "failed to persist delivery failure",
			slog.String("delivery_id", delivery.DeliveryID), slog.String("error", err.Error()))
	}

	if sub != nil {
		paused, err := d.subs.RecordOutcome(ctx, sub.SubscriptionID, false, summary, d.cfg.PauseAfterFailures)
		if err != nil {
			d.logger.ErrorContext(ctx, "failed to record subscription failure", slog.String("error", err.Error()))
			return
		}
		if paused {
			d.logger.WarnContext(ctx, "webhook subscription auto-paused after consecutive failures",
				slog.String("subscription_id", sub.SubscriptionID),
				slog.Int("threshold", d.cfg.PauseAfterFailures))
		}
	}
}

func callbackOf(sub *domwh.Subscription) string {
	if sub == nil {
		return ""
	}
	return sub.CallbackURL
}

// transportSummary keeps the useful part of a transport error without leaking a
// full stack of wrapped context to the delivery log.
func transportSummary(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout: endpoint did not respond in time"
	}
	if errors.Is(err, context.Canceled) {
		return "cancelled during shutdown"
	}
	msg := err.Error()
	if len(msg) > 400 {
		msg = msg[:400]
	}
	return "transport error: " + msg
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
