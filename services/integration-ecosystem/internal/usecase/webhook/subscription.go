// Package webhook orchestrates outbound event delivery to tenant endpoints.
//
// Three responsibilities, split into three files:
//
//	subscription.go — the TMF688-style hub: register, list, rotate, pause, delete
//	fanout.go       — turn one platform event into per-subscription deliveries
//	dispatcher.go   — the worker that signs, POSTs, retries and dead-letters
package webhook

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"zoikonex/integration-ecosystem/internal/domain/outbox"
	domwh "zoikonex/integration-ecosystem/internal/domain/webhook"
	"zoikonex/integration-ecosystem/internal/repository/postgres"
)

var (
	ErrSubscriptionNotFound = errors.New("subscription not found")
	ErrInvalidStatus        = errors.New("status must be ACTIVE or PAUSED")
)

// SecretOverlapWindow is how long a rotated-out signing secret remains valid on
// the consumer side (ED-2026-08 §9.2). 24 hours matches the delivery recovery
// window, so an in-flight delivery cannot outlive the key it was signed under.
const SecretOverlapWindow = 24 * time.Hour

// nextSigningKeyID advances the versioned key label sent in
// X-ZoikoNex-Signing-Key-Id (§9.2), so a consumer holding two secrets knows which
// one produced a given signature. Falls back to a timestamp-free bump when the
// existing label is not the expected vN form.
func nextSigningKeyID(current string) string {
	if strings.HasPrefix(current, "v") {
		if n, err := strconv.Atoi(strings.TrimPrefix(current, "v")); err == nil && n > 0 {
			return "v" + strconv.Itoa(n+1)
		}
	}
	return "v2"
}

// RegisterRequest is the hub registration input (TMF688 listener + query).
type RegisterRequest struct {
	TenantID    string
	BrandID     string
	Region      string
	CallbackURL string
	EventTypes  []string
	Description string
	// Secret is the tenant's own verify token. Empty means generate one, which
	// stays the default: a tenant that has nowhere to keep a secret is better
	// served by one it never chooses.
	Secret        string
	CorrelationID string
}

// Registration is returned once, and is the only time the plaintext signing
// secret is available anywhere.
type Registration struct {
	Subscription *domwh.Subscription
	Secret       string
}

// SubscriptionUsecase is the tenant-facing hub port.
type SubscriptionUsecase interface {
	Register(ctx context.Context, req RegisterRequest) (*Registration, error)
	List(ctx context.Context, status string) ([]domwh.Subscription, error)
	Get(ctx context.Context, id string) (*domwh.Subscription, error)
	RotateSecret(ctx context.Context, id, supplied string) (*Registration, error)
	SetStatus(ctx context.Context, id, status string) (*domwh.Subscription, error)
	Delete(ctx context.Context, id string) error
	ListDeliveries(ctx context.Context, subscriptionID, status string, limit int) ([]domwh.Delivery, error)
}

// Sealer seals a signing secret for storage. Defined as an interface here rather
// than importing the concrete package so the usecase stays testable without a key.
type Sealer interface {
	Seal(plaintext string) (string, error)
}

type subscriptionUsecase struct {
	subs          domwh.SubscriptionRepository
	deliveries    domwh.DeliveryRepository
	outboxRepo    outbox.OutboxRepository
	txManager     postgres.TxManager
	sealer        Sealer
	allowInsecure bool
	newID         func() string
}

func NewSubscriptionUsecase(
	subs domwh.SubscriptionRepository,
	deliveries domwh.DeliveryRepository,
	outboxRepo outbox.OutboxRepository,
	txManager postgres.TxManager,
	sealer Sealer,
	allowInsecureCallbacks bool,
	newID func() string,
) SubscriptionUsecase {
	return &subscriptionUsecase{
		subs: subs, deliveries: deliveries, outboxRepo: outboxRepo,
		txManager: txManager, sealer: sealer,
		allowInsecure: allowInsecureCallbacks, newID: newID,
	}
}

func (u *subscriptionUsecase) Register(ctx context.Context, req RegisterRequest) (*Registration, error) {
	if err := domwh.ValidateCallbackURL(req.CallbackURL, u.allowInsecure); err != nil {
		return nil, err
	}

	secret, hash, err := domwh.SecretFrom(req.Secret)
	if err != nil {
		return nil, err
	}
	sealed, err := u.sealer.Seal(secret)
	if err != nil {
		return nil, fmt.Errorf("failed to seal signing secret: %w", err)
	}

	region := req.Region
	if region == "" {
		region = "us-east-1"
	}
	now := time.Now().UTC()
	sub := &domwh.Subscription{
		SubscriptionID:      u.newID(),
		TenantID:            req.TenantID,
		BrandID:             req.BrandID,
		DataResidencyRegion: region,
		CallbackURL:         req.CallbackURL,
		EventTypes:          normalizeEventTypes(req.EventTypes),
		Description:         req.Description,
		SecretHash:          hash,
		SecretCiphertext:    sealed,
		// §9.2 versioned key label, §7.2 endpoint version, §8.4 retention.
		SigningKeyID:        "v1",
		EndpointVersion:     1,
		ReplayRetentionDays: domwh.DefaultReplayRetentionDays,
		Status:              domwh.StatusActive,
		CorrelationID:       req.CorrelationID,
		CreatedAt:           now,
		UpdatedAt:           now,
		Version:             1,
	}

	err = u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		if err := u.subs.Create(ctx, sub); err != nil {
			return err
		}
		return u.emit(ctx, sub, "WebhookSubscriptionRegistered")
	})
	if err != nil {
		return nil, err
	}
	return &Registration{Subscription: sub, Secret: secret}, nil
}

