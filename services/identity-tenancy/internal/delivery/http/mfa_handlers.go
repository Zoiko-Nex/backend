package http

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"golang.org/x/crypto/bcrypt"

	"zoikonex/identity-tenancy/internal/domain/mfa"
)

// ─── Second-factor enrolment (self-service) ──────────────────────────────────
//
// Every route here acts on the CALLER's own identity, taken from the JWT
// subject — never from a body or path parameter. A user enrolling or removing
// somebody else's second factor is the whole attack these endpoints would
// otherwise open, and "the console only ever sends your own id" is not a
// control.

// mfaErrorStatus maps a domain error to the status and code the console keys
// on. Anything unrecognised is a 500: silently returning 400 for an unexpected
// failure tells the user to fix their input when the fault is ours.
func mfaErrorStatus(err error) (int, string, string) {
	switch {
	case errors.Is(err, mfa.ErrNoCredential):
		return http.StatusConflict, "NO_CREDENTIAL", mfa.ErrNoCredential.Error()
	case errors.Is(err, mfa.ErrAlreadyEnrolled):
		return http.StatusConflict, "MFA_ALREADY_ENROLLED", mfa.ErrAlreadyEnrolled.Error()
	case errors.Is(err, mfa.ErrNotEnrolled):
		return http.StatusConflict, "MFA_NOT_ENROLLED", mfa.ErrNotEnrolled.Error()
	case errors.Is(err, mfa.ErrNoPendingEnrolment):
		return http.StatusConflict, "MFA_NO_PENDING_ENROLMENT", mfa.ErrNoPendingEnrolment.Error()
	case errors.Is(err, mfa.ErrInvalidCode):
		return http.StatusUnauthorized, "MFA_INVALID_CODE", "That code is not valid. Check your authenticator app and try the current code."
	case errors.Is(err, mfa.ErrTooManyAttempts):
		return http.StatusTooManyRequests, "MFA_TOO_MANY_ATTEMPTS", mfa.ErrTooManyAttempts.Error()
	case errors.Is(err, mfa.ErrChallengeNotFound):
		return http.StatusUnauthorized, "MFA_CHALLENGE_EXPIRED", mfa.ErrChallengeNotFound.Error()
	default:
		return http.StatusInternalServerError, "INTERNAL_ERROR", "Second-factor operation failed."
	}
}

// GetMFAStatus reports the caller's own second-factor state.
func (h *HTTPHandler) GetMFAStatus(w http.ResponseWriter, r *http.Request) {
	claims := GetClaims(r.Context())
	if claims == nil {
		h.respondError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Missing subject credentials.")
		return
	}

	status, err := h.mfaUC.Status(r.Context(), claims.Sub, claims.TenantID)
	if err != nil {
		h.logger.Error("failed to read MFA status", slog.String("user_id", claims.Sub), slog.String("error", err.Error()))
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not read your second-factor status.")
		return
	}
	h.respondJSON(w, http.StatusOK, status)
}

// BeginMFAEnrolment generates a secret and returns the otpauth:// URI the
// console renders as a QR code.
//
// The secret is returned in plaintext here and only here — it has to be, since
// the authenticator app needs it — which is why it is also returned only to
// the account it belongs to, over an authenticated request.
func (h *HTTPHandler) BeginMFAEnrolment(w http.ResponseWriter, r *http.Request) {
	claims := GetClaims(r.Context())
	if claims == nil {
		h.respondError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Missing subject credentials.")
		return
	}

	// The issuer is what shows above the code in the authenticator app, and
	// the account is what distinguishes two entries from the same issuer. Both
	// matter to a user holding codes for a dozen services.
	issuer := h.mfaIssuer()
	account := claims.Email
	if account == "" {
		account = claims.Sub
	}

	enrolment, err := h.mfaUC.BeginEnrolment(r.Context(), claims.Sub, issuer, account)
	if err != nil {
		status, code, msg := mfaErrorStatus(err)
		if status == http.StatusInternalServerError {
			h.logger.Error("failed to begin MFA enrolment", slog.String("user_id", claims.Sub), slog.String("error", err.Error()))
		}
		h.respondError(w, status, code, msg)
		return
	}

	h.respondJSON(w, http.StatusOK, enrolment)
}

