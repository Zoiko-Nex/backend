package invocation

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"zoikonex/integration-ecosystem/internal/domain/capability"
	"zoikonex/integration-ecosystem/internal/domain/connector"
	"zoikonex/integration-ecosystem/internal/domain/guardrail"
	"zoikonex/integration-ecosystem/internal/repository/postgres"
)

// Guardrails are the per-connector checks applied before dispatch
// (ZN-INT-IDD-001 §3, §9, §15). All of their configuration is data.
type Guardrails struct {
	TestSubscribers     guardrail.TestSubscriberRepository
	RatePolicies        guardrail.RatePolicyRepository
	Limiter             guardrail.Limiter
	BrandAuthorizations guardrail.BrandAuthorizationRepository
	// Hasher turns identifiers into stored keys. Nil disables every
	// subscriber-scoped check — which then refuses the call rather than
	// skipping the check.
	Hasher *guardrail.Hasher
	Now    func() time.Time
	// ManualChanges, when set, refuses a write to a line with an unreconciled
	// manual provider-portal change (MVNO-C business flows section 6).
	ManualChanges ManualChangeChecker
}

// ManualChangeChecker reports whether an OPEN manual change on the connector
// names any of the keys.
type ManualChangeChecker interface {
	OpenOnLine(ctx context.Context, connectorID string, keys []guardrail.SubscriberKey) (bool, error)
}

// ErrManualChangeOpen refuses an automated write to a line someone changed by
// hand in the provider's portal, until the change is reconciled.
var ErrManualChangeOpen = errors.New("a manual portal change on this line is not reconciled yet; automated writes wait until it is")

// RequestInspector reads what a request targets. Implemented by provider
// interpreters; a provider without one gets connector-scoped checks only.
type RequestInspector interface {
	// Effect is the operation's effect class from the provider catalogue.
	Effect(op *capability.Operation) string
	// Subscribers lists the subscriber identifiers a request body names.
	// complete is false when the body could not be read in full.
	Subscribers(body []byte) (refs []guardrail.SubscriberRef, complete bool)
}

// PathInspector is optionally implemented by a RequestInspector whose provider
// names subscribers in the URL path (Transatel: /sim-serial/{iccid}). It lists
// the subscribers in the path parameters it recognises, and which parameter
// names those were. In UAT a recognised parameter is checked against the test
// subscribers like a body field; any other subscriber-like parameter is still
// refused as unreadable.
type PathInspector interface {
	PathSubscribers(params map[string]string) (refs []guardrail.SubscriberRef, recognised map[string]bool)
}

// UATScope is optionally implemented by a provider interpreter that knows which
// of its operations cannot be confined to registered test subscribers in UAT on
// production. A device lookup by IMEI or TAC names no MSISDN or ICCID, so the
// allowlist cannot validate it, and would otherwise pass as "names no
// subscriber" (approved decision Q7).
type UATScope interface {
	UATUnverifiable(op *capability.Operation) bool
}

// UATCatalogueScope is optionally implemented by an interpreter whose provider
// has catalogue-level writes (a plan definition) that name no subscriber. Such
// a write may run in UAT without a test subscriber: it reaches a line only
// through a later subscriber call, which stays confined to the allowlist.
type UATCatalogueScope interface {
	UATCatalogueWrite(op *capability.Operation) bool
}

// ErrUATUnverifiableOperation refuses such an operation in UAT, before any
// credential is resolved or anything is sent.
var ErrUATUnverifiableOperation = errors.New("in UAT this operation is refused: its request cannot be validated against the registered test-subscriber allowlist")

const zeroBrand = "00000000-0000-0000-0000-000000000000"

// ErrGuardrailMisconfigured is a guardrail that could not run for lack of
// configuration. The call is refused, never let through unchecked.
var ErrGuardrailMisconfigured = errors.New("guardrail check could not run")

// ErrUATUnreadableRequest refuses a UAT call whose targets cannot be read in
// full. If the gateway cannot tell whom a call touches, it cannot confine it.
var ErrUATUnreadableRequest = errors.New("in UAT a call must name its subscribers in a JSON body the gateway can read in full; query parameters, identifier path parameters, repeated keys and non-JSON bodies are refused")

// target is what a call names, read once and shared by the checks.
type target struct {
	refs []guardrail.SubscriberRef
	keys []guardrail.SubscriberKey
}

// inspect reads the subscribers a call names. Under UAT anything it cannot read
// in full is refused.
func (g *Guardrails) inspect(inspector RequestInspector, req Request, uat bool) (*target, error) {
	t := &target{}
	complete := true
	var inPath map[string]bool
	if inspector != nil {
		t.refs, complete = inspector.Subscribers(req.Body)
		if pi, ok := inspector.(PathInspector); ok {
			var refs []guardrail.SubscriberRef
			refs, inPath = pi.PathSubscribers(req.PathParams)
			t.refs = append(t.refs, refs...)
		}
	}
	if uat {
		if !complete || len(req.Query) > 0 {
			return nil, ErrUATUnreadableRequest
		}
		for name := range req.PathParams {
			if inPath[name] {
				continue
			}
			if strings.Contains(strings.ToLower(name), "msisdn") || strings.Contains(strings.ToLower(name), "iccid") {
				return nil, ErrUATUnreadableRequest
			}
		}
	}
	return t, nil
}

