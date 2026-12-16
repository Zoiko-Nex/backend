package http

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"zoikonex/integration-ecosystem/internal/delivery/http/mapper"
	domconn "zoikonex/integration-ecosystem/internal/domain/connector"
	domcred "zoikonex/integration-ecosystem/internal/domain/credential"
	domonb "zoikonex/integration-ecosystem/internal/domain/onboarding"
	onboardingUC "zoikonex/integration-ecosystem/internal/usecase/onboarding"
)

// Connector onboarding endpoints — the API behind a self-service "connect Stripe"
// screen.
//
// Two ED-2026-08 controls shape every handler here:
//
//	§4.4 A credential is submitted once through this audited API and is never
//	     readable again. No response in this file contains secret material, and
//	     the request body is never logged.
//	§10  Activation is maker–checker: the identity that configures a connection
//	     cannot qualify, approve or activate it.

func (h *HTTPHandler) onboardingReady(w http.ResponseWriter, r *http.Request) bool {
	if h.onboardingUsecase == nil {
		respondHTTPError(w, r, http.StatusServiceUnavailable, "ONBOARDING_NOT_CONFIGURED",
			"Connector onboarding is not configured on this deployment: set VAULT_ADDR so submitted credentials can be stored in Vault.") // ED-2026-08 §4.4
		return false
	}
	return true
}

// ─── Credentials (§4.4) ───────────────────────────────────────────────────────

