package http

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"

	"github.com/google/uuid"

	dom "zoikonex/integration-ecosystem/internal/domain/oncall"
	oncallUC "zoikonex/integration-ecosystem/internal/usecase/oncall"
)

// SetOnCall wires the on-call rota (closure item 32).
func (h *HTTPHandler) SetOnCall(uc *oncallUC.Service) { h.oncall = uc }

// onCallRoutes registers the rota. Reading needs its own scope because the
// answer has staff phone numbers and emails.
func onCallRoutes(mux *http.ServeMux, scoped func(string, http.HandlerFunc) http.Handler, h *HTTPHandler) {
	const read, write = "integration:oncall:read", "integration:oncall:write"
	mux.Handle("GET /v1/oncall", scoped(read, h.GetOnCall))
	mux.Handle("PUT /v1/oncall/settings", scoped(write, h.PutOnCallSettings))
	mux.Handle("POST /v1/oncall/contacts", scoped(write, h.AddOnCallContact))
	mux.Handle("PUT /v1/oncall/contacts/{id}", scoped(write, h.ChangeOnCallContact))
	mux.Handle("DELETE /v1/oncall/contacts/{id}", scoped(write, h.RemoveOnCallContact))
	mux.Handle("POST /v1/oncall/contacts/{id}/code", scoped(write, h.SendOnCallCode))
	mux.Handle("POST /v1/oncall/contacts/{id}/confirm", scoped(write, h.ConfirmOnCallContact))
	mux.Handle("POST /v1/oncall/shifts", scoped(write, h.AddOnCallShifts))
	mux.Handle("DELETE /v1/oncall/shifts/{id}", scoped(write, h.EndOnCallShift))
	mux.HandleFunc("GET /v1/incidents/{id}/page", h.GetIncidentPage)
}

// onCallDone answers 204, or the error in words staff can act on.
func (h *HTTPHandler) onCallDone(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, dom.ErrInvalid):
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", err.Error())
	case errors.Is(err, dom.ErrCode):
		respondHTTPError(w, r, http.StatusBadRequest, "CODE_NOT_ACCEPTED", err.Error())
	case errors.Is(err, dom.ErrNotFound):
		respondHTTPError(w, r, http.StatusNotFound, "NOT_FOUND", err.Error())
	case errors.Is(err, dom.ErrConflict):
		respondHTTPError(w, r, http.StatusConflict, "VERSION_CONFLICT", err.Error())
	case errors.Is(err, dom.ErrOverlap):
		respondHTTPError(w, r, http.StatusConflict, "SHIFT_OVERLAP", err.Error())
	case errors.Is(err, dom.ErrInUse):
		respondHTTPError(w, r, http.StatusConflict, "CONTACT_IN_USE", err.Error())
	case errors.Is(err, dom.ErrUnconfirmed):
		respondHTTPError(w, r, http.StatusConflict, "CONTACT_NOT_CONFIRMED", err.Error())
	case errors.Is(err, dom.ErrNotReady):
		respondHTTPError(w, r, http.StatusConflict, "ONCALL_NOT_READY", err.Error())
	case errors.Is(err, dom.ErrTooSoon):
		respondHTTPError(w, r, http.StatusTooManyRequests, "CODE_TOO_SOON", err.Error())
	case errors.Is(err, dom.ErrChannelOff):
		respondHTTPError(w, r, http.StatusServiceUnavailable, "CHANNEL_UNAVAILABLE", err.Error())
	default:
		h.logger.ErrorContext(r.Context(), "on-call request failed", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "The on-call request failed.")
	}
}

// onCallInput checks the path id, when there is one, and reads the body into v.
func onCallInput(w http.ResponseWriter, r *http.Request, v any) bool {
	if id := r.PathValue("id"); id != "" {
		if _, err := uuid.Parse(id); err != nil {
			respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "the id must be a UUID")
			return false
		}
	}
	if v == nil {
		return true
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(v); err != nil {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Request body is not valid JSON.")
		return false
	}
	return true
}

// GetOnCall godoc
// GET /v1/oncall
func (h *HTTPHandler) GetOnCall(w http.ResponseWriter, r *http.Request) {
	v, err := h.oncall.View(r.Context(), GetTenantID(r.Context()))
	if err != nil {
		h.onCallDone(w, r, err)
		return
	}
	respond(w, http.StatusOK, v)
}