func (g *Guardrails) hashKeys(t *target) error {
	if len(t.keys) > 0 || len(t.refs) == 0 {
		return nil
	}
	if g.Hasher == nil {
		return fmt.Errorf("%w: %w", ErrGuardrailMisconfigured, guardrail.ErrNoHasher)
	}
	for _, ref := range t.refs {
		k, err := g.Hasher.Key(ref)
		if err != nil {
			return err
		}
		t.keys = append(t.keys, k)
	}
	return nil
}

// check applies the guardrails that decide whether a call may be made at all:
// UAT confinement (§15) and brand authorization (§3). It runs before any
// credential is resolved.
func (g *Guardrails) check(ctx context.Context, conn *connector.Connector,
	inspector RequestInspector, req Request, writes, uat, catalogueWrite bool) (*target, error) {

	if g == nil {
		if uat {
			// UAT on production without its allowlist would be production.
			return nil, fmt.Errorf("%w: UAT requires the test-subscriber guardrail", ErrGuardrailMisconfigured)
		}
		return &target{}, nil
	}
	t, err := g.inspect(inspector, req, uat)
	if err != nil {
		return nil, err
	}

	// A catalogue-level write that names nobody skips only the allowlist; the
	// brand check below still applies.
	if uat && (writes || len(t.refs) > 0) && !(catalogueWrite && len(t.refs) == 0) {
		if writes && len(t.refs) == 0 {
			return nil, guardrail.ErrNoSubscriberInCall
		}
		if err := g.hashKeys(t); err != nil {
			return nil, err
		}
		for _, k := range t.keys {
			ok, err := g.TestSubscribers.Registered(ctx, conn.ConnectorID, k)
			if err != nil {
				return nil, err
			}
			if !ok {
				return nil, fmt.Errorf("%w (%s ending %s)", guardrail.ErrNotATestSubscriber, k.Type, k.Last4)
			}
		}
	}

	if writes {
		if brand := postgres.GetBrandID(ctx); brand != "" && brand != zeroBrand && brand != conn.BrandID {
			ok, err := g.BrandAuthorizations.Authorized(ctx, conn.ConnectorID, brand, g.now())
			if err != nil {
				return nil, err
			}
			if !ok {
				return nil, guardrail.ErrBrandNotAuthorized
			}
		}
	}

	if writes && g.ManualChanges != nil && len(t.refs) > 0 {
		if err := g.hashKeys(t); err != nil {
			return nil, err
		}
		open, err := g.ManualChanges.OpenOnLine(ctx, conn.ConnectorID, t.keys)
		if err != nil {
			return nil, err
		}
		if open {
			return nil, ErrManualChangeOpen
		}
	}
	return t, nil
}

// reserve takes the provider's rate budget (§9) for one attempt. Called
// immediately before each request leaves, so a call refused locally — a failed
// login, a malformed body — spends nothing, and every attempt that reaches the
// provider is counted.
func (g *Guardrails) reserve(ctx context.Context, conn *connector.Connector, op *capability.Operation,
	inspector RequestInspector, t *target, writes bool) error {
	if g == nil {
		return nil
	}
	policies, err := g.RatePolicies.List(ctx, conn.ConnectorID)
	if err != nil {
		return err
	}
	effect := ""
	if inspector != nil {
		effect = inspector.Effect(op)
	}
	var reservations []guardrail.Reservation
	for _, p := range policies {
		if !p.Applies(effect, writes) {
			continue
		}
		switch p.Scope {
		case guardrail.ScopeConnector:
			reservations = append(reservations, guardrail.Reservation{Policy: p, BucketKey: conn.ConnectorID})
		case guardrail.ScopeSubscriber:
			if len(t.refs) == 0 {
				continue // nothing to count against
			}
			if err := g.hashKeys(t); err != nil {
				return err
			}
			reservations = append(reservations, guardrail.Reservation{Policy: p, BucketKey: subscriberBucket(t.keys)})
		}
	}
	return g.Limiter.Reserve(ctx, reservations)
}

// subscriberBucket picks the identifier a per-subscriber budget counts against:
// the MSISDN when the call names one, so a SIM change and a plan change for the
// same line share one budget.
func subscriberBucket(keys []guardrail.SubscriberKey) string {
	for _, k := range keys {
		if k.Type == guardrail.IdentifierMSISDN {
			return k.HMAC
		}
	}
	return keys[0].HMAC
}

func (g *Guardrails) now() time.Time {
	if g.Now != nil {
		return g.Now()
	}
	return time.Now().UTC()
}
