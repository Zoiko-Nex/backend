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

// SignatureHeader is the HMAC-SHA256 signature header providers must send
// (platform-interface-control §7).
const SignatureHeader = "X-ZoikoNex-Signature"

// HandleWebhook ingests an inbound provider webhook. It is a PUBLIC route (no
// JWT — providers don't carry one); authenticity is established by verifying
// the HMAC-SHA256 signature over the raw body against the shared secret. The
// tenant is resolved from the signed, normalised payload (the
// integration-ecosystem connector maps the provider account → tenant).
//
// POST /v1/webhooks/{provider}
func (h *HTTPHandler) HandleWebhook(w http.ResponseWriter, r *http.Request) {
	providerName := r.PathValue("provider")

	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20)) // 1 MiB cap
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "could not read body", false)
		return
	}

	// HMAC verification. Fail CLOSED: an unconfigured secret means we cannot
	// authenticate the caller, so we must reject (not accept) the webhook. The
	// dev escape hatch requires an explicit opt-in.
	if h.webhookSecret == "" {
		if os.Getenv("ALLOW_DEV_WEBHOOK") != "true" {
			h.logger.Error("webhook rejected: WEBHOOK_SIGNING_SECRET not configured",
				slog.String("provider", providerName))
			writeError(w, http.StatusServiceUnavailable, "MISCONFIGURED",
				"webhook signature verification is not configured", false)
			return
		}
		h.logger.Warn("webhook signature verification skipped (ALLOW_DEV_WEBHOOK=true, dev only)",
			slog.String("provider", providerName))
	} else if !validHMAC(h.webhookSecret, body, r.Header.Get(SignatureHeader)) {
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