func (h *HTTPHandler) mfaIssuer() string {
	if h.orgName == "" {
		return "ZoikoNex"
	}
	return h.orgName
}

type mfaCodeRequest struct {
	Code string `json:"code"`
}

const saveRecoveryCodes = "Save these recovery codes somewhere safe. Each one signs you in once if you lose your phone, and they will not be shown again."

// ConfirmMFAEnrolment proves the pending secret and returns the recovery
// codes. They are shown once: this response is the only time they exist in
// plaintext anywhere.
func (h *HTTPHandler) ConfirmMFAEnrolment(w http.ResponseWriter, r *http.Request) {
	claims := GetClaims(r.Context())
	if claims == nil {
		h.respondError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Missing subject credentials.")
		return
	}

	var req mfaCodeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.respondError(w, http.StatusBadRequest, "INVALID_REQUEST", "Failed to parse json request payload.")
		return
	}
	if req.Code == "" {
		h.respondError(w, http.StatusBadRequest, "BAD_REQUEST", "code is required.")
		return
	}

	codes, err := h.mfaUC.ConfirmEnrolment(r.Context(), claims.Sub, req.Code)
	if err != nil {
		status, code, msg := mfaErrorStatus(err)
		if status == http.StatusInternalServerError {
			h.logger.Error("failed to confirm MFA enrolment", slog.String("user_id", claims.Sub), slog.String("error", err.Error()))
		}
		h.respondError(w, status, code, msg)
		return
	}

	h.respondJSON(w, http.StatusOK, map[string]any{
		"enabled":        true,
		"recovery_codes": codes,
		"message":        saveRecoveryCodes,
	})
}

type mfaDisableRequest struct {
	Password string `json:"password"`
}

// DisableMFA turns the caller's second factor off, and requires their password
// to do it.
//
// The password matters: without it, a stolen or borrowed session could strip
// the second factor silently, which would make MFA protect nothing beyond the
// first login on a stolen laptop.
func (h *HTTPHandler) DisableMFA(w http.ResponseWriter, r *http.Request) {
	claims := GetClaims(r.Context())
	if claims == nil {
		h.respondError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Missing subject credentials.")
		return
	}

	var req mfaDisableRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.respondError(w, http.StatusBadRequest, "INVALID_REQUEST", "Failed to parse json request payload.")
		return
	}
	if req.Password == "" {
		h.respondError(w, http.StatusBadRequest, "BAD_REQUEST", "password is required to turn off two-factor authentication.")
		return
	}

	verifyFn := func(storedHash, rawPassword string) bool {
		return bcrypt.CompareHashAndPassword([]byte(storedHash), []byte(rawPassword)) == nil
	}
	verified, err := h.credUC.VerifyPassword(r.Context(), claims.Sub, req.Password, verifyFn)
	if err != nil {
		h.logger.Error("password check failed while disabling MFA", slog.String("user_id", claims.Sub), slog.String("error", err.Error()))
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Password verification failed.")
		return
	}
	if !verified {
		h.respondError(w, http.StatusUnauthorized, "UNAUTHORIZED", "That password is not correct.")
		return
	}

	// A tenant that requires a second factor does not let its users opt out;
	// otherwise the policy is advisory and the console's toggle is decorative
	// for the second time.
	required, err := h.mfaUC.RequireMFA(r.Context(), claims.TenantID)
	if err != nil {
		h.logger.Error("failed to read tenant MFA policy", slog.String("tenant_id", claims.TenantID), slog.String("error", err.Error()))
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Policy check failed.")
		return
	}
	if required {
		h.respondError(w, http.StatusForbidden, "MFA_REQUIRED_BY_TENANT",
			"Your administrator requires two-factor authentication for this tenant, so it cannot be turned off.")
		return
	}

	if err := h.mfaUC.Disable(r.Context(), claims.Sub); err != nil {
		status, code, msg := mfaErrorStatus(err)
		if status == http.StatusInternalServerError {
			h.logger.Error("failed to disable MFA", slog.String("user_id", claims.Sub), slog.String("error", err.Error()))
		}
		h.respondError(w, status, code, msg)
		return
	}

	h.respondJSON(w, http.StatusOK, map[string]any{"enabled": false})
}

