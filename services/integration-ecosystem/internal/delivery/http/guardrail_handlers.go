package http

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"zoikonex/integration-ecosystem/internal/delivery/http/mapper"
	domgr "zoikonex/integration-ecosystem/internal/domain/guardrail"
	pgstore "zoikonex/integration-ecosystem/internal/repository/postgres"
)

// The pre-dispatch guardrail registries (ZN-INT-IDD-001 §3, §9, §15): UAT test
// subscribers, provider rate policies and sub-brand authorizations. All of it is
// data the console maintains; none of it is in code.

// guardrailsReady checks configuration and that every id in the path is a
// UUID, so a malformed id is a 400 rather than a database cast error.
func (h *HTTPHandler) guardrailsReady(w http.ResponseWriter, r *http.Request) bool {
	if h.guardrails == nil {
		respondHTTPError(w, r, http.StatusServiceUnavailable, "MISCONFIGURED", "guardrails are not configured")
		return false
	}
	for _, name := range []string{"id", "subscriber_id", "policy_id", "authorization_id"} {
		if v := r.PathValue(name); v != "" && !isValidUUID(v) {
			respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", name+" must be a UUID")
			return false
		}
	}
	return true
}

func (h *HTTPHandler) writeGuardrailError(w http.ResponseWriter, r *http.Request, op string, err error) {
	status, code, msg := classifyGuardrailError(err)
	if status == http.StatusInternalServerError {
		h.logger.ErrorContext(r.Context(), op+" failed", slog.String("error", err.Error()))
	}
	respondHTTPError(w, r, status, code, msg)
}

// classifyGuardrailError maps a guardrail error to the answer the API gives for
// it. Only an INTERNAL_ERROR is worth retrying unchanged.
func classifyGuardrailError(err error) (status int, code, message string) {
	switch {
	case errors.Is(err, domgr.ErrConnectorAbsent):
		return http.StatusNotFound, "NOT_FOUND", "connector not found"
	case errors.Is(err, domgr.ErrNotATestSubscriber), errors.Is(err, domgr.ErrPolicyNotFound),
		errors.Is(err, domgr.ErrBrandNotAuthorized):
		return http.StatusNotFound, "NOT_FOUND", "no such active entry on this connector"
	case errors.Is(err, pgstore.ErrTestSubscriberExists), errors.Is(err, pgstore.ErrBrandAlreadyAuthorized):
		return http.StatusConflict, "ALREADY_EXISTS", err.Error()
	case errors.Is(err, domgr.ErrNoHasher):
		return http.StatusServiceUnavailable, "MISCONFIGURED", err.Error()
	case errors.Is(err, domgr.ErrInvalidPolicy), errors.Is(err, domgr.ErrInvalidAuthorization),
		errors.Is(err, domgr.ErrInvalidReference), errors.Is(err, domgr.ErrLabelRequired):
		return http.StatusUnprocessableEntity, "VALIDATION_FAILED", err.Error()
	default:
		return http.StatusInternalServerError, "INTERNAL_ERROR", "could not update guardrails"
	}
}

// ─── Test subscribers ────────────────────────────────────────────────────────

// ListTestSubscribers godoc
// GET /v1/connectors/{id}/test-subscribers
func (h *HTTPHandler) ListTestSubscribers(w http.ResponseWriter, r *http.Request) {
	if !h.guardrailsReady(w, r) {
		return
	}
	subs, err := h.guardrails.ListTestSubscribers(r.Context(), r.PathValue("id"))
	if err != nil {
		h.writeGuardrailError(w, r, "ListTestSubscribers", err)
		return
	}
	respond(w, http.StatusOK, map[string]any{"test_subscribers": mapper.MapTestSubscribers(subs)})
}

// AddTestSubscriber godoc
// POST /v1/connectors/{id}/test-subscribers
//
// The identifier is accepted here and never returned: it is stored as an HMAC
// with its last four digits for display.
func (h *HTTPHandler) AddTestSubscriber(w http.ResponseWriter, r *http.Request) {
	if !h.guardrailsReady(w, r) {
		return
	}
	var req struct {
		IdentifierType string     `json:"identifier_type"`
		Identifier     string     `json:"identifier"`
		Label          string     `json:"label"`
		ExpiresAt      *time.Time `json:"expires_at"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "invalid request body")
		return
	}
	sub, err := h.guardrails.AddTestSubscriber(r.Context(), r.PathValue("id"), ActorFromContext(r.Context()),
		req.Label, domgr.SubscriberRef{Type: domgr.IdentifierType(req.IdentifierType), Value: req.Identifier}, req.ExpiresAt)
	if err != nil {
		h.writeGuardrailError(w, r, "AddTestSubscriber", err)
		return
	}
	respond(w, http.StatusCreated, mapper.MapTestSubscriber(*sub))
}

// RemoveTestSubscriber godoc
// DELETE /v1/connectors/{id}/test-subscribers/{subscriber_id}
func (h *HTTPHandler) RemoveTestSubscriber(w http.ResponseWriter, r *http.Request) {
	if !h.guardrailsReady(w, r) {
		return
	}
	if err := h.guardrails.RemoveTestSubscriber(r.Context(), r.PathValue("id"),
		r.PathValue("subscriber_id"), ActorFromContext(r.Context())); err != nil {
		h.writeGuardrailError(w, r, "RemoveTestSubscriber", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ─── Rate policies ───────────────────────────────────────────────────────────

// ListRatePolicies godoc
// GET /v1/connectors/{id}/rate-policies
func (h *HTTPHandler) ListRatePolicies(w http.ResponseWriter, r *http.Request) {
	if !h.guardrailsReady(w, r) {
		return
	}
	policies, err := h.guardrails.ListRatePolicies(r.Context(), r.PathValue("id"))
	if err != nil {
		h.writeGuardrailError(w, r, "ListRatePolicies", err)
		return
	}
	respond(w, http.StatusOK, map[string]any{"rate_policies": mapper.MapRatePolicies(policies)})
}

// SetRatePolicies godoc
// PUT /v1/connectors/{id}/rate-policies
//
// Creates or replaces policies by name, all or nothing. Accepts a provider's
// reference file (reference-data/<provider>/rate-policies.json) as-is.
func (h *HTTPHandler) SetRatePolicies(w http.ResponseWriter, r *http.Request) {
	if !h.guardrailsReady(w, r) {
		return
	}
	var req struct {
		RatePolicies []domgr.RatePolicy `json:"rate_policies"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "invalid request body")
		return
	}
	saved, err := h.guardrails.SetRatePolicies(r.Context(), r.PathValue("id"), ActorFromContext(r.Context()), req.RatePolicies)
	if err != nil {
		h.writeGuardrailError(w, r, "SetRatePolicies", err)
		return
	}
	respond(w, http.StatusOK, map[string]any{"rate_policies": mapper.MapRatePolicies(saved)})
}