// SubmitCredential godoc
// POST /v1/connectors/{id}/credentials
//
// The only lawful way to give ZoikoNex a provider secret. The value goes straight
// to Vault; what comes back is metadata — fingerprint, hint suffix, status — and
// never the secret.
func (h *HTTPHandler) SubmitCredential(w http.ResponseWriter, r *http.Request) {
	if !h.onboardingReady(w, r) {
		return
	}
	connectorID := r.PathValue("id")
	if connectorID == "" {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Connector ID is required.")
		return
	}

	var req struct {
		Environment    string `json:"environment"`
		CredentialType string `json:"credential_type"`
		// API_KEY / HMAC
		Value      string `json:"value"`
		HeaderName string `json:"header_name"`
		Scheme     string `json:"scheme"`
		// OAUTH2_CLIENT_CREDENTIALS
		ClientID     string `json:"client_id"`
		ClientSecret string `json:"client_secret"`
		TokenURL     string `json:"token_url"`
		Scope        string `json:"scope"`
		// MTLS
		ClientCert string `json:"client_cert"`
		ClientKey  string `json:"client_key"`
		// JWT_PASSWORD_GRANT. Omitting these made the type unusable through this
		// API: Material.Validate requires all three, so every submission failed
		// with "username and password are required" no matter what the caller
		// sent. It is the grant the Nexus MVNE adapter speaks, and Nexus is the
		// only carrier adapter that ships — so carrier onboarding could not be
		// completed through the API at all, and the console's onboarding wizard
		// worked around it by putting the username in header_name, which stored
		// a username as an HTTP header name and still failed validation.
		Username string `json:"username"`
		Password string `json:"password"`
		LoginURL string `json:"login_url"`

		ExpiresAt *time.Time `json:"expires_at"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		// The decode error is not echoed: a malformed body can contain a partial
		// secret, and Go's decoder quotes offending input.
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Request body is not valid JSON.")
		return
	}
	// Which environment a credential authenticates to is stated, never assumed:
	// an absent value used to become PRODUCTION.
	if strings.TrimSpace(req.Environment) == "" {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "environment is required: SANDBOX or PRODUCTION.")
		return
	}

	cred, err := h.onboardingUsecase.SubmitCredential(r.Context(), onboardingUC.SubmitCredentialRequest{
		ConnectorID:    connectorID,
		Environment:    req.Environment,
		CredentialType: req.CredentialType,
		Material: domcred.Material{
			Value:        req.Value,
			HeaderName:   req.HeaderName,
			Scheme:       req.Scheme,
			ClientID:     req.ClientID,
			ClientSecret: req.ClientSecret,
			TokenURL:     req.TokenURL,
			Scope:        req.Scope,
			ClientCert:   req.ClientCert,
			ClientKey:    req.ClientKey,
			Username:     req.Username,
			Password:     req.Password,
			LoginURL:     req.LoginURL,
		},
		ExpiresAt:     req.ExpiresAt,
		SubmittedBy:   ActorFromContext(r.Context()),
		CorrelationID: GetCorrelationID(r.Context()),
	})
	if err != nil {
		h.writeOnboardingError(w, r, "SubmitCredential", err)
		return
	}
	respond(w, http.StatusCreated, credentialView(cred))
}

// ListCredentials godoc
// GET /v1/connectors/{id}/credentials
func (h *HTTPHandler) ListCredentials(w http.ResponseWriter, r *http.Request) {
	if !h.onboardingReady(w, r) {
		return
	}
	creds, err := h.onboardingUsecase.ListCredentials(r.Context(), r.PathValue("id"))
	if err != nil {
		h.logger.ErrorContext(r.Context(), "ListCredentials failed", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to list credentials.")
		return
	}
	out := make([]map[string]any, 0, len(creds))
	for i := range creds {
		out = append(out, credentialView(&creds[i]))
	}
	respond(w, http.StatusOK, map[string]any{"credentials": out})
}

// RevokeCredential godoc
// DELETE /v1/credentials/{id}?compromised=true
//
// Removes the secret from Vault and records the transition. `compromised=true`
// follows §13.3: on credible suspicion the credential is presumed compromised,
// which is a distinct state from an orderly revocation because it opens an
// incident that must be closed with evidence.
func (h *HTTPHandler) RevokeCredential(w http.ResponseWriter, r *http.Request) {
	if !h.onboardingReady(w, r) {
		return
	}
	credentialID := r.PathValue("id")
	if credentialID == "" {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Credential ID is required.")
		return
	}
	var req struct {
		Note string `json:"note"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	compromised := r.URL.Query().Get("compromised") == "true"
	if err := h.onboardingUsecase.RevokeCredential(r.Context(), credentialID,
		ActorFromContext(r.Context()), req.Note, compromised); err != nil {
		h.writeOnboardingError(w, r, "RevokeCredential", err)
		return
	}
	status := domonb.CredRevoked
	if compromised {
		status = domonb.CredCompromised
	}
	respond(w, http.StatusOK, map[string]string{"credential_id": credentialID, "status": status})
}

// credentialView is the §4.4 metadata projection. Constructed explicitly rather
// than marshalling the struct, so a future field cannot leak by being added to the
// domain type.
func credentialView(c *domonb.Credential) map[string]any {
	view := map[string]any{
		"credential_id":   c.CredentialID,
		"connector_id":    c.ConnectorID,
		"environment":     c.Environment,
		"credential_type": c.CredentialType,
		"fingerprint":     c.PublicFingerprint(),
		"status":          c.Status,
		"submitted_by":    c.SubmittedBy,
		"created_at":      c.CreatedAt,
	}
	if c.HintSuffix != "" {
		// The convention every provider console uses, so a human can match this
		// against the key shown in Stripe's own dashboard.
		view["hint"] = "••••" + c.HintSuffix
	}
	if c.ExpiresAt != nil {
		view["expires_at"] = c.ExpiresAt
	}
	if c.LastUsedAt != nil {
		view["last_used_at"] = c.LastUsedAt
	}
	if c.RotatedAt != nil {
		view["rotated_at"] = c.RotatedAt
	}
	if c.Status == domonb.CredCompromised {
		view["compromised_at"] = c.CompromisedAt
		view["compromise_note"] = c.CompromiseNote
	}
	return view
}

// ─── Maker–checker activation (§10) ───────────────────────────────────────────

// RequestActivation godoc
// POST /v1/connectors/{id}/activation-requests
//
// Stage 1, the maker. Refuses a production request whose §4.1 topology is
// incomplete, because the conditional approver set is computed from those exact
// attributes — an incomplete topology would silently shorten the approval list.
func (h *HTTPHandler) RequestActivation(w http.ResponseWriter, r *http.Request) {
	if !h.onboardingReady(w, r) {
		return
	}
	connectorID := r.PathValue("id")
	if connectorID == "" {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Connector ID is required.")
		return
	}
	var req struct {
		Environment    string `json:"environment"`
		AdapterVersion string `json:"adapter_version"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Request body is not valid JSON.")
		return
	}
	if strings.TrimSpace(req.Environment) == "" {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "environment is required: SANDBOX or PRODUCTION.")
		return
	}

	act, err := h.onboardingUsecase.RequestActivation(r.Context(), connectorID,
		req.Environment, req.AdapterVersion,
		ActorFromContext(r.Context()), GetCorrelationID(r.Context()))
	if err != nil {
		h.writeOnboardingError(w, r, "RequestActivation", err)
		return
	}
	required, _ := h.onboardingUsecase.RequiredApprovals(r.Context(), connectorID)
	respond(w, http.StatusCreated, map[string]any{
		"activation":         mapper.MapActivation(act),
		"required_approvals": required,
	})
}

// RecordQualification godoc
// POST /v1/activations/{id}/qualification
//
// Stage 2. Scope-gated to the qualification service rather than a human, because
// §10 makes this an automated gate — a person asserting "tests passed" is the
// thing it exists to replace.
func (h *HTTPHandler) RecordQualification(w http.ResponseWriter, r *http.Request) {
	if !h.onboardingReady(w, r) {
		return
	}
	var req struct {
		Suite  string `json:"suite"`
		Digest string `json:"digest"`
		// A pointer so an omitted result is refused, not read as false: an empty
		// body used to record a FAILED qualification while the caller was told
		// it had been recorded.
		Passed         *bool  `json:"passed"`
		OverrideReason string `json:"override_reason"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Request body is not valid JSON.")
		return
	}
	if req.Passed == nil {
		respondHTTPError(w, r, http.StatusUnprocessableEntity, "VALIDATION_ERROR", "passed is required (true or false)")
		return
	}
	ctx, ok := h.soloOverride(w, r, req.OverrideReason)
	if !ok {
		return
	}
	act, err := h.onboardingUsecase.RecordQualification(ctx, r.PathValue("id"),
		req.Suite, req.Digest, *req.Passed, ActorFromContext(r.Context()))
	if err != nil {
		h.writeOnboardingError(w, r, "RecordQualification", err)
		return
	}
	respond(w, http.StatusOK, mapper.MapActivation(act))
}

// WithdrawActivation godoc
// POST /v1/activations/{id}/withdraw
//
// Closes an open request without activating it — the way out of a request that
// can no longer complete, which otherwise blocks the environment.
func (h *HTTPHandler) WithdrawActivation(w http.ResponseWriter, r *http.Request) {
	if !h.onboardingReady(w, r) {
		return
	}
	var req struct {
		Reason string `json:"reason"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Request body is not valid JSON.")
		return
	}
	act, err := h.onboardingUsecase.Withdraw(r.Context(), r.PathValue("id"), ActorFromContext(r.Context()), req.Reason)
	if err != nil {
		h.writeOnboardingError(w, r, "WithdrawActivation", err)
		return
	}
	respond(w, http.StatusOK, mapper.MapActivation(act))
}

// ApproveActivation godoc
// POST /v1/activations/{id}/approvals
//
// Stages 3 to 5. One decision per role, and final: a role cannot be re-decided,
// and one identity cannot sign two roles. A change of mind needs a new request.
func (h *HTTPHandler) ApproveActivation(w http.ResponseWriter, r *http.Request) {
	if !h.onboardingReady(w, r) {
		return
	}
	var req struct {
		Role           string `json:"role"`
		Decision       string `json:"decision"`
		Note           string `json:"note"`
		OverrideReason string `json:"override_reason"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Request body is not valid JSON.")
		return
	}
	// A decision is a signature: never inferred from an absent field.
	if req.Decision != "APPROVED" && req.Decision != "REJECTED" {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "decision is required: APPROVED or REJECTED.")
		return
	}
	ctx, ok := h.soloOverride(w, r, req.OverrideReason)
	if !ok {
		return
	}
	act, err := h.onboardingUsecase.Approve(ctx, r.PathValue("id"),
		req.Role, ActorFromContext(r.Context()), req.Decision, req.Note)
	if err != nil {
		h.writeOnboardingError(w, r, "ApproveActivation", err)
		return
	}
	respond(w, http.StatusOK, mapper.MapActivation(act))
}

