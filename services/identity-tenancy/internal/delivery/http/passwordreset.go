package http

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"zoikonex/identity-tenancy/internal/domain/mfa"
	dom "zoikonex/identity-tenancy/internal/domain/passwordreset"
	"zoikonex/identity-tenancy/internal/domain/user"
	resetUC "zoikonex/identity-tenancy/internal/usecase/passwordreset"
)

// passwordResets is what the handlers need of usecase/passwordreset.
type passwordResets interface {
	Ready() bool
	Request(ctx context.Context, tenantID, email string) bool
	Send(ctx context.Context, who *user.User, kind, actorID string) error
	Check(ctx context.Context, token string) (*resetUC.Link, error)
	Confirm(ctx context.Context, token, password, code string) (*resetUC.Link, error)
}

// SetPasswordResets turns on the emailed password links.
func (h *HTTPHandler) SetPasswordResets(uc *resetUC.Usecase) { h.resets = uc }

func (h *HTTPHandler) respondResetError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, user.ErrPasswordTooShort), errors.Is(err, user.ErrPasswordTooLong):
		h.respondError(w, http.StatusBadRequest, "PASSWORD_REFUSED", err.Error())
	case errors.Is(err, user.ErrPasswordHistoryMatch):
		h.respondError(w, http.StatusConflict, "PASSWORD_USED_BEFORE", "You used this password before. Choose a new one.")
	case errors.Is(err, dom.ErrLinkInvalid):
		h.respondError(w, http.StatusGone, "LINK_INVALID", "This link has expired or was already used. Ask for a new one.")
	case errors.Is(err, dom.ErrCodeNeeded):
		h.respondError(w, http.StatusUnauthorized, "MFA_REQUIRED", "Enter the code from your authenticator app, or a recovery code.")
	case errors.Is(err, dom.ErrTooMany):
		h.respondError(w, http.StatusTooManyRequests, "TOO_MANY_LINKS", "Several links were just sent to this person. The last one still works.")
	case errors.Is(err, dom.ErrNoAccount):
		h.respondError(w, http.StatusConflict, "ACCOUNT_NOT_ACTIVE", "This account is not active, so no link was sent.")
	case errors.Is(err, dom.ErrNotReady):
		h.respondError(w, http.StatusServiceUnavailable, "EMAIL_NOT_SET_UP", "Email is not set up on this server, so no link can be sent.")
	case errors.Is(err, dom.ErrNotSent):
		h.respondError(w, http.StatusBadGateway, "MAIL_DELIVERY_FAILED", "The email could not be delivered. Please try again.")
	case errors.Is(err, mfa.ErrInvalidCode), errors.Is(err, mfa.ErrTooManyAttempts):
		status, code, msg := mfaErrorStatus(err)
		h.respondError(w, status, code, msg)
	default:
		h.logger.Error("password reset failed", slog.String("error", err.Error()))
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not complete the password reset.")
	}
}

func (h *HTTPHandler) decodeReset(w http.ResponseWriter, r *http.Request, into any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<12)).Decode(into); err != nil {
		h.respondError(w, http.StatusBadRequest, "INVALID_REQUEST", "Failed to parse json request payload.")
		return false
	}
	if h.resets == nil {
		h.respondResetError(w, dom.ErrNotReady)
		return false
	}
	return true
}

// RequestPasswordReset answers POST /v1/password-resets. Public. The answer is
// the same whether or not the account exists.
func (h *HTTPHandler) RequestPasswordReset(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email string `json:"email"`
	}
	if !h.decodeReset(w, r, &req) {
		return
	}
	req.Email = strings.TrimSpace(req.Email)
	if req.Email == "" {
		h.respondError(w, http.StatusBadRequest, "BAD_REQUEST", "email is required.")
		return
	}
	if !h.resets.Ready() {
		h.respondResetError(w, dom.ErrNotReady)
		return
	}
	if !h.resets.Request(r.Context(), GetTenantID(r.Context()), req.Email) {
		h.respondError(w, http.StatusTooManyRequests, "BUSY", "Too many requests at the moment. Please try again in a minute.")
		return
	}
	h.respondJSON(w, http.StatusAccepted, map[string]any{"status": "ACCEPTED", "expires_in": int(dom.TTL.Seconds())})
}

