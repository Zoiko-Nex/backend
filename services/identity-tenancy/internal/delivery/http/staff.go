package http

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/zoiko/zoikonex/packages/platform/stepup"

	"zoikonex/identity-tenancy/internal/domain/mfa"
	"zoikonex/identity-tenancy/internal/domain/user"
	"zoikonex/identity-tenancy/internal/repository/postgres"
	staffUC "zoikonex/identity-tenancy/internal/usecase/staff"
)

// SetStaff turns on suspending and restoring staff.
func (h *HTTPHandler) SetStaff(uc *staffUC.Usecase) { h.staff = uc }

// accountBlockedReason is why a person whose password was right still may not
// sign in, or "". Like the tenant check, it is only told after the password.
func accountBlockedReason(u *user.User) string {
	switch u.Status {
	case user.UserStateActive:
		return ""
	case user.UserStateSuspended:
		return "This account is suspended. Ask an administrator to restore it."
	default:
		return "This account is not active."
	}
}

// refuseInactive stops an access token issued before its owner was suspended.
// It answers 401, so a console tries to refresh and is signed out.
func (h *HTTPHandler) refuseInactive(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c := GetClaims(r.Context()); c != nil && c.IdentityType == "Human" && isUUID(c.Sub) {
			who, err := h.userRepo.GetByID(r.Context(), c.Sub)
			if err != nil {
				h.logger.Error("account status check failed", slog.String("user_id", c.Sub), slog.String("error", err.Error()))
				h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Account status check failed.")
				return
			}
			if who != nil {
				if reason := accountBlockedReason(who); reason != "" {
					h.respondError(w, http.StatusUnauthorized, "ACCOUNT_NOT_ACTIVE", reason)
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

// SuspendStaff answers POST /v1/users/{id}/suspend.
func (h *HTTPHandler) SuspendStaff(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Reason string `json:"reason"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<13)).Decode(&req); err != nil {
		h.respondError(w, http.StatusBadRequest, "INVALID_REQUEST", "Failed to parse json request payload.")
		return
	}
	h.changeStaff(w, r, func(ctx context.Context, by staffUC.Actor, tenantID, id string) (*user.User, error) {
		return h.staff.Suspend(ctx, by, tenantID, id, req.Reason)
	})
}

// RestoreStaff answers POST /v1/users/{id}/restore.
func (h *HTTPHandler) RestoreStaff(w http.ResponseWriter, r *http.Request) {
	h.changeStaff(w, r, func(ctx context.Context, by staffUC.Actor, tenantID, id string) (*user.User, error) {
		return h.staff.Restore(ctx, by, tenantID, id)
	})
}

// TurnOffStaffMFA answers POST /v1/users/{id}/mfa/disable. The administrator
// confirms with their own second factor first.
func (h *HTTPHandler) TurnOffStaffMFA(w http.ResponseWriter, r *http.Request) {
	c, err := h.jwtManager.VerifyToken(r.Header.Get(stepup.Header))
	me := GetClaims(r.Context())
	if err != nil || me == nil || me.Sub == "" || c.Aud != stepup.Audience(stepup.StaffSecondFactor) || c.StepUpSub != me.Sub {
		h.respondError(w, http.StatusForbidden, "STEP_UP_REQUIRED",
			"Confirm with your own authenticator app first: POST /v1/me/step-up, purpose "+stepup.StaffSecondFactor+", then send its token in "+stepup.Header+".")
		return
	}
	h.changeStaff(w, r, func(ctx context.Context, by staffUC.Actor, tenantID, id string) (*user.User, error) {
		return h.staff.TurnOffSecondFactor(ctx, by, tenantID, id)
	})
}

func (h *HTTPHandler) changeStaff(w http.ResponseWriter, r *http.Request, do func(context.Context, staffUC.Actor, string, string) (*user.User, error)) {
	id, me := r.PathValue("id"), GetClaims(r.Context())
	if !isUUID(id) {
		h.respondError(w, http.StatusBadRequest, "BAD_REQUEST", "The user id must be a UUID.")
		return
	}
	if me == nil || me.Sub == "" || me.IdentityType != "Human" {
		h.respondError(w, http.StatusForbidden, "PERSON_REQUIRED", "Only a signed-in person can do this.")
		return
	}
	who, err := do(r.Context(), staffUC.Actor{ID: me.Sub, Admin: hasAdminRole(me.Roles)}, GetTenantID(r.Context()), id)
	switch {
	case err == nil:
		h.respondJSON(w, http.StatusOK, map[string]any{"user_id": who.ID, "status": who.Status})
	case errors.Is(err, staffUC.ErrNotFound):
		h.respondError(w, http.StatusNotFound, "NOT_FOUND", err.Error())
	case errors.Is(err, staffUC.ErrReason):
		h.respondError(w, http.StatusBadRequest, "REASON_REQUIRED", err.Error())
	case errors.Is(err, staffUC.ErrSelf):
		h.respondError(w, http.StatusForbidden, "OWN_ACCOUNT", err.Error())
	case errors.Is(err, staffUC.ErrAdministrator):
		h.respondError(w, http.StatusForbidden, "ADMINISTRATOR_REQUIRED", err.Error())
	case errors.Is(err, staffUC.ErrFactorRequired):
		h.respondError(w, http.StatusConflict, "MFA_REQUIRED_BY_TENANT", err.Error())
	case errors.Is(err, user.ErrInvalidUserState), errors.Is(err, postgres.ErrConcurrencyConflict):
		h.respondError(w, http.StatusConflict, "ACCOUNT_STATUS_CHANGED", "This account is not in the right state for that. Reload the list and try again.")
	case errors.Is(err, mfa.ErrNotEnrolled), errors.Is(err, mfa.ErrNoCredential):
		h.respondError(w, http.StatusConflict, "MFA_NOT_ENROLLED", "This person has no second factor to turn off.")
	default:
		h.logger.Error("staff account change failed", slog.String("user_id", id), slog.String("error", err.Error()))
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not change the account.")
	}
}
