// Package callback receives provider notifications (ZN-INT-IDD-001 §7,
// Appendix A): authenticates them, stores them before acknowledging, completes
// the invocation each one answers, publishes them through the outbox, and
// answers the one synchronous request — port-out validation — without ever
// approving a port-out it could not validate.
package callback

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"time"

	"github.com/google/uuid"

	domcb "zoikonex/integration-ecosystem/internal/domain/callback"
	"zoikonex/integration-ecosystem/internal/domain/linealert"
	"zoikonex/integration-ecosystem/internal/domain/outbox"
	"zoikonex/integration-ecosystem/internal/domain/resultcode"
	"zoikonex/integration-ecosystem/internal/repository/postgres"
)

// Parsed is a provider notification in provider-neutral terms.
type Parsed struct {
	RequestType           string
	ProviderTransactionID string
	BatchID               string
	Known                 bool
	EventName             string
	Results               []resultcode.Result
	// Stored is the body as it may be persisted (secrets removed).
	Stored []byte
	// EventPayload is what other domains may see.
	EventPayload map[string]any
	// PortOut is set for a synchronous port-out validation.
	PortOut *domcb.PortOutRequest
	// Outcome is set, instead of Results, by a provider whose notifications
	// state their outcome outright and need no result-code registry
	// (Transatel: an ACTIVATED event is a done activation). OutcomeFinal says
	// it is the last word on the request it answers.
	Outcome      string
	OutcomeFinal bool
}

// Parser reads one provider's notifications and builds its replies.
type Parser interface {
	// Verify checks a provider's signature over the raw body, keyed by the
	// endpoint secret from the URL (already authenticated). A provider that
	// does not sign returns nil.
	Verify(secret, signature string, body []byte) error
	Parse(body []byte) (Parsed, error)
	// Ack is the status and body that tell the provider a notification is
	// stored and must not be sent again.
	Ack(now time.Time) (int, []byte)
	PortOutAnswer(code string) []byte
	ValidPortOutCode(code string) bool
}

// DefaultProvider is the provider whose parser New takes, and the one a
// delivery without a provider is read as.
const DefaultProvider = "nexus"

// Inbound is one delivery as it arrived.
type Inbound struct {
	// Provider is the provider segment of the callback URL; it picks the
	// parser. Empty means DefaultProvider.
	Provider   string
	EndpointID string
	Token      string
	// Signature is the provider's signature header, if it sends one.
	Signature string
	Source    netip.Addr
	Body      []byte
}

// Reply is what to send back.
type Reply struct {
	Status int
	Body   []byte
}

// Usecase receives notifications.
type Usecase struct {
	repo      domcb.Repository
	codes     resultcode.Repository
	parser    Parser
	parsers   map[string]Parser
	validator domcb.PortOutValidator
	alerts    PortOutAlerts
	outbox    outbox.OutboxRepository
	tx        postgres.TxManager
	logger    *slog.Logger
	now       func() time.Time
}

// New builds the usecase. validator may be nil: then every port-out
// validation is answered with the endpoint's configured fallback code and an
// error is logged for operations.
func New(repo domcb.Repository, codes resultcode.Repository, parser Parser, validator domcb.PortOutValidator,
	outboxRepo outbox.OutboxRepository, tx postgres.TxManager, logger *slog.Logger) *Usecase {
	return &Usecase{repo: repo, codes: codes, parser: parser, validator: validator,
		parsers: map[string]Parser{DefaultProvider: parser},
		outbox:  outboxRepo, tx: tx, logger: logger, now: time.Now}
}

// WithProvider adds the parser for another provider's notifications, received
// at the callback URL carrying that provider's name. Endpoints, storage and
// publication are shared.
func (u *Usecase) WithProvider(name string, p Parser) *Usecase {
	u.parsers[name] = p
	return u
}

// PortOutAlerts queues the customer alert for a port-out validation (D08,
// #196). The linealert usecase implements it.
type PortOutAlerts interface {
	AlertPortOut(ctx context.Context, tenantID, connectorID, callbackID, decision, msisdn, iccid string) error
}

