package http

import (
	"errors"
	"net/http"

	"github.com/zoiko/zoikonex/packages/platform/piivault"
	"zoikonex/customer-account/internal/domain/consent"
	dom "zoikonex/customer-account/internal/domain/contact"
	contactUC "zoikonex/customer-account/internal/usecase/contact"
	"zoikonex/customer-account/internal/usecase/facts"
)

// Contact permissions: reading shows masked values only; manage adds, replaces
// and verifies.
const (
	ScopeContactRead   = "customer:contact:read"
	ScopeContactManage = "customer:contact:manage"
)

// SetContacts turns on the contact detail routes.
func (h *HTTPHandler) SetContacts(uc *contactUC.Usecase) { h.contacts = uc }

func who(r *http.Request) contactUC.Who {
	return contactUC.Who{TenantID: GetTenantID(r.Context()), CustomerID: r.PathValue("id"), Actor: actorOf(r.Context())}
}

// contactRoute decodes the body into in (nil: no body) and answers fn's result.
func contactRoute[T any](h *HTTPHandler, status int, fn func(r *http.Request, in T) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if h.contacts == nil {
			h.respondError(w, http.StatusServiceUnavailable, "NOT_CONFIGURED", "Contact details are not set up.")
			return
		}
		var in T
		if r.Method != http.MethodGet && r.ContentLength != 0 && !decodeBody(w, r, &in) {
			h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", "The body is not valid JSON.")
			return
		}
		out, err := fn(r, in)
		if err != nil {
			h.contactError(w, err)
			return
		}
		h.respondJSON(w, status, out)
	}
}

type methodInput struct {
	Type    string `json:"contact_type"`
	Value   string `json:"value"`
	Version int    `json:"version"`
}

type addressInput struct {
	dom.AddressInput
	Version int `json:"version"`
}

func (h *HTTPHandler) contactRoutes(handle func(pattern, scope string, next http.Handler)) {
	handle("GET /v1/customers/{id}/contact-details", ScopeContactRead, contactRoute(h, http.StatusOK,
		func(r *http.Request, _ struct{}) (any, error) { return h.contacts.List(r.Context(), who(r)) }))
	handle("POST /v1/customers/{id}/contact-methods", ScopeContactManage, contactRoute(h, http.StatusCreated,
		func(r *http.Request, in methodInput) (any, error) {
			return h.contacts.SaveMethod(r.Context(), who(r), in.Type, in.Value, contactUC.Replaced{})
		}))
	handle("POST /v1/customers/{id}/contact-methods/{item}/replace", ScopeContactManage, contactRoute(h, http.StatusCreated,
		func(r *http.Request, in methodInput) (any, error) {
			return h.contacts.SaveMethod(r.Context(), who(r), in.Type, in.Value, contactUC.Replaced{ID: r.PathValue("item"), Version: in.Version})
		}))
	handle("POST /v1/customers/{id}/contact-methods/{item}/send-code", ScopeContactManage, contactRoute(h, http.StatusOK,
		func(r *http.Request, _ struct{}) (any, error) {
			return map[string]string{"status": "SENT"}, h.contacts.SendCode(r.Context(), who(r), r.PathValue("item"))
		}))
	handle("POST /v1/customers/{id}/contact-methods/{item}/verify", ScopeContactManage, contactRoute(h, http.StatusOK,
		func(r *http.Request, in struct {
			Code string `json:"code"`
		}) (any, error) {
			return map[string]string{"status": "VERIFIED"}, h.contacts.Verify(r.Context(), who(r), r.PathValue("item"), in.Code)
		}))
	handle("POST /v1/customers/{id}/addresses", ScopeContactManage, contactRoute(h, http.StatusCreated,
		func(r *http.Request, in addressInput) (any, error) {
			return h.contacts.SaveAddress(r.Context(), who(r), in.AddressInput, contactUC.Replaced{})
		}))
	handle("POST /v1/customers/{id}/addresses/{item}/replace", ScopeContactManage, contactRoute(h, http.StatusCreated,
		func(r *http.Request, in addressInput) (any, error) {
			return h.contacts.SaveAddress(r.Context(), who(r), in.AddressInput, contactUC.Replaced{ID: r.PathValue("item"), Version: in.Version})
		}))
}

func (h *HTTPHandler) contactError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, dom.ErrInvalid), errors.Is(err, consent.ErrInvalid):
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", err.Error())
	case errors.Is(err, consent.ErrTermsChanged):
		h.respondError(w, http.StatusConflict, "TERMS_CHANGED", err.Error())
	case errors.Is(err, consent.ErrTermsUnavailable):
		h.logger.Error("brand terms", "error", err.Error())
		h.respondError(w, http.StatusServiceUnavailable, "TERMS_UNAVAILABLE", consent.ErrTermsUnavailable.Error())
	case errors.Is(err, dom.ErrWrongCode):
		h.respondError(w, http.StatusUnprocessableEntity, "WRONG_CODE", err.Error())
	case errors.Is(err, dom.ErrNotFound):
		h.respondError(w, http.StatusNotFound, "NOT_FOUND", "No such customer, contact or address.")
	case errors.Is(err, dom.ErrNoticeRequired):
		h.respondError(w, http.StatusConflict, "NOTICE_REQUIRED", err.Error())
	case errors.Is(err, dom.ErrSharedParty):
		h.respondError(w, http.StatusConflict, "SHARED_PARTY", err.Error())
	case errors.Is(err, dom.ErrExists), errors.Is(err, dom.ErrConflict), errors.Is(err, dom.ErrVerified):
		h.respondError(w, http.StatusConflict, "CONFLICT", err.Error())
	case errors.Is(err, dom.ErrTooSoon):
		h.respondError(w, http.StatusTooManyRequests, "TOO_SOON", err.Error())
	case errors.Is(err, dom.ErrErased), errors.Is(err, piivault.ErrErased):
		h.respondError(w, http.StatusGone, "ERASED", dom.ErrErased.Error())
	case errors.Is(err, contactUC.ErrVaultUnavailable):
		h.logger.Error("personal data vault", "error", err.Error())
		h.respondError(w, http.StatusServiceUnavailable, "VAULT_UNAVAILABLE", "The personal data vault cannot be used, so nothing was changed. Try again.")
	case errors.Is(err, contactUC.ErrEvidenceUnavailable), errors.Is(err, facts.ErrEvidenceUnavailable):
		h.logger.Error("contact change not recorded in the evidence ledger", "error", err.Error())
		h.respondError(w, http.StatusServiceUnavailable, "EVIDENCE_UNAVAILABLE", "The change could not be recorded in the evidence ledger, so it was not made.")
	case errors.Is(err, contactUC.ErrEmailNotSent):
		h.logger.Error("verification email", "error", err.Error())
		h.respondError(w, http.StatusServiceUnavailable, "EMAIL_NOT_SENT", "The code could not be emailed.")
	default:
		h.logger.Error("contact request failed", "error", err.Error())
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "The request could not be completed.")
	}
}