// CheckPasswordReset answers POST /v1/password-resets/check: whether a link
// still works. Public: the token is the credential, sent in the body so that it
// is not logged.
func (h *HTTPHandler) CheckPasswordReset(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token string `json:"token"`
	}
	if !h.decodeReset(w, r, &req) {
		return
	}
	link, err := h.resets.Check(r.Context(), req.Token)
	if err != nil {
		h.respondResetError(w, err)
		return
	}
	h.respondJSON(w, http.StatusOK, map[string]any{"email": link.Email, "needs_code": link.NeedsCode, "platform": h.isPlatformTenant(r.Context(), link.TenantID)})
}

// ConfirmPasswordReset answers POST /v1/password-resets/confirm. Public: the
// token is the credential.
func (h *HTTPHandler) ConfirmPasswordReset(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token    string `json:"token"`
		Password string `json:"password"`
		MFACode  string `json:"mfa_code"`
	}
	if !h.decodeReset(w, r, &req) {
		return
	}
	link, err := h.resets.Confirm(r.Context(), req.Token, req.Password, req.MFACode)
	if err != nil {
		h.respondResetError(w, err)
		return
	}
	h.respondJSON(w, http.StatusOK, map[string]any{"status": "PASSWORD_CHANGED", "platform": h.isPlatformTenant(r.Context(), link.TenantID)})
}

// SendPasswordReset answers POST /v1/users/{id}/password-reset: an
// administrator has a link emailed to a person of the tenant. The administrator
// never sees the link.
func (h *HTTPHandler) SendPasswordReset(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !isUUID(id) {
		h.respondError(w, http.StatusBadRequest, "BAD_REQUEST", "The user id must be a UUID.")
		return
	}
	who, err := h.userRepo.GetByID(r.Context(), id)
	if err != nil {
		h.respondResetError(w, err)
		return
	}
	h.sendPasswordLink(w, r, who, GetTenantID(r.Context()), dom.KindReset)
}

// SendTenantCredentials answers POST /v1/tenants/{id}/send-credentials: it
// emails a person of the tenant a link to choose their own password. A password
// in the body is ignored: none is ever emailed.
func (h *HTTPHandler) SendTenantCredentials(w http.ResponseWriter, r *http.Request) {
	tenantID := r.PathValue("id")
	var req struct {
		Email string `json:"email"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<14)).Decode(&req); err != nil || strings.TrimSpace(req.Email) == "" || !isUUID(tenantID) {
		h.respondError(w, http.StatusBadRequest, "BAD_REQUEST", "A tenant id and an email are required.")
		return
	}
	who, err := h.userRepo.GetByEmail(r.Context(), tenantID, strings.TrimSpace(req.Email))
	if err != nil {
		h.respondResetError(w, err)
		return
	}
	h.sendPasswordLink(w, r, who, tenantID, dom.KindSetup)
}

func (h *HTTPHandler) sendPasswordLink(w http.ResponseWriter, r *http.Request, who *user.User, tenantID, kind string) {
	if who == nil || !strings.EqualFold(who.TenantID, tenantID) {
		h.respondError(w, http.StatusNotFound, "NOT_FOUND", "No such user in this tenant.")
		return
	}
	if err := h.emailPasswordLink(r.Context(), who, kind); err != nil {
		h.respondResetError(w, err)
		return
	}
	h.respondJSON(w, http.StatusOK, map[string]any{"status": "SENT", "email": who.Email, "sent_at": time.Now().UTC().Format(time.RFC3339)})
}

// emailPasswordLink sends the link on behalf of the signed-in caller.
func (h *HTTPHandler) emailPasswordLink(ctx context.Context, who *user.User, kind string) error {
	claims := GetClaims(ctx)
	if h.resets == nil {
		return dom.ErrNotReady
	}
	if claims == nil || claims.Sub == "" {
		return errors.New("password link asked for by nobody")
	}
	return h.resets.Send(ctx, who, kind, claims.Sub)
}
