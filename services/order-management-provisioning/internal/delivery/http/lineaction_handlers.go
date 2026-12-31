package http

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/google/uuid"
	"github.com/zoiko/zoikonex/packages/platform/evidenceclient"

	activationdom "zoikonex/order-management-provisioning/internal/domain/activation"
	dom "zoikonex/order-management-provisioning/internal/domain/lineaction"
	uc "zoikonex/order-management-provisioning/internal/usecase/lineaction"
)

// ScopeLineAction lets customer-account ask for changes to a customer's line.
// It checks the customer's identity and the member of staff first; nobody else
// may ask.
const ScopeLineAction = "platform:order:line-action"

// WithLineActions turns on changes to lines in service.
func (h *HTTPHandler) WithLineActions(u *uc.Usecase) *HTTPHandler {
	h.lineActions = u
	return h
}

// lineAction answers with what fn returns; a missing record is a 404.
func (h *HTTPHandler) lineAction(fn func(r *http.Request, tenant, customer string) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if h.lineActions == nil {
			writeErrorReq(w, r, http.StatusServiceUnavailable, "NOT_CONFIGURED", "Line changes are not set up.")
			return
		}
		customer := r.PathValue("id")
		if uuid.Validate(customer) != nil {
			writeErrorReq(w, r, http.StatusBadRequest, "INVALID_INPUT", "The customer id must be a UUID.")
			return
		}
		out, err := fn(r, GetTenantID(r.Context()), customer)
		if err != nil {
			h.lineActionError(w, r, err)
			return
		}
		respondJSON(w, http.StatusOK, out)
	}
}

// GetLine answers GET /v1/customer-records/{id}/lines/{sim}.
func (h *HTTPHandler) GetLine() http.HandlerFunc {
	return h.lineAction(func(r *http.Request, tenant, customer string) (any, error) {
		if uuid.Validate(r.PathValue("sim")) != nil {
			return nil, dom.ErrNotFound
		}
		return h.lineActions.Line(r.Context(), tenant, customer, r.PathValue("sim"))
	})
}

// GetLineUsage answers GET /v1/customer-records/{id}/lines/{sim}/usage: what the
// carrier counts on the line now.
func (h *HTTPHandler) GetLineUsage() http.HandlerFunc {
	return h.lineAction(func(r *http.Request, tenant, customer string) (any, error) {
		if uuid.Validate(r.PathValue("sim")) != nil {
			return nil, dom.ErrNotFound
		}
		return h.lineActions.Usage(r.Context(), tenant, customer, r.PathValue("sim"))
	})
}

// ShowESIMCode answers POST /v1/customer-records/{id}/lines/{sim}/esim-code.
func (h *HTTPHandler) ShowESIMCode(w http.ResponseWriter, r *http.Request) {
	var in uc.CodeRequest
	if h.lineActions != nil && !decodeJSON(w, r, &in) {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	h.lineAction(func(r *http.Request, tenant, customer string) (any, error) {
		if uuid.Validate(r.PathValue("sim")) != nil {
			return nil, dom.ErrNotFound
		}
		return h.lineActions.ESIMCode(r.Context(), tenant, customer, r.PathValue("sim"), in)
	})(w, r)
}

// ListLineActions answers GET /v1/customer-records/{id}/line-actions.
func (h *HTTPHandler) ListLineActions() http.HandlerFunc {
	return h.lineAction(func(r *http.Request, tenant, customer string) (any, error) {
		list, err := h.lineActions.List(r.Context(), tenant, customer)
		return map[string]any{"line_actions": append([]dom.Action{}, list...)}, err
	})
}

// SubmitLineAction answers POST /v1/customer-records/{id}/line-actions. The
// request_key in the body makes a repeat return the same action.
func (h *HTTPHandler) SubmitLineAction(w http.ResponseWriter, r *http.Request) {
	var in uc.Request
	if h.lineActions != nil && !decodeJSON(w, r, &in) {
		return
	}
	h.lineAction(func(r *http.Request, tenant, customer string) (any, error) {
		in.TenantID, in.CustomerID, in.CorrelationID = tenant, customer, GetCorrelationID(r.Context())
		return h.lineActions.Submit(r.Context(), in)
	})(w, r)
}

// CloseLineAction answers POST /v1/customer-records/{id}/line-actions/{action}/close.
func (h *HTTPHandler) CloseLineAction(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Reason string `json:"reason"`
		Actor  string `json:"actor"`
	}
	if h.lineActions != nil && !decodeJSON(w, r, &in) {
		return
	}
	h.lineAction(func(r *http.Request, tenant, customer string) (any, error) {
		if uuid.Validate(r.PathValue("action")) != nil {
			return nil, dom.ErrNotFound
		}
		return h.lineActions.Close(r.Context(), tenant, customer, r.PathValue("action"), in.Reason, in.Actor)
	})(w, r)
}

func (h *HTTPHandler) lineActionError(w http.ResponseWriter, r *http.Request, err error) {
	for _, m := range []struct {
		err    error
		status int
		code   string
	}{
		{dom.ErrNotFound, http.StatusNotFound, "NOT_FOUND"},
		{dom.ErrInvalid, http.StatusBadRequest, "INVALID_INPUT"},
		{dom.ErrOpenAction, http.StatusConflict, "LINE_ACTION_OPEN"},
		{dom.ErrConflict, http.StatusConflict, "LINE_ACTION_NOT_POSSIBLE"},
		{dom.ErrUnavailable, http.StatusServiceUnavailable, "NOT_CONFIGURED"},
		{dom.ErrNoUsage, http.StatusConflict, "NO_USAGE"},
		{dom.ErrNoESIM, http.StatusConflict, "NO_ESIM"},
		{activationdom.ErrSIMNotAvailable, http.StatusConflict, "SIM_NOT_AVAILABLE"},
		{activationdom.ErrNoSIMAvailable, http.StatusConflict, "NO_SIM_AVAILABLE"},
		{activationdom.ErrPlanMapping, http.StatusUnprocessableEntity, "PLAN_MAPPING_INVALID"},
		{evidenceclient.ErrUnavailable, http.StatusServiceUnavailable, "EVIDENCE_UNAVAILABLE"},
	} {
		if errors.Is(err, m.err) {
			writeErrorReq(w, r, m.status, m.code, err.Error())
			return
		}
	}
	for _, unread := range []error{dom.ErrUsageUnread, dom.ErrCodeUnread} {
		if errors.Is(err, unread) {
			slog.WarnContext(r.Context(), "carrier read for a line", "error", err.Error())
			writeErrorReq(w, r, http.StatusBadGateway, "CARRIER_UNAVAILABLE", unread.Error())
			return
		}
	}
	slog.ErrorContext(r.Context(), "line action", "error", err.Error())
	writeErrorReq(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "The change could not be handled.")
}
