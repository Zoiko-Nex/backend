// Package guardrail manages the per-connector pre-dispatch guardrails: UAT test
// subscribers (ZN-INT-IDD-001 §15), provider rate policies (§9) and sub-brand
// authorizations (§3).
//
// Every change decides which real subscribers a connector may touch, how fast,
// and for whom — so each is a material class B change and is evidenced with an
// outbox event in the same transaction. Subscriber identifiers never appear in
// an event: only their type and last four digits.
package guardrail

import (
	"context"
	"encoding/json"
	"time"

	domgr "zoikonex/integration-ecosystem/internal/domain/guardrail"
	"zoikonex/integration-ecosystem/internal/domain/outbox"
	"zoikonex/integration-ecosystem/internal/repository/postgres"
)

// Event types; mapped to canonical names in the outbox repository.
const (
	eventTestSubscriberAdded       = "ConnectorTestSubscriberAdded"
	eventTestSubscriberRemoved     = "ConnectorTestSubscriberRemoved"
	eventRatePolicySet             = "ConnectorRatePolicySet"
	eventRatePolicyRemoved         = "ConnectorRatePolicyRemoved"
	eventBrandAuthorizationAdded   = "ConnectorBrandAuthorizationAdded"
	eventBrandAuthorizationRevoked = "ConnectorBrandAuthorizationRevoked"
)

// Usecase is the guardrails' write path.
type Usecase struct {
	subs   domgr.TestSubscriberRepository
	rates  domgr.RatePolicyRepository
	brands domgr.BrandAuthorizationRepository
	hasher *domgr.Hasher
	outbox outbox.OutboxRepository
	tx     postgres.TxManager
}

// NewUsecase builds the usecase. hasher may be nil, in which case test
// subscribers cannot be registered.
func NewUsecase(subs domgr.TestSubscriberRepository, rates domgr.RatePolicyRepository,
	brands domgr.BrandAuthorizationRepository, hasher *domgr.Hasher,
	outboxRepo outbox.OutboxRepository, tx postgres.TxManager) *Usecase {
	return &Usecase{subs: subs, rates: rates, brands: brands, hasher: hasher, outbox: outboxRepo, tx: tx}
}

func (u *Usecase) emit(ctx context.Context, connectorID, eventType string, payload map[string]any) error {
	payload["connector_id"] = connectorID
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return u.outbox.Create(ctx, &outbox.Outbox{
		AggregateType: "Connector", AggregateID: connectorID,
		EventType: eventType, PayloadJSON: string(raw), Status: "PENDING",
	})
}

// ─── Test subscribers ────────────────────────────────────────────────────────

func (u *Usecase) ListTestSubscribers(ctx context.Context, connectorID string) ([]domgr.TestSubscriber, error) {
	return u.subs.List(ctx, connectorID)
}

// AddTestSubscriber registers a UAT SIM. The identifier is hashed here and the
// raw value is not kept anywhere.
func (u *Usecase) AddTestSubscriber(ctx context.Context, connectorID, actor, label string,
	ref domgr.SubscriberRef, expiresAt *time.Time) (*domgr.TestSubscriber, error) {
	if u.hasher == nil {
		return nil, domgr.ErrNoHasher
	}
	key, err := u.hasher.Key(ref)
	if err != nil {
		return nil, err
	}
	var out *domgr.TestSubscriber
	err = u.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		var err error
		if out, err = u.subs.Add(ctx, connectorID, actor, label, key, expiresAt); err != nil {
			return err
		}
		return u.emit(ctx, connectorID, eventTestSubscriberAdded, map[string]any{
			"test_subscriber_id": out.TestSubscriberID, "identifier_type": key.Type,
			"identifier_last4": key.Last4, "label": label, "actor": actor, "expires_at": expiresAt,
		})
	})
	return out, err
}

func (u *Usecase) RemoveTestSubscriber(ctx context.Context, connectorID, testSubscriberID, actor string) error {
	return u.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		if err := u.subs.Remove(ctx, connectorID, testSubscriberID, actor); err != nil {
			return err
		}
		return u.emit(ctx, connectorID, eventTestSubscriberRemoved, map[string]any{
			"test_subscriber_id": testSubscriberID, "actor": actor,
		})
	})
}

// ─── Rate policies ───────────────────────────────────────────────────────────

func (u *Usecase) ListRatePolicies(ctx context.Context, connectorID string) ([]domgr.RatePolicy, error) {
	return u.rates.List(ctx, connectorID)
}

// SetRatePolicies creates or replaces policies by name, all in one transaction.
// Used for one policy from the console and for a provider's whole set from its
// reference file.
func (u *Usecase) SetRatePolicies(ctx context.Context, connectorID, actor string, policies []domgr.RatePolicy) ([]domgr.RatePolicy, error) {
	if len(policies) == 0 {
		return nil, domgr.ErrInvalidPolicy
	}
	for i := range policies {
		if err := policies[i].Validate(); err != nil {
			return nil, err
		}
	}
	out := make([]domgr.RatePolicy, 0, len(policies))
	err := u.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		for _, p := range policies {
			saved, err := u.rates.Upsert(ctx, connectorID, actor, p)
			if err != nil {
				return err
			}
			out = append(out, *saved)
			if err := u.emit(ctx, connectorID, eventRatePolicySet, map[string]any{
				"rate_policy_id": saved.RatePolicyID, "policy_name": saved.PolicyName,
				"scope": saved.Scope, "applies_to": saved.AppliesTo, "max_requests": saved.MaxRequests,
				"window_seconds": saved.WindowSeconds, "min_interval_seconds": saved.MinIntervalSeconds,
				"source_reference": saved.SourceReference, "version": saved.Version, "actor": actor,
			}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (u *Usecase) RemoveRatePolicy(ctx context.Context, connectorID, ratePolicyID, actor string) error {
	return u.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		if err := u.rates.Remove(ctx, connectorID, ratePolicyID, actor); err != nil {
			return err
		}
		return u.emit(ctx, connectorID, eventRatePolicyRemoved, map[string]any{
			"rate_policy_id": ratePolicyID, "actor": actor,
		})
	})
}

// ─── Brand authorizations ────────────────────────────────────────────────────

func (u *Usecase) ListBrandAuthorizations(ctx context.Context, connectorID string) ([]domgr.BrandAuthorization, error) {
	return u.brands.List(ctx, connectorID)
}

func (u *Usecase) AddBrandAuthorization(ctx context.Context, connectorID, actor string, a domgr.BrandAuthorization) (*domgr.BrandAuthorization, error) {
	var out *domgr.BrandAuthorization
	err := u.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		var err error
		if out, err = u.brands.Add(ctx, connectorID, actor, a); err != nil {
			return err
		}
		return u.emit(ctx, connectorID, eventBrandAuthorizationAdded, map[string]any{
			"brand_authorization_id": out.BrandAuthorizationID, "brand_id": out.BrandID,
			"authorization_reference": out.AuthorizationReference,
			"authorized_on":           out.AuthorizedOn.Format("2006-01-02"), "expires_on": out.ExpiresOn, "actor": actor,
		})
	})
	return out, err
}

func (u *Usecase) RevokeBrandAuthorization(ctx context.Context, connectorID, brandAuthorizationID, actor string) error {
	return u.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		if err := u.brands.Revoke(ctx, connectorID, brandAuthorizationID, actor); err != nil {
			return err
		}
		return u.emit(ctx, connectorID, eventBrandAuthorizationRevoked, map[string]any{
			"brand_authorization_id": brandAuthorizationID, "actor": actor,
		})
	})
}
