package webhook

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	domwh "zoikonex/integration-ecosystem/internal/domain/webhook"
	"zoikonex/integration-ecosystem/internal/repository/egress"
	dlqUC "zoikonex/integration-ecosystem/internal/usecase/dlq"
)

// Dispatcher delivers queued events to tenant endpoints under ED-2026-08.
//
// What the directive pins down and this implements:
//
//	§8.1  24-hour recovery entitlement with full-jitter backoff. An attempt
//	      ceiling curbs churn but never shortens the entitlement.
//	§8.2  Circuit breaker and per-endpoint / per-tenant bulkheads. A refused
//	      attempt is deferred, never counted — "breaker state never deletes
//	      events".
//	§8.3  Full HTTP/transport outcome taxonomy, including no-redirects,
//	      park-on-contract-failure and endpoint retirement after three 410s.
//	§7.2  One DeliveryAttempt record per attempt, carrying outcome_class,
//	      breaker_state, latency and a bounded response fingerprint.
//	§9.1  All egress through the SSRF-hardened client, revalidated per attempt.
//	§9.2  Versioned signing headers.
type Dispatcher struct {
	subs       domwh.SubscriptionRepository
	deliveries domwh.DeliveryRepository
	attempts   domwh.AttemptRepository
	dlq        dlqUC.DLQUsecase
	opener     Opener
	guard      *egress.Guard
	client     *http.Client
	breakers   *domwh.BreakerRegistry
	logger     *slog.Logger
	cfg        DispatcherConfig
	newID      func() string
	now        func() time.Time
}

// Opener recovers a sealed signing secret.
type Opener interface {
	Open(sealed string) (string, error)
}

// DispatcherConfig tunes the worker. Numeric delivery semantics (window, backoff,
// breaker thresholds) are NOT configurable here — they are directive constants in
// domain/webhook/policy.go and breaker.go, so a config change cannot silently
// weaken a P0 control.
type DispatcherConfig struct {
	PollInterval   time.Duration
	BatchSize      int
	Concurrency    int
	RequestTimeout time.Duration
	// PerEndpointConcurrency is the §8.2 default of 10 in-flight requests.
	PerEndpointConcurrency int
	PerTenantConcurrency   int
	StaleInFlightAfter     time.Duration
	// RetentionSweepInterval drives the §8.4 payload erasure sweep.
	RetentionSweepInterval time.Duration
}

func DefaultDispatcherConfig() DispatcherConfig {
	return DispatcherConfig{
		PollInterval:           5 * time.Second,
		BatchSize:              25,
		Concurrency:            8,
		RequestTimeout:         10 * time.Second,
		PerEndpointConcurrency: 10,
		PerTenantConcurrency:   50,
		StaleInFlightAfter:     5 * time.Minute,
		RetentionSweepInterval: time.Hour,
	}
}

func NewDispatcher(
	subs domwh.SubscriptionRepository,
	deliveries domwh.DeliveryRepository,
	attempts domwh.AttemptRepository,
	dlq dlqUC.DLQUsecase,
	opener Opener,
	guard *egress.Guard,
	client *http.Client,
	logger *slog.Logger,
	cfg DispatcherConfig,
	newID func() string,
) *Dispatcher {
	cfg = normalizeDispatcherConfig(cfg)
	if client == nil {
		client = guard.NewClient(cfg.RequestTimeout)
	}
	return &Dispatcher{
		subs: subs, deliveries: deliveries, attempts: attempts, dlq: dlq,
		opener: opener, guard: guard, client: client,
		breakers: domwh.NewBreakerRegistry(cfg.PerEndpointConcurrency, cfg.PerTenantConcurrency),
		logger:   logger, cfg: cfg, newID: newID, now: time.Now,
	}
}