func (u *subscriptionUsecase) List(ctx context.Context, status string) ([]domwh.Subscription, error) {
	return u.subs.ListByTenant(ctx, status)
}

func (u *subscriptionUsecase) Get(ctx context.Context, id string) (*domwh.Subscription, error) {
	return u.subs.GetByID(ctx, id)
}

// RotateSecret issues a new signing secret with an OVERLAP window.
//
// ED-2026-08 §9.2 requires "overlapping validity / versioned signatures so
// tenants can migrate without verification downtime". The previous
// implementation invalidated the old secret instantly, which forced a tenant to
// swap it in a single deploy or drop deliveries — that was recorded as a known
// limitation and the directive makes overlap mandatory.
//
// We sign with the NEW key immediately and advertise it via
// X-ZoikoNex-Signing-Key-Id. The old secret stays verifiable on the tenant's side
// for OverlapWindow, so a consumer that accepts either key never has a gap.
func (u *subscriptionUsecase) RotateSecret(ctx context.Context, id, supplied string) (*Registration, error) {
	secret, hash, err := domwh.SecretFrom(supplied)
	if err != nil {
		return nil, err
	}
	sealed, err := u.sealer.Seal(secret)
	if err != nil {
		return nil, fmt.Errorf("failed to seal signing secret: %w", err)
	}

	var out *domwh.Subscription
	err = u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		sub, err := u.subs.GetByID(ctx, id)
		if err != nil {
			return err
		}
		if sub == nil {
			return ErrSubscriptionNotFound
		}
		now := time.Now().UTC()
		// Retain the outgoing secret for the overlap window.
		expiry := now.Add(SecretOverlapWindow)
		sub.PrevSecretHash = sub.SecretHash
		sub.PrevSecretCiphertext = sub.SecretCiphertext
		sub.PrevSigningKeyID = sub.SigningKeyID
		sub.PrevSecretExpiresAt = &expiry

		sub.SigningKeyID = nextSigningKeyID(sub.SigningKeyID)
		sub.SecretHash = hash
		sub.SecretCiphertext = sealed
		sub.SecretRotatedAt = &now
		if err := u.subs.Update(ctx, sub); err != nil {
			return err
		}
		out = sub
		return u.emit(ctx, sub, "WebhookSubscriptionSecretRotated")
	})
	if err != nil {
		return nil, err
	}
	return &Registration{Subscription: out, Secret: secret}, nil
}

// SetStatus pauses or resumes a subscription. Resuming resets the failure counter
// so an endpoint the tenant has just fixed is not re-paused by history.
func (u *subscriptionUsecase) SetStatus(ctx context.Context, id, status string) (*domwh.Subscription, error) {
	if status != domwh.StatusActive && status != domwh.StatusPaused {
		return nil, ErrInvalidStatus
	}

	var out *domwh.Subscription
	err := u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		sub, err := u.subs.GetByID(ctx, id)
		if err != nil {
			return err
		}
		if sub == nil {
			return ErrSubscriptionNotFound
		}
		sub.Status = status
		if err := u.subs.Update(ctx, sub); err != nil {
			return err
		}
		if status == domwh.StatusActive {
			if _, err := u.subs.RecordOutcome(ctx, id, true, "", 0); err != nil {
				return err
			}
		}
		out = sub
		eventType := "WebhookSubscriptionPaused"
		if status == domwh.StatusActive {
			eventType = "WebhookSubscriptionResumed"
		}
		return u.emit(ctx, sub, eventType)
	})
	return out, err
}

func (u *subscriptionUsecase) Delete(ctx context.Context, id string) error {
	return u.subs.Delete(ctx, id)
}

func (u *subscriptionUsecase) ListDeliveries(ctx context.Context, subscriptionID, status string, limit int) ([]domwh.Delivery, error) {
	return u.deliveries.ListByTenant(ctx, subscriptionID, status, limit)
}

func (u *subscriptionUsecase) emit(ctx context.Context, sub *domwh.Subscription, eventType string) error {
	payload := fmt.Sprintf(
		`{"subscription_id":%q,"tenant_id":%q,"callback_url":%q,"status":%q,"timestamp":%q}`,
		sub.SubscriptionID, sub.TenantID, sub.CallbackURL, sub.Status,
		time.Now().UTC().Format(time.RFC3339),
	)
	return u.outboxRepo.Create(ctx, &outbox.Outbox{
		AggregateType: "WebhookSubscription",
		AggregateID:   sub.SubscriptionID,
		EventType:     eventType,
		PayloadJSON:   payload,
		Status:        "PENDING",
	})
}

// normalizeEventTypes drops blanks and duplicates so the stored filter is exactly
// what the matcher will see.
func normalizeEventTypes(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, t := range in {
		if t == "" || seen[t] {
			continue
		}
		seen[t] = true
		out = append(out, t)
	}
	return out
}
