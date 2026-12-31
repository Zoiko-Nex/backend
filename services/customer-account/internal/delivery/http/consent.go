package http

import (
	"net/http"

	dom "zoikonex/customer-account/internal/domain/consent"
	consentUC "zoikonex/customer-account/internal/usecase/consent"
)

// SetConsents turns on the consent routes. They share the contact permissions:
// whoever adds a customer's details also records what the customer agreed to.
func (h *HTTPHandler) SetConsents(uc *consentUC.Usecase) { h.consents = uc }

func (h *HTTPHandler) consentRoutes(handle func(pattern, scope string, next http.Handler)) {
	handle("GET /v1/consent-terms", ScopeContactRead, contactRoute(h, http.StatusOK,
		func(r *http.Request, _ struct{}) (any, error) {
			return h.consents.Terms(r.Context(), GetTenantID(r.Context()), GetBrandID(r.Context()))
		}))
	handle("GET /v1/customers/{id}/consents", ScopeContactRead, contactRoute(h, http.StatusOK,
		func(r *http.Request, _ struct{}) (any, error) { return h.consents.View(r.Context(), who(r)) }))
	handle("POST /v1/customers/{id}/language", ScopeContactManage, contactRoute(h, http.StatusOK,
		func(r *http.Request, in struct {
			Language string `json:"language"`
		}) (any, error) {
			return in, h.consents.SetLanguage(r.Context(), who(r), in.Language)
		}))
	handle("POST /v1/customers/{id}/consents", ScopeContactManage, contactRoute(h, http.StatusCreated,
		func(r *http.Request, in dom.Input) (any, error) {
			records, err := h.consents.Record(r.Context(), who(r), in)
			return map[string]any{"records": records}, err
		}))
}
