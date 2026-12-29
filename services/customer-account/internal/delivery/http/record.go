package http

import (
	"errors"
	"net/http"

	"github.com/zoiko/zoikonex/packages/platform/authz"

	"zoikonex/customer-account/internal/domain/record"
	contactUC "zoikonex/customer-account/internal/usecase/contact"
)

// Customer page permissions. The page opens after an identity check; whoever
// has the second one may open it without, giving a reason. Tenant admins have both.
const (
	ScopeRecordRead     = "customer:record:read"
	ScopeRecordNoCheck  = "customer:record:without-check"
	scopeSeesFraudCases = "fraud:read"
)

// SetIdentity turns on the customer page.
func (h *HTTPHandler) SetIdentity(i *contactUC.Identity) { h.identity = i }

func (h *HTTPHandler) recordRoutes(handle func(pattern string, next http.Handler)) {
	allowed := func(r *http.Request, action string) bool {
		c := GetClaims(r.Context())
		return c != nil && authz.Allows(c.Roles, action)
	}
	page := func(fn func(r *http.Request, who contactUC.Who, in recordInput) error) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if h.identity == nil {
				h.respondError(w, http.StatusServiceUnavailable, "NOT_CONFIGURED", "The customer page is not set up.")
				return
			}
			var in recordInput
			if r.Method == http.MethodPost && r.ContentLength != 0 && !decodeBody(w, r, &in) {
				h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", "The body is not valid JSON.")
				return
			}
			by := who(r)
			if by.Actor == "" {
				h.respondError(w, http.StatusForbidden, "FORBIDDEN", "The request must name who makes it.")
				return
			}
			if fn != nil {
				if err := fn(r, by, in); err != nil {
					h.recordError(w, err)
					return
				}
			}
			p, err := h.identity.Page(r.Context(), by, allowed(r, scopeSeesFraudCases))
			if err != nil {
				h.recordError(w, err)
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			h.respondJSON(w, http.StatusOK, p)
		})
	}
	const at = " /v1/customers/{id}/record"
	handle("GET"+at, page(nil))
	handle("POST"+at+"/send-code", page(func(r *http.Request, by contactUC.Who, _ recordInput) error {
		return h.identity.SendCheckCode(r.Context(), by)
	}))
	handle("POST"+at+"/confirm-code", page(func(r *http.Request, by contactUC.Who, in recordInput) error {
		return h.identity.ConfirmCode(r.Context(), by, in.Code)
	}))
	handle("POST"+at+"/confirm-pin", page(func(r *http.Request, by contactUC.Who, in recordInput) error {
		return h.identity.ConfirmPIN(r.Context(), by, in.PIN)
	}))
	handle("POST"+at+"/open-without-check", page(func(r *http.Request, by contactUC.Who, in recordInput) error {
		return h.identity.OpenWithout(r.Context(), by, allowed(r, ScopeRecordNoCheck), in.Reason)
	}))
	handle("POST"+at+"/close", page(func(r *http.Request, by contactUC.Who, _ recordInput) error {
		return h.identity.Close(r.Context(), by)
	}))
}

type recordInput struct {
	Code   string `json:"code"`
	PIN    string `json:"pin"`
	Reason string `json:"reason"`
}

func (h *HTTPHandler) recordError(w http.ResponseWriter, err error) {
	for _, m := range []struct {
		err    error
		status int
		code   string
	}{
		{record.ErrInvalid, http.StatusBadRequest, "INVALID_INPUT"},
		{record.ErrNotAllowed, http.StatusForbidden, "FORBIDDEN"},
		{record.ErrWrong, http.StatusUnprocessableEntity, "WRONG_ANSWER"},
		{record.ErrLocked, http.StatusTooManyRequests, "TOO_MANY_WRONG"},
		{record.ErrNoEmail, http.StatusConflict, "NO_EMAIL"},
		{record.ErrNewEmail, http.StatusConflict, "NEW_EMAIL"},
		{record.ErrOwnEmail, http.StatusConflict, "OWN_EMAIL"},
		{record.ErrNoPIN, http.StatusConflict, "NO_PIN"},
	} {
		if errors.Is(err, m.err) {
			h.respondError(w, m.status, m.code, err.Error())
			return
		}
	}
	if errors.Is(err, record.ErrUnavailable) {
		h.logger.Error("identity check", "error", err.Error())
		h.respondError(w, http.StatusServiceUnavailable, "CHECK_UNAVAILABLE", record.ErrUnavailable.Error())
		return
	}
	h.contactError(w, err)
}
