package http

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"time"

	"github.com/zoiko/zoikonex/packages/platform/stepup"
)

// StepUp answers POST /v1/me/step-up: the caller's own code for a short-lived
// token that confirms one kind of action.
func (h *HTTPHandler) StepUp(w http.ResponseWriter, r *http.Request) {
	claims := GetClaims(r.Context())
	if claims == nil || claims.Sub == "" || claims.IdentityType != "Human" {
		h.respondError(w, http.StatusForbidden, "PERSON_REQUIRED", "Only a signed-in person can confirm an action.")
		return
	}
	var req struct {
		Code    string `json:"code"`
		Purpose string `json:"purpose"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<12)).Decode(&req); err != nil || req.Code == "" || !stepup.Known(req.Purpose) {
		h.respondError(w, http.StatusBadRequest, "BAD_REQUEST", "code and a known purpose are required.")
		return
	}
	if err := h.mfaUC.StepUp(r.Context(), claims.Sub, claims.TenantID, req.Purpose, req.Code); err != nil {
		status, code, msg := mfaErrorStatus(err)
		if status == http.StatusInternalServerError {
			h.logger.Error("step-up failed", slog.String("user_id", claims.Sub), slog.String("error", err.Error()))
		}
		if status == http.StatusUnauthorized {
			status = http.StatusForbidden // the session is still good
		}
		h.respondError(w, status, code, msg)
		return
	}
	now := time.Now()
	token, err := h.jwtManager.SignToken(JWTClaims{Iss: "https://identity.zoikonex.com", Aud: stepup.Audience(req.Purpose),
		StepUpSub: claims.Sub, Iat: now.Unix(), Nbf: now.Unix(), Exp: now.Add(stepup.TTL).Unix()})
	if err != nil {
		h.logger.Error("step-up token", slog.String("error", err.Error()))
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not confirm.")
		return
	}
	h.respondJSON(w, http.StatusOK, map[string]any{"step_up_token": token, "expires_in": int(stepup.TTL.Seconds())})
}