// WithPortOutAlerts sets the alert queue. Without one, no port-out is
// released: the customer must be alerted to every port-out request.
func (u *Usecase) WithPortOutAlerts(a PortOutAlerts) *Usecase {
	u.alerts = a
	return u
}

// Receives reports whether notifications from a provider can be received.
func (u *Usecase) Receives(provider string) bool {
	_, ok := u.parsers[provider]
	return ok
}

func plain(status int, msg string) Reply {
	body, _ := json.Marshal(map[string]string{"message": msg})
	return Reply{Status: status, Body: body}
}

// Receive handles one delivery. Every refusal is answered without saying which
// check failed beyond the status: the caller may not be MVNOC.
func (u *Usecase) Receive(ctx context.Context, in Inbound) Reply {
	provider := in.Provider
	if provider == "" {
		provider = DefaultProvider
	}
	parser, ok := u.parsers[provider]
	if !ok || uuid.Validate(in.EndpointID) != nil {
		return plain(http.StatusNotFound, "not found")
	}
	ep, err := u.repo.EndpointByID(ctx, in.EndpointID)
	if err != nil {
		if !errors.Is(err, domcb.ErrEndpointNotFound) {
			u.logger.ErrorContext(ctx, "callback endpoint lookup failed", slog.String("error", err.Error()))
			return plain(http.StatusInternalServerError, "error")
		}
		return plain(http.StatusNotFound, "not found")
	}
	if err := ep.Authenticate(in.Token, in.Source); err != nil {
		u.logger.WarnContext(ctx, "callback refused",
			slog.String("callback_endpoint_id", ep.CallbackEndpointID),
			slog.String("source", in.Source.String()), slog.String("reason", err.Error()))
		if errors.Is(err, domcb.ErrBadToken) {
			// Not recorded: anyone can send a wrong secret, and a table they
			// can write to is a table they can fill.
			return plain(http.StatusUnauthorized, "unauthorized")
		}
		// The secret matched, so this is MVNOC from an address we do not
		// allow, or a leaked secret. Recorded so it alerts (RUNBOOK §8.6);
		// failing to record never changes the answer.
		if errors.Is(err, domcb.ErrSourceNotAllowed) {
			source := "unknown"
			if in.Source.IsValid() {
				source = in.Source.String()
			}
			if rerr := u.repo.RecordRefusal(ctx, *ep, source, domcb.RefusalSourceNotAllowed); rerr != nil {
				u.logger.ErrorContext(ctx, "callback refusal not recorded",
					slog.String("callback_endpoint_id", ep.CallbackEndpointID), slog.String("error", rerr.Error()))
			}
		}
		return plain(http.StatusForbidden, "forbidden")
	}
	if err := parser.Verify(in.Token, in.Signature, in.Body); err != nil {
		// The URL secret matched but the body is not signed with it: altered
		// in transit, or the provider's webhook holds a different secret.
		// Not recorded, like a wrong secret; logged so a misconfigured
		// webhook is found.
		u.logger.WarnContext(ctx, "callback signature refused",
			slog.String("callback_endpoint_id", ep.CallbackEndpointID),
			slog.String("provider", provider), slog.String("reason", err.Error()))
		return plain(http.StatusUnauthorized, "unauthorized")
	}
	// From here on the endpoint has established the tenant.
	ctx = context.WithValue(ctx, postgres.TenantIDKey, ep.TenantID)

	n, err := parser.Parse(in.Body)
	if err != nil {
		return plain(http.StatusBadRequest, "invalid notification")
	}

	rec := &domcb.Received{
		CallbackID: uuid.NewString(), TenantID: ep.TenantID, ConnectorID: ep.ConnectorID,
		CallbackEndpointID: ep.CallbackEndpointID, RequestType: n.RequestType,
		ProviderTransactionID: n.ProviderTransactionID, BatchID: n.BatchID,
		PayloadDigest: domcb.Digest(in.Body), PayloadJSON: n.Stored, SourceIP: in.Source.String(),
	}

	if n.PortOut != nil {
		return u.answerPortOut(ctx, parser, ep, n, rec)
	}

	var outcome resultcode.Interpretation
	if len(n.Results) > 0 {
		outcome = resultcode.Interpret(http.StatusOK, n.Results, true, func(code string) ([]resultcode.Entry, error) {
			return u.codes.ForCode(ctx, ep.ConnectorID, code)
		})
		rec.ResultCode, rec.ResultClass = outcome.Code, string(outcome.Class)
		rec.Outcome, rec.OutcomeFinal = outcome.Outcome, isFinal(outcome, n.Results)
	} else if n.Outcome != "" {
		outcome = resultcode.Interpretation{Outcome: n.Outcome}
		rec.Outcome, rec.OutcomeFinal = n.Outcome, n.OutcomeFinal
	}
	answers := n.ProviderTransactionID != "" && rec.Outcome != ""

	var redelivered *domcb.Received
	err = u.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		if answers {
			// Taken before anything is read, so the invocation it answers cannot
			// be written in between and miss it (see MatchPending).
			if err := u.repo.LockTransaction(ctx, ep.ConnectorID, n.ProviderTransactionID); err != nil {
				return err
			}
		}
		switch {
		case !n.Known:
			rec.Status = domcb.StatusUnknownType
		case answers:
			rec.Status = domcb.StatusUnmatched
		default:
			rec.Status = domcb.StatusRecorded
		}
		prior, err := u.repo.Record(ctx, rec, domcb.DedupFor(rec, false, ep.RedeliveryWindow))
		if err != nil {
			return err
		}
		if prior != nil {
			redelivered = prior
			// A redelivery is not published again. If the original is still
			// waiting for its invocation, this is another chance to apply it.
			if prior.Status == domcb.StatusUnmatched && prior.ProviderTransactionID != "" && prior.Outcome != "" {
				if !answers {
					if err := u.repo.LockTransaction(ctx, ep.ConnectorID, prior.ProviderTransactionID); err != nil {
						return err
					}
				}
				return u.apply(ctx, *prior)
			}
			return nil
		}
		if answers {
			done, err := u.repo.Complete(ctx, completionOf(*rec))
			if err != nil {
				return err
			}
			if done.InvocationID != "" {
				rec.MatchedInvocationID, rec.Status = done.InvocationID, domcb.StatusSuperseded
				if done.Applied {
					rec.Status = domcb.StatusApplied
				}
				if err := u.repo.Resolve(ctx, rec.CallbackID, rec.Status, done.InvocationID); err != nil {
					return err
				}
			}
		}
		return u.publish(ctx, ep, n, rec, outcome)
	})
	if err != nil {
		// Not stored, so not acknowledged: the provider's redelivery is the retry.
		u.logger.ErrorContext(ctx, "callback could not be stored", slog.String("error", err.Error()),
			slog.String("callback_endpoint_id", ep.CallbackEndpointID))
		return plain(http.StatusInternalServerError, "error")
	}
	if redelivered != nil {
		// Already stored; acknowledge again so the provider stops.
		status, body := parser.Ack(u.now())
		return Reply{Status: status, Body: body}
	}
	if rec.Status == domcb.StatusUnknownType || rec.Status == domcb.StatusUnmatched || rec.Status == domcb.StatusSuperseded {
		u.logger.WarnContext(ctx, "callback needs attention", slog.String("status", rec.Status),
			slog.String("request_type", n.RequestType), slog.String("callback_id", rec.CallbackID))
	}
	status, body := parser.Ack(u.now())
	return Reply{Status: status, Body: body}
}

