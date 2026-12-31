package http

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/google/uuid"
	"github.com/zoiko/zoikonex/packages/platform/evidenceclient"

	dom "zoikonex/order-management-provisioning/internal/domain/shipment"
	pgstore "zoikonex/order-management-provisioning/internal/repository/postgres"
	uc "zoikonex/order-management-provisioning/internal/usecase/shipment"
)

// WithShipments turns on sending SIM cards to customers.
func (h *HTTPHandler) WithShipments(u *uc.Usecase) *HTTPHandler {
	h.shipments = u
	return h
}

func (h *HTTPHandler) shipment(fn func(w http.ResponseWriter, r *http.Request) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if h.shipments == nil {
			writeErrorReq(w, r, http.StatusServiceUnavailable, "NOT_CONFIGURED", "Sending SIM cards is not set up.")
			return
		}
		for _, name := range []string{"id", "shipment"} {
			if v := r.PathValue(name); v != "" && uuid.Validate(v) != nil {
				writeErrorReq(w, r, http.StatusBadRequest, "INVALID_INPUT", "The id must be a UUID.")
				return
			}
		}
		out, err := fn(w, r)
		if err == nil {
			respondJSON(w, http.StatusOK, out)
			return
		}
		for _, m := range []struct {
			err    error
			status int
			code   string
		}{
			{errAnswered, 0, ""},
			{dom.ErrInvalid, http.StatusBadRequest, "INVALID_INPUT"},
			{dom.ErrNotFound, http.StatusNotFound, "NOT_FOUND"},
			{dom.ErrStale, http.StatusConflict, "STALE_VERSION"},
			{dom.ErrConflict, http.StatusConflict, "SHIPMENT_NOT_POSSIBLE"},
			{evidenceclient.ErrUnavailable, http.StatusServiceUnavailable, "EVIDENCE_UNAVAILABLE"},
		} {
			if errors.Is(err, m.err) {
				if m.status != 0 {
					writeErrorReq(w, r, m.status, m.code, err.Error())
				}
				return
			}
		}
		slog.ErrorContext(r.Context(), "SIM shipment", "error", err.Error())
		writeErrorReq(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "The shipment could not be handled.")
	}
}

// errAnswered: the handler already wrote the answer.
var errAnswered = errors.New("answered")

// RequestShipment answers POST /v1/customer-records/{id}/shipments.
func (h *HTTPHandler) RequestShipment() http.HandlerFunc {
	return h.shipment(func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in uc.Request
		if !decodeJSON(w, r, &in) {
			return nil, errAnswered
		}
		in.TenantID, in.CustomerID, in.CorrelationID = GetTenantID(r.Context()), r.PathValue("id"), GetCorrelationID(r.Context())
		return h.shipments.Request(r.Context(), in)
	})
}

// ListCustomerShipments answers GET /v1/customer-records/{id}/shipments.
func (h *HTTPHandler) ListCustomerShipments() http.HandlerFunc {
	return h.shipment(func(_ http.ResponseWriter, r *http.Request) (any, error) {
		list, err := h.shipments.ByCustomer(r.Context(), GetTenantID(r.Context()), r.PathValue("id"))
		return map[string]any{"shipments": list}, err
	})
}

// GetCustomerShipment answers GET /v1/customer-records/{id}/shipments/{shipment}.
func (h *HTTPHandler) GetCustomerShipment() http.HandlerFunc {
	return h.shipment(func(_ http.ResponseWriter, r *http.Request) (any, error) {
		return h.shipments.Get(r.Context(), GetTenantID(r.Context()), r.PathValue("id"), r.PathValue("shipment"))
	})
}

// ListShipments answers GET /v1/sim-shipments?status=TO_PACK for the token's brand.
func (h *HTTPHandler) ListShipments() http.HandlerFunc {
	return h.shipment(func(w http.ResponseWriter, r *http.Request) (any, error) {
		brand, ok := custodyBrand(w, r)
		if !ok {
			return nil, errAnswered
		}
		list, err := h.shipments.List(r.Context(), GetTenantID(r.Context()), brand, r.URL.Query().Get("status"))
		return map[string]any{"shipments": list}, err
	})
}

// MoveShipment answers POST /v1/sim-shipments/{shipment}/move.
func (h *HTTPHandler) MoveShipment() http.HandlerFunc {
	return h.shipment(func(w http.ResponseWriter, r *http.Request) (any, error) {
		brand, ok := custodyBrand(w, r)
		var in uc.Move
		if !ok || !decodeJSON(w, r, &in) {
			return nil, errAnswered
		}
		in.Actor = pgstore.GetActorID(r.Context())
		return h.shipments.Move(r.Context(), GetTenantID(r.Context()), brand, r.PathValue("shipment"), in)
	})
}