// ActivateConnection godoc
// POST /v1/activations/{id}/activate
//
// Stage 6, the checker — the only path that flips a connector to ACTIVE. Refuses
// if the caller is the maker or any approver, if qualification has not passed, or
// if a mandatory approval is missing.
func (h *HTTPHandler) ActivateConnection(w http.ResponseWriter, r *http.Request) {
	if !h.onboardingReady(w, r) {
		return
	}
	// The body is optional: it carries only a super-admin override reason.
	var req struct {
		OverrideReason string `json:"override_reason"`
	}
	if r.Body != nil && r.ContentLength != 0 {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Request body is not valid JSON.")
			return
		}
	}
	ctx, ok := h.soloOverride(w, r, req.OverrideReason)
	if !ok {
		return
	}
	act, err := h.onboardingUsecase.Activate(ctx, r.PathValue("id"), ActorFromContext(r.Context()))
	if err != nil {
		h.writeOnboardingError(w, r, "ActivateConnection", err)
		return
	}
	respond(w, http.StatusOK, mapper.MapActivation(act))
}

// ListActivations godoc
// GET /v1/connectors/{id}/activation-requests
func (h *HTTPHandler) ListActivations(w http.ResponseWriter, r *http.Request) {
	if !h.onboardingReady(w, r) {
		return
	}
	connectorID := r.PathValue("id")
	acts, err := h.onboardingUsecase.ListActivations(r.Context(), connectorID)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "ListActivations failed", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to list activation requests.")
		return
	}
	required, _ := h.onboardingUsecase.RequiredApprovals(r.Context(), connectorID)
	respond(w, http.StatusOK, map[string]any{
		"activations":        mapper.MapActivations(acts),
		"required_approvals": required,
	})
}