// isFinal reports whether a notification is the last word on the request it
// answers. Success is. A refusal is, unless the provider says the request is
// held awaiting resolution — a port delayed for workload or missing details
// stays open and can still complete under the same transaction id. Pending
// and unknown outcomes never are.
func isFinal(outcome resultcode.Interpretation, results []resultcode.Result) bool {
	switch outcome.Outcome {
	case resultcode.OutcomeSuccess:
		return true
	case resultcode.OutcomeProviderRejected:
		for _, r := range results {
			if r.AwaitingResolution {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func completionOf(r domcb.Received) domcb.Completion {
	return domcb.Completion{ConnectorID: r.ConnectorID, ProviderTransactionID: r.ProviderTransactionID,
		Outcome: r.Outcome, ResultCode: r.ResultCode, Final: r.OutcomeFinal, CallbackID: r.CallbackID}
}

// apply completes the invocation a stored, unmatched notification answers, if
// it now exists, and publishes that it did. The caller holds the transaction
// id's lock.
func (u *Usecase) apply(ctx context.Context, r domcb.Received) error {
	done, err := u.repo.Complete(ctx, completionOf(r))
	if err != nil || done.InvocationID == "" {
		return err
	}
	status := domcb.StatusSuperseded
	if done.Applied {
		status = domcb.StatusApplied
	}
	if err := u.repo.Resolve(ctx, r.CallbackID, status, done.InvocationID); err != nil {
		return err
	}
	payload, err := json.Marshal(map[string]any{
		"callback_id":             r.CallbackID,
		"connector_id":            r.ConnectorID,
		"request_type":            r.RequestType,
		"provider_transaction_id": r.ProviderTransactionID,
		"matched_invocation_id":   done.InvocationID,
		"status":                  status,
		"outcome":                 r.Outcome,
		"outcome_final":           r.OutcomeFinal,
		"result_code":             r.ResultCode,
	})
	if err != nil {
		return err
	}
	return u.outbox.Create(ctx, &outbox.Outbox{
		AggregateType: "Connector", AggregateID: r.ConnectorID,
		EventType: "ProviderCallbackMatched", PayloadJSON: string(payload), Status: "PENDING",
	})
}

// MatchPending applies the notifications that arrived before the invocation
// they answer was written — a fast provider can call back while our request
// is still being recorded. The invocation ledger calls it after writing a row
// that carries a transaction id. It shares the receiver's lock, so whichever
// of the two commits second sees the other.
func (u *Usecase) MatchPending(ctx context.Context, tenantID, connectorID, providerTransactionID string) error {
	if providerTransactionID == "" {
		return nil
	}
	ctx = context.WithValue(ctx, postgres.TenantIDKey, tenantID)
	return u.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		if err := u.repo.LockTransaction(ctx, connectorID, providerTransactionID); err != nil {
			return err
		}
		waiting, err := u.repo.Unmatched(ctx, connectorID, providerTransactionID)
		if err != nil {
			return err
		}
		for _, r := range waiting {
			if err := u.apply(ctx, r); err != nil {
				return err
			}
		}
		return nil
	})
}

var errNoPortOutAlerts = errors.New("no port-out alert queue is configured: a port-out is not released without a customer alert")

// portOutDecisionTime is how long the validator may take. MVNO-C expects the
// answer within 3 to 5 seconds (Intake Forms, "PortOut Validation response
// time"); the rest of the 3 is for storing the record and the network.
const portOutDecisionTime = 2 * time.Second

// validatePortOut asks the validator and stops waiting after
// portOutDecisionTime, even for one that does not watch its context: the
// customer-account client may first wait for another call's token renewal.
func (u *Usecase) validatePortOut(ctx context.Context, req domcb.PortOutRequest) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, portOutDecisionTime)
	defer cancel()
	type answer struct {
		code string
		err  error
	}
	done := make(chan answer, 1)
	go func() {
		code, err := u.validator.ValidatePortOut(ctx, req)
		done <- answer{code, err}
	}()
	select {
	case a := <-done:
		return a.code, a.err
	case <-ctx.Done():
		return "", fmt.Errorf("no decision within %s: %w", portOutDecisionTime, ctx.Err())
	}
}

