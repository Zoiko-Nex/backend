// Package inboundwebhook orchestrates §17.1 receipt: verify, resolve, dedupe,
// persist, publish.
//
// The order is the standard's order and it matters. INT-WHK-001 makes an inbound
// webhook untrusted until source authentication, replay controls, schema and
// tenant resolution have all passed, so nothing before that point may reach a
// business domain, be written under a tenant, or appear in a replayable queue.
package inboundwebhook

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	domin "zoikonex/integration-ecosystem/internal/domain/inboundwebhook"
	"zoikonex/integration-ecosystem/internal/domain/outbox"
)

// Repository is the persistence this use case needs.
type Repository interface {
	FindEndpoint(ctx context.Context, connectionID, environment string) (domin.Endpoint, error)
	EndpointSecret(ctx context.Context, endpointID string) (string, error)
	RoutingKeys(ctx context.Context, connectionID string) ([]domin.TenantRoute, error)
	RecordEvent(ctx context.Context, ev domin.ReceivedEvent) (string, error)
	MarkPublished(ctx context.Context, inboundEventID string) error
	Quarantine(ctx context.Context, entry domin.QuarantineEntry) error
}

// Unsealer recovers an endpoint's verification secret. HMAC is symmetric, so a
// hash will not do.
type Unsealer interface {
	Open(sealed string) (string, error)
}

// Publisher writes the canonical event to the transactional outbox. Business
// processing runs from there, not on the request goroutine (INT-WHK-007).
type Publisher interface {
	Create(ctx context.Context, msg *outbox.Outbox) error
}

// Request is one inbound delivery, as it arrived.
type Request struct {
	ConnectionID string
	Environment  string
	// RawBody is the bytes exactly as received. Signatures are computed over
	// these; a re-marshalled payload will not verify.
	RawBody         []byte
	SignatureHeader string
	// SafeHeaders are the non-sensitive headers retained on a quarantine record.
	// The Authorization header and the signature itself are not among them.
	SafeHeaders   map[string]string
	CorrelationID string
	ReceivedAt    time.Time
}

// Outcome is what the caller turns into a status code.
type Outcome struct {
	InboundEventID string
	TenantID       string
	Duplicate      bool
}

// Rejection classifies a refusal so the handler answers with the right status
// and the operator sees the right signal.
type Rejection struct {
	Status int
	Code   string
	Err    error
}

func (r *Rejection) Error() string { return r.Err.Error() }
func (r *Rejection) Unwrap() error { return r.Err }

// Usecase receives verified inbound webhooks.
type Usecase struct {
	repo      Repository
	unsealer  Unsealer
	publisher Publisher
	logger    *slog.Logger
	now       func() time.Time
}

// New builds the receipt use case.
func New(repo Repository, unsealer Unsealer, publisher Publisher, logger *slog.Logger) *Usecase {
	if logger == nil {
		logger = slog.Default()
	}
	return &Usecase{repo: repo, unsealer: unsealer, publisher: publisher, logger: logger, now: time.Now}
}