// RegenerateMFARecoveryCodes replaces the caller's unused recovery codes,
// proving possession of the authenticator first.
func (h *HTTPHandler) RegenerateMFARecoveryCodes(w http.ResponseWriter, r *http.Request) {
	claims := GetClaims(r.Context())
	if claims == nil {
		h.respondError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Missing subject credentials.")
		return
	}

	var req mfaCodeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.respondError(w, http.StatusBadRequest, "INVALID_REQUEST", "Failed to parse json request payload.")
		return
	}
	if req.Code == "" {
		h.respondError(w, http.StatusBadRequest, "BAD_REQUEST", "code is required.")
		return
	}

	codes, err := h.mfaUC.RegenerateRecoveryCodes(r.Context(), claims.Sub, req.Code)
	if err != nil {
		status, code, msg := mfaErrorStatus(err)
		if status == http.StatusInternalServerError {
			h.logger.Error("failed to regenerate recovery codes", slog.String("user_id", claims.Sub), slog.String("error", err.Error()))
		}
		h.respondError(w, status, code, msg)
		return
	}

	h.respondJSON(w, http.StatusOK, map[string]any{
		"recovery_codes": codes,
		"message":        "Your previous recovery codes no longer work. Save these ones.",
	})
}

// ─── Tenant-wide policy ──────────────────────────────────────────────────────

type tenantMFAPolicyRequest struct {
	RequireMFA bool `json:"require_mfa"`
}

// GetTenantMFAPolicy reports whether this tenant requires a second factor, and
// how far its users have got with enrolling.
func (h *HTTPHandler) GetTenantMFAPolicy(w http.ResponseWriter, r *http.Request) {
	claims := GetClaims(r.Context())
	if claims == nil {
		h.respondError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Missing subject credentials.")
		return
	}
	tenantID := GetTenantID(r.Context())
	if tenantID == "" {
		tenantID = claims.TenantID
	}

	required, err := h.mfaUC.RequireMFA(r.Context(), tenantID)
	if err != nil {
		h.logger.Error("failed to read tenant MFA policy", slog.String("tenant_id", tenantID), slog.String("error", err.Error()))
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not read the second-factor policy.")
		return
	}

	// Enrolment coverage, so an admin can see what turning the policy on would
	// do before it locks anybody out.
	var total, enrolled int
	if err := h.pool.QueryRow(r.Context(), `
		SELECT
			COUNT(*),
			COUNT(*) FILTER (WHERE a.mfa_secret IS NOT NULL AND a.mfa_enrolled_at IS NOT NULL)
		FROM identity.users u
		LEFT JOIN credential.authenticators a ON a.identity_id = u.id
		WHERE u.tenant_id = $1::uuid
	`, tenantID).Scan(&total, &enrolled); err != nil {
		h.logger.Warn("failed to count MFA enrolment coverage", slog.String("tenant_id", tenantID), slog.String("error", err.Error()))
	}

	h.respondJSON(w, http.StatusOK, map[string]any{
		"tenant_id":      tenantID,
		"require_mfa":    required,
		"users_total":    total,
		"users_enrolled": enrolled,
	})
}

// SetTenantMFAPolicy turns the tenant-wide requirement on or off.
//
// Turning it ON while users are unenrolled is allowed and deliberate: those
// users are told to enrol at their next sign-in rather than being quietly
// exempted. The coverage numbers from GetTenantMFAPolicy are what let an
// admin see that cost in advance.
func (h *HTTPHandler) SetTenantMFAPolicy(w http.ResponseWriter, r *http.Request) {
	claims := GetClaims(r.Context())
	if claims == nil {
		h.respondError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Missing subject credentials.")
		return
	}
	tenantID := GetTenantID(r.Context())
	if tenantID == "" {
		tenantID = claims.TenantID
	}

	var req tenantMFAPolicyRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.respondError(w, http.StatusBadRequest, "INVALID_REQUEST", "Failed to parse json request payload.")
		return
	}

	if err := h.mfaUC.SetRequireMFA(r.Context(), tenantID, req.RequireMFA, claims.Sub); err != nil {
		h.logger.Error("failed to write tenant MFA policy", slog.String("tenant_id", tenantID), slog.String("error", err.Error()))
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not save the second-factor policy.")
		return
	}

	h.respondJSON(w, http.StatusOK, map[string]any{
		"tenant_id":   tenantID,
		"require_mfa": req.RequireMFA,
	})
}