// PutOnCallSettings godoc
// PUT /v1/oncall/settings
func (h *HTTPHandler) PutOnCallSettings(w http.ResponseWriter, r *http.Request) {
	var s dom.Settings
	if !onCallInput(w, r, &s) {
		return
	}
	if s.RecoveryContactID != "" {
		if _, err := uuid.Parse(s.RecoveryContactID); err != nil {
			respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "recovery_contact_id must be a UUID")
			return
		}
	}
	h.onCallDone(w, r, h.oncall.PutSettings(r.Context(), GetTenantID(r.Context()), s, ActorFromContext(r.Context())))
}

// AddOnCallContact godoc
// POST /v1/oncall/contacts
func (h *HTTPHandler) AddOnCallContact(w http.ResponseWriter, r *http.Request) {
	var c dom.Contact
	if !onCallInput(w, r, &c) {
		return
	}
	id, err := h.oncall.AddContact(r.Context(), GetTenantID(r.Context()), c, ActorFromContext(r.Context()))
	if err != nil {
		h.onCallDone(w, r, err)
		return
	}
	respond(w, http.StatusCreated, map[string]string{"contact_id": id})
}

// ChangeOnCallContact godoc
// PUT /v1/oncall/contacts/{id}
func (h *HTTPHandler) ChangeOnCallContact(w http.ResponseWriter, r *http.Request) {
	var c dom.Contact
	if !onCallInput(w, r, &c) {
		return
	}
	c.ContactID = r.PathValue("id")
	h.onCallDone(w, r, h.oncall.ChangeContact(r.Context(), GetTenantID(r.Context()), c, ActorFromContext(r.Context())))
}

// RemoveOnCallContact godoc
// DELETE /v1/oncall/contacts/{id}
func (h *HTTPHandler) RemoveOnCallContact(w http.ResponseWriter, r *http.Request) {
	if !onCallInput(w, r, nil) {
		return
	}
	h.onCallDone(w, r, h.oncall.RemoveContact(r.Context(), GetTenantID(r.Context()), r.PathValue("id"), ActorFromContext(r.Context())))
}

type onCallCode struct {
	Channel string `json:"channel"`
	Code    string `json:"code"`
}

// SendOnCallCode godoc
// POST /v1/oncall/contacts/{id}/code
func (h *HTTPHandler) SendOnCallCode(w http.ResponseWriter, r *http.Request) {
	var in onCallCode
	if !onCallInput(w, r, &in) {
		return
	}
	h.onCallDone(w, r, h.oncall.SendCode(r.Context(), GetTenantID(r.Context()), r.PathValue("id"), in.Channel))
}

// ConfirmOnCallContact godoc
// POST /v1/oncall/contacts/{id}/confirm
func (h *HTTPHandler) ConfirmOnCallContact(w http.ResponseWriter, r *http.Request) {
	var in onCallCode
	if !onCallInput(w, r, &in) {
		return
	}
	h.onCallDone(w, r, h.oncall.Confirm(r.Context(), GetTenantID(r.Context()), r.PathValue("id"), in.Channel, in.Code))
}

// AddOnCallShifts godoc
// POST /v1/oncall/shifts
func (h *HTTPHandler) AddOnCallShifts(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Shifts []dom.Shift `json:"shifts"`
	}
	if !onCallInput(w, r, &in) {
		return
	}
	h.onCallDone(w, r, h.oncall.AddShifts(r.Context(), GetTenantID(r.Context()), in.Shifts, ActorFromContext(r.Context())))
}

// EndOnCallShift godoc
// DELETE /v1/oncall/shifts/{id}
func (h *HTTPHandler) EndOnCallShift(w http.ResponseWriter, r *http.Request) {
	if !onCallInput(w, r, nil) {
		return
	}
	h.onCallDone(w, r, h.oncall.EndShift(r.Context(), GetTenantID(r.Context()), r.PathValue("id"), ActorFromContext(r.Context())))
}

// GetIncidentPage godoc
// GET /v1/incidents/{id}/page: who was told, how, and whether it arrived.
func (h *HTTPHandler) GetIncidentPage(w http.ResponseWriter, r *http.Request) {
	if !onCallInput(w, r, nil) {
		return
	}
	p, err := h.oncall.Page(r.Context(), GetTenantID(r.Context()), r.PathValue("id"))
	if err != nil {
		h.onCallDone(w, r, err)
		return
	}
	respond(w, http.StatusOK, p)
}