// RemoveRatePolicy godoc
// DELETE /v1/connectors/{id}/rate-policies/{policy_id}
func (h *HTTPHandler) RemoveRatePolicy(w http.ResponseWriter, r *http.Request) {
	if !h.guardrailsReady(w, r) {
		return
	}
	if err := h.guardrails.RemoveRatePolicy(r.Context(), r.PathValue("id"),
		r.PathValue("policy_id"), ActorFromContext(r.Context())); err != nil {
		h.writeGuardrailError(w, r, "RemoveRatePolicy", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ─── Brand authorizations ────────────────────────────────────────────────────

// ListBrandAuthorizations godoc
// GET /v1/connectors/{id}/brand-authorizations
func (h *HTTPHandler) ListBrandAuthorizations(w http.ResponseWriter, r *http.Request) {
	if !h.guardrailsReady(w, r) {
		return
	}
	auths, err := h.guardrails.ListBrandAuthorizations(r.Context(), r.PathValue("id"))
	if err != nil {
		h.writeGuardrailError(w, r, "ListBrandAuthorizations", err)
		return
	}
	respond(w, http.StatusOK, map[string]any{"brand_authorizations": mapper.MapBrandAuthorizations(auths)})
}

// AddBrandAuthorization godoc
// POST /v1/connectors/{id}/brand-authorizations
//
// Records the carrier's approval (for T-Mobile, the Third-Party Reseller
// application) for a sub-brand to provision through this parent-brand
// connector.
func (h *HTTPHandler) AddBrandAuthorization(w http.ResponseWriter, r *http.Request) {
	if !h.guardrailsReady(w, r) {
		return
	}
	var req struct {
		AuthorizedBrand        string `json:"authorized_brand"`
		AuthorizationReference string `json:"authorization_reference"`
		AuthorizedOn           string `json:"authorized_on"`
		ExpiresOn              string `json:"expires_on"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "invalid request body")
		return
	}
	if !isValidUUID(normalizeID(req.AuthorizedBrand)) {
		respondHTTPError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", "authorized_brand must be a UUID")
		return
	}
	authorizedOn, err := time.Parse("2006-01-02", req.AuthorizedOn)
	if err != nil {
		respondHTTPError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", "authorized_on must be YYYY-MM-DD")
		return
	}
	a := domgr.BrandAuthorization{BrandID: normalizeID(req.AuthorizedBrand),
		AuthorizationReference: req.AuthorizationReference, AuthorizedOn: authorizedOn}
	if req.ExpiresOn != "" {
		expires, err := time.Parse("2006-01-02", req.ExpiresOn)
		if err != nil || expires.Before(authorizedOn) {
			respondHTTPError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED",
				"expires_on must be YYYY-MM-DD and not before authorized_on")
			return
		}
		a.ExpiresOn = &expires
	}
	saved, err := h.guardrails.AddBrandAuthorization(r.Context(), r.PathValue("id"), ActorFromContext(r.Context()), a)
	if err != nil {
		h.writeGuardrailError(w, r, "AddBrandAuthorization", err)
		return
	}
	respond(w, http.StatusCreated, mapper.MapBrandAuthorization(*saved))
}

// RevokeBrandAuthorization godoc
// DELETE /v1/connectors/{id}/brand-authorizations/{authorization_id}
func (h *HTTPHandler) RevokeBrandAuthorization(w http.ResponseWriter, r *http.Request) {
	if !h.guardrailsReady(w, r) {
		return
	}
	if err := h.guardrails.RevokeBrandAuthorization(r.Context(), r.PathValue("id"),
		r.PathValue("authorization_id"), ActorFromContext(r.Context())); err != nil {
		h.writeGuardrailError(w, r, "RevokeBrandAuthorization", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
