package http

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"os"

	pgstore "zoikonex/payments/internal/repository/postgres"
	webhookUC "zoikonex/payments/internal/usecase/webhook"
)

// SignatureHeader is the HMAC-SHA256 signature header this legacy route expects.
const SignatureHeader = "X-ZoikoNex-Signature"

// HandleWebhook is the SUPERSEDED inbound provider webhook route.
//
// It is replaced by the §17.1 gateway at
// POST /v1/webhooks/inbound/{connection_id} in integration-ecosystem, and it is
// disabled unless PAYMENTS_LEGACY_WEBHOOK=true is set explicitly.
//
// Why it is disabled rather than left running. Six controls fail here at once:
//
//	INT-TEN-001/003  the tenant was read straight out of the request body. The
//	                 doc comment claimed "the integration-ecosystem connector
//	                 maps the provider account → tenant", but no such component
//	                 was in the path — the route is public and the body was
//	                 trusted. Combined with the next point, anyone holding the
//	                 one secret could act for any tenant.
//	INT-LCM-009/010  one global WEBHOOK_SIGNING_SECRET across every provider and
//	                 both environments, with no per-connection binding.
//	INT-WHK-002      the scheme is our own HMAC over the body. A real Stripe
//	                 webhook carries Stripe-Signature and could never verify
//	                 against it, so this route can only have been serving
//	                 traffic ZoikoNex signed itself.
//	INT-WHK-004      the signature covers no timestamp, so a captured delivery
//	                 replays indefinitely.
//	INT-WHK-005      dedup keyed on (tenant_id, provider_event_id) rather than
//	                 the connection.
//	INT-ARC-001/006  inbound termination and provider-shaped fields belong at
//	                 the edge, not in a core business domain.
//
// The opt-in exists so an environment that still points a sender here fails
// visibly and is migrated deliberately, rather than losing traffic on deploy.
// It is not a supported production configuration.
//
// POST /v1/webhooks/{provider}
func (h *HTTPHandler) HandleWebhook(w http.ResponseWriter, r *http.Request) {
	providerName := r.PathValue("provider")

	if os.Getenv("PAYMENTS_LEGACY_WEBHOOK") != "true" {
		h.logger.Warn("legacy payments webhook route is disabled",
			slog.String("provider", providerName),
			slog.String("replacement", "POST /v1/webhooks/inbound/{connection_id} on integration-ecosystem"))
		writeError(w, http.StatusGone, "ROUTE_SUPERSEDED",
			"this route is superseded by the integration-ecosystem inbound webhook gateway "+
				"(POST /v1/webhooks/inbound/{connection_id}); set PAYMENTS_LEGACY_WEBHOOK=true only to migrate off it",
			false)
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20)) // 1 MiB cap
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "could not read body", false)
		return
	}

	// HMAC verification, with no way past it. ALLOW_DEV_WEBHOOK used to skip the
	// check entirely on an unconfigured secret; it shipped in the production
	// binary, and a single environment variable turned a public route into an
	// unauthenticated one that could assert any tenant. There is no dev escape
	// hatch now — an unconfigured secret means the caller cannot be
	// authenticated, which is a reason to refuse and never a reason to proceed.
	if h.webhookSecret == "" {
		h.logger.Error("webhook rejected: WEBHOOK_SIGNING_SECRET not configured",
			slog.String("provider", providerName))
		writeError(w, http.StatusServiceUnavailable, "MISCONFIGURED",
			"webhook signature verification is not configured", false)
		return
	}
	if !validHMAC(h.webhookSecret, body, r.Header.Get(SignatureHeader)) {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "invalid webhook signature", false)
		return
	}

	var payload struct {
		TenantID          string         `json:"tenant_id"`
		ProviderEventID   string         `json:"provider_event_id"`
		Kind              string         `json:"kind"`
		ProviderPaymentID string         `json:"provider_payment_id"`
		AmountMinorUnits  int64          `json:"amount_minor_units"`
		CurrencyCode      string         `json:"currency_code"`
		Data              map[string]any `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "invalid webhook JSON: "+err.Error(), false)
		return
	}
	// INT-TEN-001: this is the control that cannot be repaired in place. There is
	// no connection registry here to resolve a tenant from, so the payload's own
	// claim is all there is — which is exactly why the route is disabled by
	// default and the gateway exists.
	if payload.TenantID == "" {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "tenant_id is required in the webhook payload", false)
		return
	}
	if payload.ProviderEventID == "" || payload.ProviderPaymentID == "" {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "provider_event_id and provider_payment_id are required", false)
		return
	}

	// Bind tenant into context so the outbox record is tenant-scoped.
	ctx := context.WithValue(r.Context(), pgstore.TenantIDKey, normalizeID(payload.TenantID))

	res, err := h.webhookUC.Process(ctx, normalizeID(payload.TenantID), webhookUC.Input{
		ProviderName:      providerName,
		ProviderEventID:   payload.ProviderEventID,
		Kind:              payload.Kind,
		ProviderPaymentID: payload.ProviderPaymentID,
		AmountMinor:       payload.AmountMinorUnits,
		CurrencyCode:      payload.CurrencyCode,
		RawData:           payload.Data,
		CorrelationID:     pgstore.GetCorrelationID(r.Context()),
	})
	if err != nil {
		h.handleDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func validHMAC(secret string, body []byte, signature string) bool {
	if signature == "" {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	expected := hex.EncodeToString(mac.Sum(nil))
	// Allow an optional "sha256=" prefix.
	if len(signature) > 7 && signature[:7] == "sha256=" {
		signature = signature[7:]
	}
	return hmac.Equal([]byte(expected), []byte(signature))
}