// Receive runs the §17.1 pipeline for one delivery.
func (u *Usecase) Receive(ctx context.Context, req Request) (Outcome, error) {
	if req.ReceivedAt.IsZero() {
		req.ReceivedAt = u.now()
	}
	if req.Environment == "" {
		req.Environment = "PRODUCTION"
	}

	// 1. Endpoint. A connection with no active inbound endpoint, or one placed in
	//    INBOUND_DISABLED / QUARANTINE / DISABLED, has nothing to receive on. The
	//    response says only that: an unknown connection id must not be
	//    distinguishable from a disabled one.
	endpoint, err := u.repo.FindEndpoint(ctx, req.ConnectionID, req.Environment)
	if err != nil {
		return Outcome{}, &Rejection{Status: 404, Code: "UNKNOWN_ENDPOINT",
			Err: fmt.Errorf("no inbound endpoint is accepting traffic for this connection: %w", err)}
	}

	// 2. Source authentication (INT-WHK-002, INT-WHK-004).
	sealed, err := u.repo.EndpointSecret(ctx, endpoint.EndpointID)
	if err != nil {
		return Outcome{}, &Rejection{Status: 503, Code: "SECRET_UNAVAILABLE", Err: err}
	}
	secret, err := u.unsealer.Open(sealed)
	if err != nil {
		// Fail closed. An unopenable secret means we cannot authenticate the
		// caller, which is a reason to refuse, never a reason to skip the check.
		return Outcome{}, &Rejection{Status: 503, Code: "SECRET_UNAVAILABLE",
			Err: fmt.Errorf("endpoint secret could not be unsealed: %w", err)}
	}

	if err := domin.Verify(endpoint, secret, req.RawBody, req.SignatureHeader, req.ReceivedAt); err != nil {
		// INT-WHK-003: recorded as a security signal and quarantined. Not a DLQ
		// record — a forged or replayed message must not be replayable by an
		// operator who assumes the queue holds legitimate traffic.
		u.quarantine(ctx, req, endpoint, "", "SECURITY_FAILURE", err)
		u.logger.WarnContext(ctx, "inbound webhook failed signature verification",
			slog.String("connection_id", req.ConnectionID),
			slog.String("endpoint_id", endpoint.EndpointID),
			slog.String("provider", endpoint.ProviderName),
			slog.String("reason", err.Error()))
		return Outcome{}, &Rejection{Status: 401, Code: "SIGNATURE_INVALID", Err: err}
	}

	// 3. Schema. Only now is the body parsed at all: an unverified payload is not
	//    something to hand to a decoder, let alone to a business domain.
	envelope, err := parseEnvelope(req.RawBody)
	if err != nil {
		u.quarantine(ctx, req, endpoint, "", "SCHEMA_INVALID", err)
		return Outcome{}, &Rejection{Status: 400, Code: "SCHEMA_INVALID", Err: err}
	}

	// 4. Tenant resolution (INT-TEN-001..004).
	var routes []domin.TenantRoute
	if endpoint.Mode == domin.ModeSharedPartner {
		routes, err = u.repo.RoutingKeys(ctx, req.ConnectionID)
		if err != nil {
			return Outcome{}, &Rejection{Status: 503, Code: "ROUTING_UNAVAILABLE", Err: err}
		}
	}
	routingValue := envelope.routingValue(endpoint.RoutingAttribute)
	tenantID, err := domin.ResolveTenant(endpoint, routingValue, envelope.TenantID, routes)
	if err != nil {
		// INT-TEN-004: quarantine, with no tenant on the record, because not
		// knowing the tenant is the whole finding.
		u.quarantine(ctx, req, endpoint, "", "TENANT_AMBIGUITY", err)
		u.logger.WarnContext(ctx, "inbound webhook could not be resolved to a tenant",
			slog.String("connection_id", req.ConnectionID),
			slog.String("provider_event_id", envelope.EventID),
			slog.String("reason", err.Error()))
		return Outcome{}, &Rejection{Status: 422, Code: "TENANT_UNRESOLVED", Err: err}
	}

	// 5. Durable receipt and dedup (INT-WHK-005, INT-WHK-007).
	inboundEventID, err := u.repo.RecordEvent(ctx, domin.ReceivedEvent{
		EndpointID:        endpoint.EndpointID,
		ConnectionID:      endpoint.ConnectionID,
		TenantID:          tenantID,
		ProviderName:      endpoint.ProviderName,
		ProviderEventID:   envelope.EventID,
		ProviderEventType: envelope.EventType,
		Payload:           req.RawBody,
		CorrelationID:     req.CorrelationID,
		ReceivedAt:        req.ReceivedAt,
	})
	if err != nil {
		if errors.Is(err, domin.ErrDuplicateEvent) {
			// A provider retrying is normal traffic, not a fault. 200 with
			// duplicate=true so the provider stops retrying (INT-WHK-006:
			// convergence under duplicates is the contract).
			return Outcome{TenantID: tenantID, Duplicate: true}, nil
		}
		return Outcome{}, &Rejection{Status: 503, Code: "RECEIPT_FAILED", Err: err}
	}

	// 6. Publish for asynchronous processing. The receipt is already durable, so
	//    a publish failure loses nothing: the row stands at RECEIVED and can be
	//    picked up again.
	if err := u.publish(ctx, tenantID, inboundEventID, endpoint, envelope, req); err != nil {
		u.logger.ErrorContext(ctx, "inbound webhook recorded but not published",
			slog.String("inbound_event_id", inboundEventID),
			slog.String("error", err.Error()))
		return Outcome{}, &Rejection{Status: 503, Code: "PUBLISH_FAILED", Err: err}
	}
	if err := u.repo.MarkPublished(ctx, inboundEventID); err != nil {
		// The outbox row is already committed, so the event will be delivered.
		// Only the receipt's own status is stale, which is worth a log and not a
		// failed response.
		u.logger.ErrorContext(ctx, "could not mark inbound webhook published",
			slog.String("inbound_event_id", inboundEventID),
			slog.String("error", err.Error()))
	}

	return Outcome{InboundEventID: inboundEventID, TenantID: tenantID}, nil
}

