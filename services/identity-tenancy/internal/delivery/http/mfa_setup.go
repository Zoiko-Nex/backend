package http

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"time"

	"zoikonex/identity-tenancy/internal/domain/mfa"
	"zoikonex/identity-tenancy/internal/domain/user"
)

// Setting up a second factor on the sign-in page, for a person whose tenant
// requires one and who has none. No session exists until a code is confirmed.

type mfaSetupRequest struct {
	StepUpToken       string `json:"step_up_token"`
	Code              string `json:"code"`
	DeviceFingerprint string `json:"device_fingerprint"`
}

// startMFASetup answers a correct password with a setup token, not a session.
func (h *HTTPHandler) startMFASetup(w http.ResponseWriter, r *http.Request, u *user.User) {
	token, err := h.mfaUC.CreateSetupChallenge(r.Context(), u.ID, u.TenantID)
	if err != nil {
		h.logger.Error("failed to start second-factor setup at sign-in", slog.String("user_id", u.ID), slog.String("error", err.Error()))
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not start setting up your second factor.")
		return
	}
	h.respondJSON(w, http.StatusForbidden, map[string]any{
		"code":          "MFA_ENROLMENT_REQUIRED",
		"message":       "Your company requires an authenticator app. Set it up to finish signing in.",
		"step_up_token": token,
		"expires_in":    int(mfa.SetupTTL.Seconds()),
		"details":       map[string]any{},
		"retryable":     false,
	})
}

// setupPerson reads the request and finds whose sign-in it finishes. It answers
// the request itself and returns nil when they may not go on.
func (h *HTTPHandler) setupPerson(w http.ResponseWriter, r *http.Request) (*mfaSetupRequest, *user.User) {
	var req mfaSetupRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.respondError(w, http.StatusBadRequest, "INVALID_REQUEST", "Failed to parse json request payload.")
		return nil, nil
	}
	if req.StepUpToken == "" {
		h.respondError(w, http.StatusBadRequest, "BAD_REQUEST", "step_up_token is required.")
		return nil, nil
	}
	id, err := h.mfaUC.SetupIdentity(r.Context(), req.StepUpToken)
	if err != nil {
		h.setupRefused(w, "", err)
		return nil, nil
	}
	return &req, h.canStillSignIn(w, r, id)
}

func (h *HTTPHandler) setupRefused(w http.ResponseWriter, userID string, err error) {
	status, code, msg := mfaErrorStatus(err)
	if status == http.StatusInternalServerError {
		h.logger.Error("second-factor setup at sign-in failed", slog.String("user_id", userID), slog.String("error", err.Error()))
	}
	h.respondError(w, status, code, msg)
}

// BeginSignInMFASetup returns the secret for the authenticator app.
func (h *HTTPHandler) BeginSignInMFASetup(w http.ResponseWriter, r *http.Request) {
	req, u := h.setupPerson(w, r)
	if u == nil {
		return
	}
	enrolment, err := h.mfaUC.BeginSetup(r.Context(), req.StepUpToken, h.mfaIssuer(), u.Email)
	if err != nil {
		h.setupRefused(w, u.ID, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	h.respondJSON(w, http.StatusOK, enrolment)
}

// ConfirmSignInMFASetup turns the second factor on with a code from the app and
// signs the person in. The recovery codes are in this answer only.
func (h *HTTPHandler) ConfirmSignInMFASetup(w http.ResponseWriter, r *http.Request) {
	startedAt := time.Now()
	req, u := h.setupPerson(w, r)
	if u == nil {
		return
	}
	if req.Code == "" {
		h.respondError(w, http.StatusBadRequest, "BAD_REQUEST", "code is required.")
		return
	}
	codes, err := h.mfaUC.ConfirmSetup(r.Context(), req.StepUpToken, req.Code)
	if err != nil {
		h.setupRefused(w, u.ID, err)
		return
	}
	tokens, err := h.issueSession(r.Context(), u, req.DeviceFingerprint, startedAt)
	if err != nil {
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}
	tokens["recovery_codes"] = codes
	tokens["message"] = saveRecoveryCodes
	w.Header().Set("Cache-Control", "no-store")
	h.respondJSON(w, http.StatusOK, tokens)
}