// soloOverride applies a super-admin override reason to the request context.
// No reason leaves the identity rules in force. A reason from anyone without a
// super-admin role is refused outright rather than ignored, so nobody believes
// an override was recorded when it was not.
func (h *HTTPHandler) soloOverride(w http.ResponseWriter, r *http.Request, reason string) (context.Context, bool) {
	if strings.TrimSpace(reason) == "" {
		return r.Context(), true
	}
	if !isSuperAdmin(r) {
		respondHTTPError(w, r, http.StatusForbidden, "OVERRIDE_NOT_PERMITTED",
			"Only a super-admin can override the separate-person rule.")
		return nil, false
	}
	ctx, err := onboardingUC.WithSoloOverride(r.Context(), reason)
	if err != nil {
		respondHTTPError(w, r, http.StatusUnprocessableEntity, "VALIDATION_ERROR", err.Error())
		return nil, false
	}
	h.logger.WarnContext(ctx, "super-admin override of the separate-person rule",
		slog.String("actor", ActorFromContext(r.Context())), slog.String("path", r.URL.Path))
	return ctx, true
}

func (h *HTTPHandler) writeOnboardingError(w http.ResponseWriter, r *http.Request, op string, err error) {
	switch {
	case errors.Is(err, domonb.ErrCredentialsDisabled):
		respondHTTPError(w, r, http.StatusServiceUnavailable, "ONBOARDING_NOT_CONFIGURED", err.Error())
	case errors.Is(err, onboardingUC.ErrConnectorNotFound),
		errors.Is(err, domonb.ErrCredentialNotFound),
		errors.Is(err, domonb.ErrActivationNotFound):
		respondHTTPError(w, r, http.StatusNotFound, "NOT_FOUND", err.Error())
	case errors.Is(err, domonb.ErrRoleAlreadyDecided),
		errors.Is(err, domonb.ErrApproverAlreadySigned),
		errors.Is(err, domonb.ErrActivationAlreadyOpen),
		errors.Is(err, onboardingUC.ErrQualificationRecorder),
		errors.Is(err, onboardingUC.ErrQualificationAfterApproval),
		errors.Is(err, onboardingUC.ErrTopologyLocked),
		errors.Is(err, onboardingUC.ErrTopologyUnderApproval),
		errors.Is(err, onboardingUC.ErrUATNotFromLive):
		respondHTTPError(w, r, http.StatusConflict, "GOVERNANCE_CONFLICT", err.Error())
	case errors.Is(err, onboardingUC.ErrNoTestSubscribers), errors.Is(err, onboardingUC.ErrQualificationEvidence),
		errors.Is(err, onboardingUC.ErrWithdrawReason):
		respondHTTPError(w, r, http.StatusUnprocessableEntity, "VALIDATION_ERROR", err.Error())
	case errors.Is(err, domonb.ErrMakerCannotCheck):
		// 409 rather than 403: the caller may well be authorised in general — this
		// specific request needs a different person.
		respondHTTPError(w, r, http.StatusConflict, "MAKER_CANNOT_CHECK", err.Error())
	case errors.Is(err, domonb.ErrQualificationNeeded),
		errors.Is(err, domonb.ErrApprovalsIncomplete),
		errors.Is(err, domonb.ErrAlreadyActivated):
		respondHTTPError(w, r, http.StatusConflict, "ACTIVATION_NOT_READY", err.Error())
	case errors.Is(err, onboardingUC.ErrTopologyUnchanged),
		errors.Is(err, domconn.ErrInvalidTenancyMode),
		errors.Is(err, domconn.ErrInvalidRevenuePresent),
		errors.Is(err, domconn.ErrInvalidCredentialScope),
		errors.Is(err, domconn.ErrInvalidProcessingRole),
		errors.Is(err, domconn.ErrInvalidPayeeRole),
		errors.Is(err, domconn.ErrPooledTenantReceipts),
		errors.Is(err, domconn.ErrTopologyTooLong):
		respondHTTPError(w, r, http.StatusUnprocessableEntity, "VALIDATION_ERROR", err.Error())
	case errors.Is(err, onboardingUC.ErrTopologyIncomplete),
		errors.Is(err, onboardingUC.ErrRevenueUnderReview),
		errors.Is(err, onboardingUC.ErrNoCredential),
		errors.Is(err, domonb.ErrInvalidEnvironment),
		errors.Is(err, domonb.ErrInvalidApprovalRole),
		errors.Is(err, onboardingUC.ErrInvalidCredentialMaterial):
		respondHTTPError(w, r, http.StatusUnprocessableEntity, "VALIDATION_ERROR", err.Error())
	case errors.Is(err, onboardingUC.ErrInvalidDecision):
		respondHTTPError(w, r, http.StatusBadRequest, "VALIDATION_ERROR", err.Error())
	default:
		// The server's fault, not the caller's: logged in full (without the
		// request body, which may carry a secret), answered without internals.
		h.logger.ErrorContext(r.Context(), op+" failed", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "the request could not be completed; it has been logged")
	}
}

// DeclareCommercialDetails godoc
// PATCH /v1/connectors/{id}/commercial-details
//
// Sets the ED-2026-08 §4.1 commercial details of a connector that is not live.
// An absent or blank field keeps its value.
func (h *HTTPHandler) DeclareCommercialDetails(w http.ResponseWriter, r *http.Request) {
	if !h.onboardingReady(w, r) {
		return
	}
	var req onboardingUC.Topology
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Request body is not valid JSON.")
		return
	}
	c, err := h.onboardingUsecase.DeclareTopology(r.Context(), r.PathValue("id"), req, ActorFromContext(r.Context()))
	if err != nil {
		h.writeOnboardingError(w, r, "DeclareCommercialDetails", err)
		return
	}
	respond(w, http.StatusOK, mapper.MapToConnectorResponse(c))
}
