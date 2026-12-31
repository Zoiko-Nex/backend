package http

import (
	"errors"
	"net/http"

	"zoikonex/order-management-provisioning/internal/brandselling"
	"zoikonex/order-management-provisioning/internal/catalogue"
	"zoikonex/order-management-provisioning/internal/domain/fulfilmentroute"
	"zoikonex/order-management-provisioning/internal/domain/provisioning"
	"zoikonex/order-management-provisioning/internal/usecase/fulfilmentgate"
	ucprov "zoikonex/order-management-provisioning/internal/usecase/provisioning"
)

// respondRoutingError maps the product fulfilment routing outcomes (issue #70)
// for POST /v1/provisioning, PATCH /v1/provisioning/{id}, PATCH
// /v1/orders/{id}, POST /v1/orders/{id}/items and manual task completion. It reports
// whether it wrote a response. Dependency failures use fixed messages so no
// joined cause is echoed.
func respondRoutingError(w http.ResponseWriter, r *http.Request, err error) bool {
	switch {
	// Closure item 40: the brand sells only when its setup allows it.
	case errors.Is(err, brandselling.ErrSetupIncomplete):
		writeErrorReq(w, r, http.StatusUnprocessableEntity, "BRAND_SETUP_INCOMPLETE", brandselling.ErrSetupIncomplete.Error())
	case errors.Is(err, brandselling.ErrBrandNotFound):
		writeErrorReq(w, r, http.StatusUnprocessableEntity, "BRAND_NOT_OWNED", brandselling.ErrBrandNotFound.Error())
	case errors.Is(err, brandselling.ErrUnavailable):
		writeErrorReq(w, r, http.StatusServiceUnavailable, "BRAND_CHECK_UNAVAILABLE", brandselling.ErrUnavailable.Error())
	// Issue #226: the catalogue decides whether a product may be sold.
	case errors.Is(err, catalogue.ErrNotSellable):
		writeErrorReq(w, r, http.StatusUnprocessableEntity, "PRODUCT_NOT_SELLABLE", catalogue.ErrNotSellable.Error())
	case errors.Is(err, catalogue.ErrNotInCatalogue):
		writeErrorReq(w, r, http.StatusUnprocessableEntity, "PRODUCT_NOT_IN_CATALOGUE", catalogue.ErrNotInCatalogue.Error())
	case errors.Is(err, catalogue.ErrSellabilityUnavailable):
		writeErrorReq(w, r, http.StatusServiceUnavailable, "CATALOGUE_UNAVAILABLE", catalogue.ErrSellabilityUnavailable.Error())
	// Issue #230: a new order item needs an ACTIVE product.
	case errors.Is(err, catalogue.ErrNotActive):
		writeErrorReq(w, r, http.StatusUnprocessableEntity, "PRODUCT_NOT_ACTIVE", catalogue.ErrNotActive.Error())
	case errors.Is(err, fulfilmentgate.ErrFulfilmentIncomplete):
		// The wrapped message names the blocking product and record by id only.
		writeErrorReq(w, r, http.StatusConflict, "FULFILMENT_INCOMPLETE", err.Error())
	case errors.Is(err, fulfilmentgate.ErrOrderItemsClosed):
		// The wrapped message carries the order id and status only.
		writeErrorReq(w, r, http.StatusConflict, "ORDER_ITEMS_CLOSED", err.Error())
	case errors.Is(err, fulfilmentroute.ErrProductNotClassified):
		writeErrorReq(w, r, http.StatusUnprocessableEntity, "PRODUCT_NOT_CLASSIFIED", fulfilmentroute.ErrProductNotClassified.Error())
	case errors.Is(err, fulfilmentroute.ErrProductRequired):
		writeErrorReq(w, r, http.StatusBadRequest, "INVALID_INPUT", fulfilmentroute.ErrProductRequired.Error())
	case errors.Is(err, fulfilmentroute.ErrProductNotOnOrder):
		writeErrorReq(w, r, http.StatusUnprocessableEntity, "PRODUCT_NOT_ON_ORDER", fulfilmentroute.ErrProductNotOnOrder.Error())
	case errors.Is(err, fulfilmentroute.ErrRoutingConflict):
		writeErrorReq(w, r, http.StatusUnprocessableEntity, "FULFILMENT_ROUTE_CONFLICT", fulfilmentroute.ErrRoutingConflict.Error())
	case errors.Is(err, fulfilmentroute.ErrInvalidPolicy):
		writeErrorReq(w, r, http.StatusServiceUnavailable, "FULFILMENT_ROUTE_MISCONFIGURED", fulfilmentroute.ErrInvalidPolicy.Error())
	case errors.Is(err, fulfilmentroute.ErrRoutingUnavailable):
		writeErrorReq(w, r, http.StatusServiceUnavailable, "FULFILMENT_ROUTING_UNAVAILABLE", fulfilmentroute.ErrRoutingUnavailable.Error())
	case errors.Is(err, provisioning.ErrDuplicateProvisioning):
		writeErrorReq(w, r, http.StatusConflict, "DUPLICATE_PROVISIONING", provisioning.ErrDuplicateProvisioning.Error())
	case errors.Is(err, ucprov.ErrAPIFulfilmentUnavailable):
		writeErrorReq(w, r, http.StatusServiceUnavailable, "API_FULFILMENT_UNAVAILABLE", ucprov.ErrAPIFulfilmentUnavailable.Error())
	case errors.Is(err, ucprov.ErrAPIFulfilmentRequired):
		writeErrorReq(w, r, http.StatusConflict, "API_FULFILMENT_REQUIRED", ucprov.ErrAPIFulfilmentRequired.Error())
	case errors.Is(err, ucprov.ErrAPIFulfilmentFailed):
		writeErrorReq(w, r, http.StatusBadGateway, "API_FULFILMENT_FAILED", ucprov.ErrAPIFulfilmentFailed.Error())
	default:
		return false
	}
	return true
}