// answerPortOut decides a port-out validation. Only the validator can release a
// number, and only with exactly 7A. Anything else — no validator, a failure, an
// answer the spec does not list — gets the endpoint's fallback code, which can
// never be 7A. Every validation is stored: a carrier retrying after a delay
// asks again, and each answer is part of the record.
func (u *Usecase) answerPortOut(ctx context.Context, parser Parser, ep *domcb.Endpoint, n Parsed, rec *domcb.Received) Reply {
	code := ep.PortOutUnavailableCode
	req := *n.PortOut
	req.TenantID, req.ConnectorID = ep.TenantID, ep.ConnectorID
	if u.validator == nil {
		u.logger.ErrorContext(ctx, "port-out validation answered with fallback: no validator is configured",
			slog.String("connector_id", ep.ConnectorID), slog.String("answered", code))
	} else {
		got, err := u.validatePortOut(ctx, req)
		switch {
		case err != nil:
			u.logger.ErrorContext(ctx, "port-out validator failed; answered with fallback",
				slog.String("connector_id", ep.ConnectorID), slog.String("error", err.Error()))
		case !parser.ValidPortOutCode(got):
			u.logger.ErrorContext(ctx, "port-out validator returned an unlisted code; answered with fallback",
				slog.String("connector_id", ep.ConnectorID), slog.String("returned", got))
		default:
			code = got
		}
	}

	rec.Status, rec.AnsweredCode = domcb.StatusAnswered, code
	err := u.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		prior, err := u.repo.Record(ctx, rec, domcb.DedupFor(rec, true, ep.RedeliveryWindow))
		if err != nil {
			return err
		}
		callbackID := rec.CallbackID
		if prior != nil {
			callbackID = prior.CallbackID
		}
		// The alert is stored with the answer: a released number always has
		// its customer alert queued. A redelivery is the same request and is
		// not alerted twice.
		if u.alerts == nil {
			if code == domcb.PortOutApproved {
				return errNoPortOutAlerts
			}
		} else if err := u.alerts.AlertPortOut(ctx, ep.TenantID, ep.ConnectorID, callbackID, code, req.MSISDN, req.ICCID); err != nil {
			// A request that does not name the line cannot be alerted on the
			// line; holding a lawful port for that would hold it forever.
			if code == domcb.PortOutApproved && !errors.Is(err, linealert.ErrNoLine) {
				return err
			}
			u.logger.ErrorContext(ctx, "port-out customer alert could not be queued", slog.String("error", err.Error()),
				slog.String("connector_id", ep.ConnectorID))
		}
		return u.publish(ctx, ep, n, rec, resultcode.Interpretation{})
	})
	if err != nil {
		u.logger.ErrorContext(ctx, "port-out validation could not be stored", slog.String("error", err.Error()),
			slog.String("connector_id", ep.ConnectorID))
		if code == domcb.PortOutApproved {
			// Releasing a number leaves a record or does not happen. The
			// fallback is a delay; the carrier asks again.
			code = ep.PortOutUnavailableCode
		}
	}
	return Reply{Status: http.StatusOK, Body: parser.PortOutAnswer(code)}
}

func (u *Usecase) publish(ctx context.Context, ep *domcb.Endpoint, n Parsed, rec *domcb.Received, outcome resultcode.Interpretation) error {
	payload, err := json.Marshal(map[string]any{
		"callback_id":             rec.CallbackID,
		"connector_id":            ep.ConnectorID,
		"request_type":            n.RequestType,
		"provider_transaction_id": n.ProviderTransactionID,
		"batch_id":                n.BatchID,
		"matched_invocation_id":   rec.MatchedInvocationID,
		"status":                  rec.Status,
		"outcome":                 outcome.Outcome,
		"result_code":             outcome.Code,
		"action_to_fix":           outcome.ActionToFix,
		"answered_code":           rec.AnsweredCode,
		"outcome_final":           rec.OutcomeFinal,
		"payload_digest":          rec.PayloadDigest,
		"notification":            n.EventPayload,
	})
	if err != nil {
		return err
	}
	return u.outbox.Create(ctx, &outbox.Outbox{
		AggregateType: "Connector", AggregateID: ep.ConnectorID,
		EventType: n.EventName, PayloadJSON: string(payload), Status: "PENDING",
	})
}