// publish writes the receipt to the outbox. What goes on the event is the
// identity of the receipt, not the provider's body: INT-ARC-002 keeps provider
// semantics out of core domains, so the consuming adapter reads the stored
// payload and maps it through its ACL.
func (u *Usecase) publish(ctx context.Context, tenantID, inboundEventID string,
	endpoint domin.Endpoint, envelope providerEnvelope, req Request) error {

	payload, err := json.Marshal(map[string]any{
		"inbound_event_id":    inboundEventID,
		"tenant_id":           tenantID,
		"connection_id":       endpoint.ConnectionID,
		"endpoint_id":         endpoint.EndpointID,
		"provider_name":       endpoint.ProviderName,
		"provider_event_id":   envelope.EventID,
		"provider_event_type": envelope.EventType,
		"received_at":         req.ReceivedAt.UTC().Format(time.RFC3339),
		"correlation_id":      req.CorrelationID,
	})
	if err != nil {
		return fmt.Errorf("marshal inbound webhook event: %w", err)
	}

	return u.publisher.Create(ctx, &outbox.Outbox{
		AggregateType: "inbound_webhook_event",
		AggregateID:   inboundEventID,
		EventType:     "integration.webhook.received.v1",
		PayloadJSON:   string(payload),
		Status:        "PENDING",
		CreatedAt:     req.ReceivedAt.UTC(),
	})
}

// quarantine records a refusal. A failure to quarantine is logged and never
// masks the original rejection — the caller is still refused either way.
func (u *Usecase) quarantine(ctx context.Context, req Request, endpoint domin.Endpoint,
	tenantID, reasonCode string, cause error) {

	entry := domin.QuarantineEntry{
		TenantID:      tenantID,
		ConnectionID:  req.ConnectionID,
		SourceType:    "WEBHOOK",
		ReasonCode:    reasonCode,
		Description:   fmt.Sprintf("provider=%s endpoint=%s: %v", endpoint.ProviderName, endpoint.EndpointID, cause),
		PayloadRef:    payloadDigest(req.RawBody),
		Headers:       req.SafeHeaders,
		CorrelationID: req.CorrelationID,
	}
	if err := u.repo.Quarantine(ctx, entry); err != nil {
		u.logger.ErrorContext(ctx, "could not quarantine a refused inbound webhook",
			slog.String("connection_id", req.ConnectionID),
			slog.String("reason_code", reasonCode),
			slog.String("error", err.Error()))
	}
}

// payloadDigest identifies a refused body without retaining it. The body failed
// verification, so it is unauthenticated input of unknown provenance that may
// carry personal data (INT-DPR-003); a digest still correlates repeats of the
// same forged payload.
func payloadDigest(body []byte) string {
	sum := sha256.Sum256(body)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// providerEnvelope is the small set of fields every supported provider exposes
// at the top level. It is not a canonical model and never leaves this package;
// the full body is what the adapter maps.
type providerEnvelope struct {
	EventID   string
	EventType string
	// TenantID is whatever the payload claimed. Used only to contradict a
	// server-side resolution, never to make one.
	TenantID string
	fields   map[string]json.RawMessage
	data     map[string]json.RawMessage
}

var errNoProviderEventID = errors.New("payload carries no provider event id")

func parseEnvelope(body []byte) (providerEnvelope, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		return providerEnvelope{}, fmt.Errorf("payload is not a JSON object: %w", err)
	}

	env := providerEnvelope{fields: fields}
	// "id" is Stripe's event identifier; "provider_event_id" is the ZoikoNex
	// contract's. Both are read so one gateway serves both schemes.
	env.EventID = firstString(fields, "id", "provider_event_id", "event_id")
	env.EventType = firstString(fields, "type", "event_type", "kind")
	env.TenantID = firstString(fields, "tenant_id")

	if env.EventID == "" {
		// Without it there is no dedup key, so at-least-once delivery would become
		// at-least-once processing (INT-WHK-005).
		return providerEnvelope{}, errNoProviderEventID
	}
	if env.EventType == "" {
		env.EventType = "unknown"
	}

	if raw, ok := fields["data"]; ok {
		_ = json.Unmarshal(raw, &env.data)
	}
	return env, nil
}

// routingValue reads the trusted routing attribute's value, checking the nested
// data object as well as the top level because providers nest the account
// identifier differently. Which tenant the value means is still decided by the
// routes table and never here.
func (e providerEnvelope) routingValue(attribute string) string {
	if attribute == "" {
		return ""
	}
	if v := firstString(e.fields, attribute); v != "" {
		return v
	}
	return firstString(e.data, attribute)
}

func firstString(fields map[string]json.RawMessage, keys ...string) string {
	for _, key := range keys {
		raw, ok := fields[key]
		if !ok {
			continue
		}
		var s string
		if err := json.Unmarshal(raw, &s); err == nil && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}
