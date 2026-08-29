package http

import (
	"errors"
	"io"
	"log/slog"
	"net/http"

	inboundUC "zoikonex/integration-ecosystem/internal/usecase/inboundwebhook"
)

// MaxInboundWebhookBody caps what the gateway will read from an unauthenticated
// caller. INT-API-005: the edge enforces body size before anything downstream
// sees the request, and this route is reachable without a token, so the cap has
// to be here rather than in a handler further in.
const MaxInboundWebhookBody = 1 << 20 // 1 MiB

// ReceiveInboundWebhook is the §17.1 inbound gateway.
//
// POST /v1/webhooks/inbound/{connection_id}
//
// This is a public route by necessity — a provider carries no ZoikoNex JWT — so
// every control the auth chain would normally apply has to be applied here
// instead, in the order INT-WHK-001 sets out: source authentication, replay
// window, schema, then tenant resolution. Until all four pass the request is
// untrusted input and nothing downstream sees it.
//
// It exists here rather than in payments because INT-ARC-001 and INT-ARC-006 put
// inbound termination and provider-specific semantics at the edge. The payments
// receiver it replaces read its tenant out of the request body.
func (h *HTTPHandler) ReceiveInboundWebhook(w http.ResponseWriter, r *http.Request) {
	connectionID := r.PathValue("connection_id")
	if connectionID == "" {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "connection id is required")
		return
	}
	if h.inboundWebhookUsecase == nil {
		// Fail closed, and say which configuration is missing rather than
		// crash-looping — the pattern the credential routes already follow.
		respondHTTPError(w, r, http.StatusServiceUnavailable, "MISCONFIGURED",
			"inbound webhook verification is not configured: WEBHOOK_SECRET_ENC_KEY is unset")
		return
	}

	// The body is read once and passed through untouched. Signatures cover the
	// raw bytes; decoding and re-encoding would change them.
	body, err := io.ReadAll(io.LimitReader(r.Body, MaxInboundWebhookBody+1))
	if err != nil {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "could not read request body")
		return
	}
	if len(body) > MaxInboundWebhookBody {
		respondHTTPError(w, r, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE",
			"inbound webhook body exceeds the 1 MiB limit")
		return
	}

	outcome, err := h.inboundWebhookUsecase.Receive(r.Context(), inboundUC.Request{
		ConnectionID:    connectionID,
		Environment:     h.environment,
		RawBody:         body,
		SignatureHeader: inboundSignatureHeader(r),
		SafeHeaders:     safeInboundHeaders(r),
		CorrelationID:   GetCorrelationID(r.Context()),
	})
	if err != nil {
		var rejection *inboundUC.Rejection
		if errors.As(err, &rejection) {
			// The message is the rejection's own, which names the control that
			// refused it and nothing about the endpoint's configuration.
			respondHTTPError(w, r, rejection.Status, rejection.Code, rejection.Error())
			return
		}
		h.logger.ErrorContext(r.Context(), "inbound webhook receipt failed",
			slog.String("connection_id", connectionID), slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR",
			"inbound webhook could not be processed")
		return
	}

	// 200 for a duplicate as well as a first receipt. A provider retrying is
	// ordinary at-least-once behaviour (INT-WHK-010 in the other direction), and
	// answering an error would keep it retrying something already accepted.
	respond(w, http.StatusOK, map[string]any{
		"status":           "ACCEPTED",
		"duplicate":        outcome.Duplicate,
		"inbound_event_id": outcome.InboundEventID,
	})
}

// inboundSignatureHeader finds the signature under whichever header the provider
// uses. The endpoint records which one it expects, but the handler has not
// loaded the endpoint yet — that lookup belongs to the use case — so all the
// supported names are read and the verifier decides.
func inboundSignatureHeader(r *http.Request) string {
	for _, name := range []string{"Stripe-Signature", "X-ZoikoNex-Signature", "X-Webhook-Signature"} {
		if v := r.Header.Get(name); v != "" {
			return v
		}
	}
	return ""
}

// safeInboundHeaders selects the headers worth keeping on a quarantine record.
//
// An allowlist rather than a denylist: a quarantine record is written for
// traffic that failed authentication, so anything not known to be safe should
// not be persisted. Authorization, cookies and the signature itself are
// therefore absent by construction (INT-DPR-006).
func safeInboundHeaders(r *http.Request) map[string]string {
	out := make(map[string]string, 4)
	for _, name := range []string{"User-Agent", "Content-Type", "X-Correlation-Id", "X-Forwarded-For"} {
		if v := r.Header.Get(name); v != "" {
			out[name] = v
		}
	}
	return out
}
