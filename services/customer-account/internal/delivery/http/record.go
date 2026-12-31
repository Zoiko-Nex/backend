package http

import (
	"errors"
	"net/http"

	"github.com/zoiko/zoikonex/packages/platform/authz"

	"zoikonex/customer-account/internal/domain/record"
	contactUC "zoikonex/customer-account/internal/usecase/contact"
)

// Customer page permissions. The page opens after an identity check; whoever
// has the second one may open it without, giving a reason; the third may also
// change lines. Tenant admins have all.
const (
	ScopeRecordRead     = "customer:record:read"
	ScopeRecordNoCheck  = "customer:record:without-check"
	ScopeLineChange     = "customer:line:change"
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
			p.CanChangeLines = allowed(r, ScopeLineChange)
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
	// carrier answers with what the carrier says about one line now.
	carrier := func(changes bool, fn func(ctx context.Context, by contactUC.Who, simID string) (any, error)) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var in record.LineRequest
			switch {
			case h.identity == nil:
				h.recordError(w, record.ErrLineService)
				return
			case changes && !allowed(r, ScopeLineChange):
				h.recordError(w, record.ErrLinesNo)
				return
			case !decodeBody(w, r, &in):
				h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", "The body is not valid JSON.")
				return
			}
			out, err := fn(r.Context(), who(r), in.SIMID)
			if err != nil {
				h.recordError(w, err)
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			h.respondJSON(w, http.StatusOK, out)
		})
	}
	handle("POST"+at+"/line-usage", carrier(false, func(ctx context.Context, by contactUC.Who, simID string) (any, error) {
		return h.identity.LineUsage(ctx, by, simID)
	}))
	handle("POST"+at+"/esim-code", carrier(true, func(ctx context.Context, by contactUC.Who, simID string) (any, error) {
		return h.identity.ESIMCode(ctx, by, simID)
	}))
	change := func(fn func(r *http.Request, by contactUC.Who, in recordInput) error) http.Handler {
		return page(func(r *http.Request, by contactUC.Who, in recordInput) error {
			if !allowed(r, ScopeLineChange) {
				return record.ErrLinesNo
			}
			return fn(r, by, in)
		})
	}
	handle("POST"+at+"/line-actions", change(func(r *http.Request, by contactUC.Who, in recordInput) error {
		in.LineRequest.Reason = in.Reason
		return h.identity.ChangeLine(r.Context(), by, in.LineRequest)
	}))
	handle("POST"+at+"/line-actions/{action}/close", change(func(r *http.Request, by contactUC.Who, in recordInput) error {
		return h.identity.CloseLineAction(r.Context(), by, r.PathValue("action"), in.Reason)
	}))
	handle("POST"+at+"/line-quote", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in record.LineRequest
		switch {
		case h.identity == nil:
			h.recordError(w, record.ErrLineService)
			return
		case !allowed(r, ScopeLineChange):
			h.recordError(w, record.ErrLinesNo)
			return
		case !decodeBody(w, r, &in):
			h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", "The body is not valid JSON.")
			return
		}
		q, err := h.identity.LineQuote(r.Context(), who(r), in.SIMID, in.ProductID, in.PriceRuleID)
		if err != nil {
			h.recordError(w, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		h.respondJSON(w, http.StatusOK, q)
	}))
}

type recordInput struct {
	Code   string `json:"code"`
	PIN    string `json:"pin"`
	Reason string `json:"reason"`
	record.LineRequest
}

func (h *HTTPHandler) recordError(w http.ResponseWriter, err error) {
	for _, m := range []struct {
		err    error
		status int
		code   string
	}{
		{record.ErrInvalid, http.StatusBadRequest, "INVALID_INPUT"},
		{record.ErrLinesNo, http.StatusForbidden, "FORBIDDEN"},
		{record.ErrNotOpen, http.StatusConflict, "CHECK_ENDED"},
		{record.ErrNeedsCustomer, http.StatusConflict, "CUSTOMER_NEEDED"},
		{record.ErrNoLine, http.StatusNotFound, "NO_SUCH_LINE"},
		{record.ErrLineChange, http.StatusConflict, "NOT_POSSIBLE"},
		{record.ErrUsage, http.StatusServiceUnavailable, "USAGE_UNAVAILABLE"},
		{record.ErrCode, http.StatusServiceUnavailable, "CODE_UNAVAILABLE"},
		{record.ErrLineEvidence, http.StatusServiceUnavailable, "EVIDENCE_UNAVAILABLE"},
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
	if errors.Is(err, record.ErrLineService) {
		h.logger.Error("line change", "error", err.Error())
		h.respondError(w, http.StatusServiceUnavailable, "LINES_UNAVAILABLE", record.ErrLineService.Error())
		return
	}
	if errors.Is(err, record.ErrUnavailable) {
		h.logger.Error("identity check", "error", err.Error())
		h.respondError(w, http.StatusServiceUnavailable, "CHECK_UNAVAILABLE", record.ErrUnavailable.Error())
		return
	}
	h.contactError(w, err)
}