// Start runs until ctx is cancelled.
func (d *Dispatcher) Start(ctx context.Context) {
	d.logger.Info("webhook dispatcher started (ED-2026-08 §8)",
		slog.Duration("poll_interval", d.cfg.PollInterval),
		slog.Int("batch_size", d.cfg.BatchSize),
		slog.Int("workers", d.cfg.Concurrency),
		slog.Int("per_endpoint_concurrency", d.cfg.PerEndpointConcurrency),
		slog.Duration("recovery_window", domwh.RecoveryWindow))

	if n, err := d.deliveries.ReleaseStale(ctx, d.cfg.StaleInFlightAfter); err != nil {
		d.logger.ErrorContext(ctx, "failed to release stale in-flight deliveries", slog.String("error", err.Error()))
	} else if n > 0 {
		d.logger.InfoContext(ctx, "released stale in-flight deliveries", slog.Int("count", n))
	}

	staleTicker := time.NewTicker(d.cfg.StaleInFlightAfter)
	defer staleTicker.Stop()
	retentionTicker := time.NewTicker(d.cfg.RetentionSweepInterval)
	defer retentionTicker.Stop()

	jobs := make(chan domwh.Delivery, d.cfg.BatchSize)
	var workers sync.WaitGroup
	for i := 0; i < d.cfg.Concurrency; i++ {
		workers.Add(1)
		go d.worker(ctx, i+1, jobs, &workers)
	}
	defer func() {
		close(jobs)
		workers.Wait()
	}()

	for {
		select {
		case <-ctx.Done():
			d.logger.Info("webhook dispatcher stopped")
			return
		case <-staleTicker.C:
			if _, err := d.deliveries.ReleaseStale(ctx, d.cfg.StaleInFlightAfter); err != nil {
				d.logger.ErrorContext(ctx, "stale release failed", slog.String("error", err.Error()))
			}
		case <-retentionTicker.C:
			d.sweepRetention(ctx)
		default:
		}

		processed, err := d.enqueueDue(ctx, jobs)
		if err != nil && !errors.Is(err, context.Canceled) {
			d.logger.ErrorContext(ctx, "dispatcher tick failed", slog.String("error", err.Error()))
		}
		if processed >= d.cfg.BatchSize {
			continue // backlog: keep draining, rate-limited by the bulkheads (§8.2)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(d.cfg.PollInterval):
		}
	}
}

func (d *Dispatcher) worker(ctx context.Context, workerID int, jobs <-chan domwh.Delivery, wg *sync.WaitGroup) {
	defer wg.Done()
	for {
		select {
		case <-ctx.Done():
			return
		case delivery, ok := <-jobs:
			if !ok {
				return
			}
			d.logger.DebugContext(ctx, "webhook dispatcher worker processing delivery",
				slog.Int("worker_id", workerID),
				slog.String("delivery_id", delivery.DeliveryID))
			d.deliver(ctx, &delivery)
		}
	}
}

func (d *Dispatcher) enqueueDue(ctx context.Context, jobs chan<- domwh.Delivery) (int, error) {
	claimed, err := d.deliveries.ClaimDue(ctx, d.cfg.BatchSize, d.now().UTC())
	if err != nil {
		return 0, err
	}
	for i := range claimed {
		select {
		case <-ctx.Done():
			d.requeueClaimed(context.Background(), claimed[i].DeliveryID)
			return i, ctx.Err()
		case jobs <- claimed[i]:
		}
	}
	return len(claimed), nil
}

func (d *Dispatcher) requeueClaimed(ctx context.Context, deliveryID string) {
	requeueCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := d.deliveries.Requeue(requeueCtx, deliveryID); err != nil {
		d.logger.ErrorContext(requeueCtx, "failed to requeue claimed delivery",
			slog.String("delivery_id", deliveryID), slog.String("error", err.Error()))
	}
}

// sweepRetention erases canonical payloads past their retention window (§8.4).
func (d *Dispatcher) sweepRetention(ctx context.Context) {
	n, err := d.deliveries.ErasePayloads(ctx, d.now(), 500)
	if err != nil {
		d.logger.ErrorContext(ctx, "retention sweep failed", slog.String("error", err.Error()))
		return
	}
	if n > 0 {
		d.logger.InfoContext(ctx, "erased webhook payloads past retention window",
			slog.Int("count", n), slog.String("control", "ED-2026-08 §8.4"))
	}
}

