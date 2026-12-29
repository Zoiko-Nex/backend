package http

import (
	"errors"
	"net/http"

	"zoikonex/customer-account/internal/delivery/http/mapper"
	dom "zoikonex/customer-account/internal/domain/search"
	searchUC "zoikonex/customer-account/internal/usecase/search"
)

// ScopeCustomerSearch finds customers. Tenant admins have it.
const ScopeCustomerSearch = "customer:search"

// SetSearch turns on the customer search.
func (h *HTTPHandler) SetSearch(uc *searchUC.Usecase) { h.search = uc }

// SearchCustomers answers POST /v1/customer-searches. What is searched for is
// in the body, not the URL, so it is not written to access logs.
func (h *HTTPHandler) SearchCustomers(w http.ResponseWriter, r *http.Request) {
	if h.search == nil {
		h.respondError(w, http.StatusServiceUnavailable, "NOT_CONFIGURED", "The customer search is not set up.")
		return
	}
	var q dom.Query
	if !decodeBody(w, r, &q) {
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", "Body must be JSON with by and value.")
		return
	}
	actor := actorOf(r.Context())
	if actor == "" {
		h.respondError(w, http.StatusForbidden, "FORBIDDEN", "A search must name who made it.")
		return
	}
	found, more, err := h.search.Search(r.Context(), GetTenantID(r.Context()), actor, q)
	switch {
	case errors.Is(err, dom.ErrInvalid):
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", err.Error())
	case errors.Is(err, dom.ErrTooMany):
		w.Header().Set("Retry-After", "60")
		h.respondError(w, http.StatusTooManyRequests, "TOO_MANY_SEARCHES", err.Error())
	case errors.Is(err, searchUC.ErrUnavailable):
		h.logger.Error("customer search", "error", err.Error())
		h.respondError(w, http.StatusServiceUnavailable, "SEARCH_UNAVAILABLE", "This cannot be searched right now. Try again, or search by account number.")
	case err != nil:
		h.logger.Error("customer search", "error", err.Error())
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "The search failed.")
	default:
		h.respondJSON(w, http.StatusOK, map[string]any{"customers": mapper.MapToCustomerList(found), "more": more})
	}
}
