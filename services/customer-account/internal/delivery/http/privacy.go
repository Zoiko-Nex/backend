package http

import (
	"errors"
	"net/http"

	"github.com/zoiko/zoikonex/packages/platform/authz"

	dom "zoikonex/customer-account/internal/domain/privacy"
	privacyUC "zoikonex/customer-account/internal/usecase/privacy"
)

// Privacy permissions: the first works on requests and makes the copy; the
// second erases, and places and lifts legal holds.
const (
	ScopePrivacyManage  = "customer:privacy:manage"
	ScopePrivacyApprove = "customer:privacy:approve"
)

// SetPrivacy turns on the privacy request routes.
func (h *HTTPHandler) SetPrivacy(uc *privacyUC.Usecase) { h.privacy = uc }

func privacyWho(r *http.Request) privacyUC.Who {
	c := GetClaims(r.Context())
	return privacyUC.Who{TenantID: GetTenantID(r.Context()), Actor: actorOf(r.Context()), SuperAdmin: superAdmin(r.Context()),
		MayApprove: c != nil && authz.Allows(c.Roles, ScopePrivacyApprove)}
}

type privacyInput struct {
	Kind         string `json:"kind"`
	ReceivedOn   string `json:"received_on"`
	Status       string `json:"status"`
	Refusal      string `json:"refusal"`
	Note         string `json:"note"`
	SecondPerson *bool  `json:"second_person_required"`
}

func (h *HTTPHandler) privacyRoutes(handle func(pattern, scope string, next http.Handler)) {
	route := func(status int, fn func(r *http.Request, who privacyUC.Who, in privacyInput) (any, error)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			var in privacyInput
			who := privacyWho(r)
			switch {
			case h.privacy == nil:
				h.respondError(w, http.StatusServiceUnavailable, "NOT_CONFIGURED", "Privacy requests are not set up.")
				return
			case who.Actor == "" || r.Method != http.MethodGet && GetClaims(r.Context()).IdentityType == "Machine":
				h.respondError(w, http.StatusForbidden, "PERSON_REQUIRED", "Only a signed-in person may do this.")
				return
			case r.Method != http.MethodGet && r.ContentLength != 0 && !decodeBody(w, r, &in):
				h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", "The body is not valid JSON.")
				return
			}
			out, err := fn(r, who, in)
			if err != nil {
				h.privacyError(w, err)
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			h.respondJSON(w, status, out)
		}
	}
	// view answers how the customer's requests stand after the step.
	view := func(status int, fn func(r *http.Request, who privacyUC.Who, in privacyInput) error) http.HandlerFunc {
		return route(status, func(r *http.Request, who privacyUC.Who, in privacyInput) (any, error) {
			if err := fn(r, who, in); err != nil {
				return nil, err
			}
			return h.privacy.View(r.Context(), who, r.PathValue("id"))
		})
	}
	const of = "/v1/customers/{id}/privacy-requests"
	handle("GET /v1/privacy-requests", ScopePrivacyManage, route(http.StatusOK, func(r *http.Request, who privacyUC.Who, _ privacyInput) (any, error) {
		list, err := h.privacy.Waiting(r.Context(), who)
		return map[string]any{"requests": list}, err
	}))
	handle("GET "+of, ScopePrivacyManage, view(http.StatusOK, func(*http.Request, privacyUC.Who, privacyInput) error { return nil }))
	handle("POST "+of, ScopePrivacyManage, view(http.StatusCreated, func(r *http.Request, who privacyUC.Who, in privacyInput) error {
		_, err := h.privacy.Open(r.Context(), who, r.PathValue("id"), in.Kind, in.ReceivedOn)
		return err
	}))
	handle("POST "+of+"/{request}/verify", ScopePrivacyManage, view(http.StatusOK, func(r *http.Request, who privacyUC.Who, _ privacyInput) error {
		return h.privacy.Verify(r.Context(), who, r.PathValue("id"), r.PathValue("request"))
	}))
	handle("POST "+of+"/{request}/copy", ScopePrivacyManage, route(http.StatusOK, func(r *http.Request, who privacyUC.Who, _ privacyInput) (any, error) {
		return h.privacy.Export(r.Context(), who, r.PathValue("id"), r.PathValue("request"))
	}))
	handle("POST "+of+"/{request}/close", ScopePrivacyManage, view(http.StatusOK, func(r *http.Request, who privacyUC.Who, in privacyInput) error {
		return h.privacy.Close(r.Context(), who, r.PathValue("id"), r.PathValue("request"), in.Status, in.Refusal, in.Note)
	}))
	handle("POST "+of+"/{request}/erase", ScopePrivacyApprove, view(http.StatusOK, func(r *http.Request, who privacyUC.Who, _ privacyInput) error {
		return h.privacy.Erase(r.Context(), who, r.PathValue("id"), r.PathValue("request"))
	}))
	handle("POST /v1/customers/{id}/legal-holds", ScopePrivacyApprove, view(http.StatusCreated, func(r *http.Request, who privacyUC.Who, in privacyInput) error {
		return h.privacy.Hold(r.Context(), who, r.PathValue("id"), in.Note)
	}))
	handle("POST /v1/customers/{id}/legal-holds/{hold}/lift", ScopePrivacyApprove, view(http.StatusOK, func(r *http.Request, who privacyUC.Who, in privacyInput) error {
		return h.privacy.Lift(r.Context(), who, r.PathValue("id"), r.PathValue("hold"), in.Note)
	}))
	handle("PUT /v1/privacy-settings", ScopePrivacyApprove, route(http.StatusOK, func(r *http.Request, who privacyUC.Who, in privacyInput) (any, error) {
		if in.SecondPerson == nil {
			return nil, dom.ErrInvalid
		}
		return map[string]bool{"second_person_required": *in.SecondPerson}, h.privacy.SetSecondPerson(r.Context(), who, *in.SecondPerson)
	}))
}

func (h *HTTPHandler) privacyError(w http.ResponseWriter, err error) {
	for _, m := range []struct {
		err    error
		status int
		code   string
	}{
		{dom.ErrInvalid, http.StatusBadRequest, "INVALID_INPUT"},
		{dom.ErrNotFound, http.StatusNotFound, "NOT_FOUND"},
		{dom.ErrExists, http.StatusConflict, "ALREADY_OPEN"},
		{dom.ErrHoldExists, http.StatusConflict, "ALREADY_OPEN"},
		{dom.ErrState, http.StatusConflict, "CONFLICT"},
		{dom.ErrNotVerified, http.StatusConflict, "NOT_VERIFIED"},
		{dom.ErrHold, http.StatusConflict, "LEGAL_HOLD"},
		{dom.ErrLinesOn, http.StatusConflict, "LINES_ON"},
		{dom.ErrOwes, http.StatusConflict, "BILL_NOT_PAID"},
		{dom.ErrTooMany, http.StatusConflict, "TOO_MANY"},
		{dom.ErrNoCopy, http.StatusConflict, "NO_COPY"},
		{dom.ErrIncomplete, http.StatusConflict, "COPY_INCOMPLETE"},
		{dom.ErrSecondPerson, http.StatusForbidden, "SECOND_PERSON_REQUIRED"},
		{dom.ErrUnreadable, http.StatusServiceUnavailable, "NOT_READABLE"},
	} {
		if errors.Is(err, m.err) {
			h.respondError(w, m.status, m.code, err.Error())
			return
		}
	}
	h.contactError(w, err)
}