// RunOnce claims and processes one batch.
func (d *Dispatcher) RunOnce(ctx context.Context) (int, error) {
	claimed, err := d.deliveries.ClaimDue(ctx, d.cfg.BatchSize, d.now().UTC())
	if err != nil {
		return 0, err
	}
	if len(claimed) == 0 {
		return 0, nil
	}

	sem := make(chan struct{}, maxInt(1, d.cfg.Concurrency))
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

// deliver performs at most one attempt for a claimed delivery.
func (d *Dispatcher) deliver(ctx context.Context, delivery *domwh.Delivery) {
	if ctx.Err() != nil {
		_ = d.deliveries.Requeue(ctx, delivery.DeliveryID)
		return
	}

	sub, err := d.subs.GetForDispatch(ctx, delivery.SubscriptionID)
	if err != nil {
		d.logger.ErrorContext(ctx, "failed to load subscription", slog.String("error", err.Error()))
		delivery.Defer(d.now().Add(d.cfg.PollInterval*6), "subscription lookup failed")
		_ = d.deliveries.Update(ctx, delivery)
		return
	}
	if sub == nil {
		// Endpoint gone: park rather than dead-letter. There is nothing to
		// deliver to and no attempt was made, so no attempt is recorded.
		delivery.Status = domwh.DeliveryParked
		delivery.OutcomeClass = domwh.OutcomeParked
		delivery.ParkedReason = "subscription no longer exists"
		_ = d.deliveries.Update(ctx, delivery)
		return
	}

	// Paused/disabled: hold the backlog without consuming the entitlement.
	if sub.Status != domwh.StatusActive {
		delivery.Defer(d.now().Add(d.cfg.PollInterval*12), "subscription is "+sub.Status)
		_ = d.deliveries.Update(ctx, delivery)
		return
	}

	// §8.2 breaker + bulkhead admission. A refusal defers; it is not a failure
	// and must not count as a delivery attempt.
	breakerState, admitted := d.breakers.Admit(sub.SubscriptionID, sub.TenantID)
	if !admitted {
		delivery.Defer(d.now().Add(d.cfg.PollInterval*2), "deferred: breaker "+breakerState+" or bulkhead full")
		_ = d.deliveries.Update(ctx, delivery)
		return
	}

	attemptNo := delivery.Attempts + 1
	scheduled := delivery.NextAttemptAt
	started := d.now().UTC()
	attempt := &domwh.DeliveryAttempt{
		DeliveryID:      delivery.DeliveryID,
		EventID:         delivery.EventID,
		TenantID:        delivery.TenantID,
		SubscriptionID:  delivery.SubscriptionID,
		EndpointVersion: sub.EndpointVersion,
		AttemptNo:       attemptNo,
		ScheduledAt:     scheduled,
		StartedAt:       &started,
		OutcomeClass:    domwh.OutcomeTransient, // provisional until completion
		BreakerState:    breakerState,
		SigningKeyID:    sub.SigningKeyID,
		CorrelationID:   delivery.CorrelationID,
	}
	if err := d.attempts.Create(ctx, attempt); err != nil {
		d.logger.ErrorContext(ctx, "failed to record delivery attempt", slog.String("error", err.Error()))
	}

	class, status, summary, netErrClass, fingerprint, retryAfter := d.attemptDelivery(ctx, sub, delivery)

	completed := d.now().UTC()
	attempt.CompletedAt = &completed
	attempt.OutcomeClass = class.OutcomeClass
	attempt.HTTPStatus = status
	attempt.LatencyMs = int(completed.Sub(started).Milliseconds())
	attempt.NetworkErrorClass = netErrClass
	attempt.ResponseFingerprint = fingerprint
	if err := d.attempts.Complete(ctx, attempt); err != nil {
		d.logger.ErrorContext(ctx, "failed to complete delivery attempt record", slog.String("error", err.Error()))
	}

	success := class.Action == domwh.ActionSucceeded
	d.breakers.Release(sub.SubscriptionID, sub.TenantID, success)

	terminal := delivery.ApplyOutcome(class, status, summary, d.now(), retryAfter)
	if err := d.deliveries.Update(ctx, delivery); err != nil {
		d.logger.ErrorContext(ctx, "failed to persist delivery outcome",
			slog.String("delivery_id", delivery.DeliveryID), slog.String("error", err.Error()))
	}

	if class.Alert {
		d.logger.WarnContext(ctx, "webhook delivery outcome requires attention",
			slog.String("delivery_id", delivery.DeliveryID),
			slog.String("subscription_id", sub.SubscriptionID),
			slog.String("outcome_class", class.OutcomeClass),
			slog.Int("http_status", status),
			slog.String("note", class.Note))
	}

	// Endpoint retirement after three consecutive 410s (§8.3).
	if class.Action == domwh.ActionSuspendEndpoint {
		d.suspendEndpoint(ctx, sub, class.Note)
	}

	// Health counters. The breaker owns isolation now, so the old
	// pause-after-N-failures heuristic is gone: pausing is a §8.3 outcome
	// (suspend on retirement), not a failure count.
	if _, err := d.subs.RecordOutcome(ctx, sub.SubscriptionID, success, summary, 0); err != nil {
		d.logger.ErrorContext(ctx, "failed to record subscription outcome", slog.String("error", err.Error()))
	}

	if terminal {
		d.deadLetter(ctx, sub, delivery, class, summary)
	}
}

// attemptDelivery performs the HTTP round trip and classifies the result.
func (d *Dispatcher) attemptDelivery(
	ctx context.Context, sub *domwh.Subscription, delivery *domwh.Delivery,
) (domwh.Classification, int, string, string, string, time.Duration) {

	// §9.1 requires the URL be validated again before delivery, not only at
	// registration — the stored value may predate a policy change.
	u, err := d.guard.ValidateURL(sub.CallbackURL)
	if err != nil {
		return domwh.ClassifyTransportError(true, false, false, false), 0,
			"callback URL refused by egress policy: " + err.Error(), "EGRESS_POLICY", "", 0
	}
	if _, err := d.guard.ValidateDestination(ctx, u); err != nil {
		return domwh.ClassifyTransportError(true, false, false, false), 0,
			"destination refused by egress policy: " + err.Error(), "EGRESS_BLOCKED", "", 0
	}

	secret, err := d.opener.Open(sub.SecretCiphertext)
	if err != nil {
		d.logger.ErrorContext(ctx, "failed to open webhook signing secret — check WEBHOOK_SECRET_ENC_KEY",
			slog.String("subscription_id", sub.SubscriptionID), slog.String("error", err.Error()))
		return domwh.Classification{
			OutcomeClass: domwh.OutcomeSecurity, Action: domwh.ActionPark, Alert: true,
			Note: "signing secret could not be opened",
		}, 0, "signing secret could not be opened", "SEALED_SECRET_UNREADABLE", "", 0
	}

	body := []byte(delivery.PayloadJSON)
	signedAt := d.now().UTC()
	signature, err := domwh.Sign(secret, body, signedAt)
	if err != nil {
		return domwh.Classification{
			OutcomeClass: domwh.OutcomeSecurity, Action: domwh.ActionPark, Alert: true,
			Note: "failed to sign payload",
		}, 0, err.Error(), "SIGNING_FAILED", "", 0
	}

	attemptCtx, cancel := context.WithTimeout(ctx, d.cfg.RequestTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(attemptCtx, http.MethodPost, sub.CallbackURL, bytes.NewReader(body))
	if err != nil {
		return domwh.ClassifyTransportError(false, false, false, false), 0,
			"invalid request: " + err.Error(), "REQUEST_BUILD_FAILED", "", 0
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "ZoikoNex-Webhooks/1.0")
	// §9.2 versioned transport headers.
	req.Header.Set(domwh.SignatureHeader, signature)
	req.Header.Set(domwh.TimestampHeader, strconv.FormatInt(signedAt.Unix(), 10))
	req.Header.Set(domwh.SigningKeyHeader, sub.SigningKeyID)
	// §7.1 transport metadata, never canonical event fields.
	req.Header.Set(domwh.EventIDHeader, delivery.EventID)
	req.Header.Set(domwh.EventTypeHeader, delivery.EventType)
	req.Header.Set(domwh.DeliveryHeader, delivery.DeliveryID)
	req.Header.Set("X-ZoikoNex-Attempt", strconv.Itoa(delivery.Attempts+1))
	if delivery.CorrelationID != "" {
		req.Header.Set("X-Correlation-ID", delivery.CorrelationID)
	}

	resp, err := d.client.Do(req)
	if err != nil {
		isSecurity := egress.IsSecurityFailure(err)
		isTLS := isTLSFailure(err)
		isTimeout := errors.Is(err, context.DeadlineExceeded) || isNetTimeout(err)
		isCancelled := errors.Is(err, context.Canceled)
		class := domwh.ClassifyTransportError(isSecurity, isTLS, isTimeout, isCancelled)
		return class, 0, transportSummary(err), networkErrorClass(isSecurity, isTLS, isTimeout, isCancelled), "", 0
	}
	defer func() { _ = resp.Body.Close() }()

	// Bounded read. §7.2 stores a fingerprint, not the body.
	snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
	summary := fmt.Sprintf("HTTP %d", resp.StatusCode)
	if trimmed := strings.TrimSpace(string(snippet)); trimmed != "" {
		if len(trimmed) > 300 {
			trimmed = trimmed[:300]
		}
		summary += ": " + trimmed
	}
	fingerprint := ""
	if len(snippet) > 0 {
		sum := sha256.Sum256(snippet)
		fingerprint = hex.EncodeToString(sum[:])[:32]
	}

	consecutive410 := delivery.Consecutive410
	if resp.StatusCode == 410 {
		consecutive410++
	}
	class := domwh.ClassifyStatus(resp.StatusCode, consecutive410)

	var retryAfter time.Duration
	if class.HonorRetryAfter {
		retryAfter = parseRetryAfter(resp.Header.Get("Retry-After"), d.now())
	}
	return class, resp.StatusCode, summary, "", fingerprint, retryAfter
}

// suspendEndpoint retires a subscription after three consecutive 410s (§8.3).
// Queued events are retained per policy; only delivery stops.
func (d *Dispatcher) suspendEndpoint(ctx context.Context, sub *domwh.Subscription, reason string) {
	sub.Status = domwh.StatusPaused
	sub.SuspendedReason = reason
	if err := d.subs.Update(ctx, sub); err != nil {
		d.logger.ErrorContext(ctx, "failed to suspend endpoint after repeated 410",
			slog.String("subscription_id", sub.SubscriptionID), slog.String("error", err.Error()))
		return
	}
	// Stop probing a retired destination.
	d.breakers.TripOpen(sub.SubscriptionID)
	d.logger.WarnContext(ctx, "webhook endpoint suspended: tenant reconfirmation required",
		slog.String("subscription_id", sub.SubscriptionID),
		slog.String("control", "ED-2026-08 §8.3"))
}

// deadLetter hands a terminal delivery to the DLQ for controlled recovery. §7.4
// forbids silent discard, so a DLQ failure is loud.
func (d *Dispatcher) deadLetter(ctx context.Context, sub *domwh.Subscription, delivery *domwh.Delivery, class domwh.Classification, summary string) {
	dlqID := d.newID()
	payload := fmt.Sprintf(
		`{"delivery_id":%q,"subscription_id":%q,"event_id":%q,"event_type":%q,"attempts":%d,"outcome_class":%q,"status":%q}`,
		delivery.DeliveryID, delivery.SubscriptionID, delivery.EventID, delivery.EventType,
		delivery.Attempts, class.OutcomeClass, delivery.Status,
	)
	if err := d.dlq.EnqueueRecord(ctx, dlqUC.EnqueueRequest{
		DLQID:               dlqID,
		ConnectorID:         delivery.SubscriptionID,
		TenantID:            delivery.TenantID,
		DataResidencyRegion: delivery.DataResidencyRegion,
		EventType:           "WebhookDeliveryFailed",
		PayloadJSON:         payload,
		FailureReason:       summary,
	}); err != nil {
		d.logger.ErrorContext(ctx, "failed to dead-letter webhook delivery — event is at risk of being lost",
			slog.String("delivery_id", delivery.DeliveryID), slog.String("error", err.Error()))
		return
	}
	delivery.DLQID = dlqID
	if err := d.deliveries.Update(ctx, delivery); err != nil {
		d.logger.ErrorContext(ctx, "failed to link DLQ id to delivery", slog.String("error", err.Error()))
	}
}

// ─── Helpers ──────────────────────────────────────────────────────────────────

// parseRetryAfter accepts both forms RFC 9110 permits: delay-seconds and an
// HTTP-date. Negative or unparseable values yield zero, so ordinary backoff
// applies rather than an immediate retry.
func parseRetryAfter(header string, now time.Time) time.Duration {
	header = strings.TrimSpace(header)
	if header == "" {
		return 0
	}
	if secs, err := strconv.Atoi(header); err == nil {
		if secs <= 0 {
			return 0
		}
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(header); err == nil {
		if delta := t.Sub(now); delta > 0 {
			return delta
		}
	}
	return 0
}

func isTLSFailure(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "x509") ||
		strings.Contains(msg, "tls:") ||
		strings.Contains(msg, "certificate")
}

func isNetTimeout(err error) bool {
	var t interface{ Timeout() bool }
	if errors.As(err, &t) {
		return t.Timeout()
	}
	return false
}

func networkErrorClass(isSecurity, isTLS, isTimeout, isCancelled bool) string {
	switch {
	case isSecurity:
		return "EGRESS_BLOCKED"
	case isTLS:
		return "TLS_VALIDATION_FAILED"
	case isTimeout:
		return "TIMEOUT"
	case isCancelled:
		return "CANCELLED"
	default:
		return "TRANSPORT_ERROR"
	}
}

// transportSummary keeps the useful part of a transport error. §7.2 forbids raw
// secret-bearing exception text, so the message is bounded and the classified
// label is stored alongside it.
func transportSummary(err error) string {
	if errors.Is(err, egress.ErrRedirect) {
		return "redirect refused: 3xx responses are never followed"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout: endpoint did not respond in time"
	}
	if errors.Is(err, context.Canceled) {
		return "cancelled during shutdown"
	}
	msg := err.Error()
	if len(msg) > 300 {
		msg = msg[:300]
	}
	return msg
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func normalizeDispatcherConfig(cfg DispatcherConfig) DispatcherConfig {
	defaults := DefaultDispatcherConfig()
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = defaults.PollInterval
	}
	if cfg.BatchSize <= 0 {
		cfg.BatchSize = defaults.BatchSize
	}
	if cfg.Concurrency <= 0 {
		cfg.Concurrency = defaults.Concurrency
	}
	if cfg.RequestTimeout <= 0 {
		cfg.RequestTimeout = defaults.RequestTimeout
	}
	if cfg.PerEndpointConcurrency <= 0 {
		cfg.PerEndpointConcurrency = defaults.PerEndpointConcurrency
	}
	if cfg.PerTenantConcurrency <= 0 {
		cfg.PerTenantConcurrency = defaults.PerTenantConcurrency
	}
	if cfg.StaleInFlightAfter <= 0 {
		cfg.StaleInFlightAfter = defaults.StaleInFlightAfter
	}
	if cfg.RetentionSweepInterval <= 0 {
		cfg.RetentionSweepInterval = defaults.RetentionSweepInterval
	}
	return cfg
}
