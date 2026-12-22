package http

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	dom "zoikonex/order-management-provisioning/internal/domain/stockcount"
	pgstore "zoikonex/order-management-provisioning/internal/repository/postgres"
	ucstockcount "zoikonex/order-management-provisioning/internal/usecase/stockcount"
)

// StockCountMaxBody is the largest stock count request accepted: 50,000
// ICCIDs, even written with spaces or dashes, fit well inside it.
const StockCountMaxBody = 2 << 20

// WithStockCounts attaches physical SIM stock counts (#192).
func (h *HTTPHandler) WithStockCounts(uc *ucstockcount.Usecase) *HTTPHandler {
	h.stockCountUC = uc
	return h
}

// limitBody answers 413 for a body over max bytes, before anything reads it
// (the idempotency middleware buffers the whole body to fingerprint it).
func limitBody(max int64, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ContentLength > max {
			writeErrorReq(w, r, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "The request body is larger than this route accepts.")
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, max+1))
		if err != nil {
			writeErrorReq(w, r, http.StatusBadRequest, "INVALID_INPUT", "could not read request body")
			return
		}
		if int64(len(body)) > max {
			writeErrorReq(w, r, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "The request body is larger than this route accepts.")
			return
		}
		_ = r.Body.Close()
		r.Body = io.NopCloser(bytes.NewReader(body))
		next.ServeHTTP(w, r)
	})
}

// stockCountBrand returns the token's brand, or answers 400 BRAND_REQUIRED.
// Tenant and brand come from the verified token only.
func (h *HTTPHandler) stockCountBrand(w http.ResponseWriter, r *http.Request) (string, bool) {
	if h.stockCountUC == nil {
		writeErrorReq(w, r, http.StatusServiceUnavailable, "STOCK_COUNT_UNAVAILABLE", "SIM stock counts are not configured on this deployment.")
		return "", false
	}
	brand := GetBrandID(r.Context())
	if !dom.ValidBrand(brand) {
		writeErrorReq(w, r, http.StatusBadRequest, "BRAND_REQUIRED", dom.ErrBrandRequired.Error())
		return "", false
	}
	return brand, true
}

// SubmitSIMStockCount godoc
// POST /v1/sim-inventory/stock-counts  (scope order:sim-inventory)
//
// Records a complete count of one location and reconciles it with the brand's
// SIM records and custody. Nothing about any SIM is changed. 201 for a new
// count; 200 with the stored count when the same reference and payload are
// submitted again; 409 when the reference holds another payload.
func (h *HTTPHandler) SubmitSIMStockCount(w http.ResponseWriter, r *http.Request) {
	brand, ok := h.stockCountBrand(w, r)
	if !ok {
		return
	}
	var body dom.Submission
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(&body); err != nil {
		writeErrorReq(w, r, http.StatusBadRequest, "INVALID_JSON", "Request body is not valid JSON for a stock count: iccids must be strings and counted_at an RFC 3339 time.")
		return
	}
	c, replay, err := h.stockCountUC.Submit(r.Context(), GetTenantID(r.Context()), brand, pgstore.GetActorID(r.Context()), body)
	if err != nil {
		h.stockCountError(w, r, err)
		return
	}
	code := http.StatusCreated
	if replay {
		code = http.StatusOK
	}
	respondJSON(w, code, c)
}

// ListSIMStockCounts godoc
// GET /v1/sim-inventory/stock-counts?location_code=&page_size=&offset=  (scope order:sim-inventory)
func (h *HTTPHandler) ListSIMStockCounts(w http.ResponseWriter, r *http.Request) {
	brand, ok := h.stockCountBrand(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	limit, offset := pageParams(q.Get("page_size"), q.Get("offset"))
	list, err := h.stockCountUC.List(r.Context(), GetTenantID(r.Context()), brand, q.Get("location_code"), limit, offset)
	if err != nil {
		h.stockCountError(w, r, err)
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"data": list})
}

// GetSIMStockCount godoc
// GET /v1/sim-inventory/stock-counts/{id}  (scope order:sim-inventory)
func (h *HTTPHandler) GetSIMStockCount(w http.ResponseWriter, r *http.Request) {
	brand, ok := h.stockCountBrand(w, r)
	if !ok {
		return
	}
	c, err := h.stockCountUC.Get(r.Context(), GetTenantID(r.Context()), brand, r.PathValue("id"))
	if err != nil {
		h.stockCountError(w, r, err)
		return
	}
	respondJSON(w, http.StatusOK, c)
}

// ListSIMStockCountFindings godoc
// GET /v1/sim-inventory/stock-counts/{id}/findings?category=&scope=&page_size=&offset=  (scope order:sim-inventory)
func (h *HTTPHandler) ListSIMStockCountFindings(w http.ResponseWriter, r *http.Request) {
	brand, ok := h.stockCountBrand(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	limit, offset := pageParams(q.Get("page_size"), q.Get("offset"))
	f, err := h.stockCountUC.Findings(r.Context(), GetTenantID(r.Context()), brand, r.PathValue("id"),
		strings.ToUpper(q.Get("category")), strings.ToUpper(q.Get("scope")), limit, offset)
	if err != nil {
		h.stockCountError(w, r, err)
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"data": f})
}

// ListSIMStockCountLines godoc
// GET /v1/sim-inventory/stock-counts/{id}/lines?outcome=&page_size=&offset=  (scope order:sim-inventory)
func (h *HTTPHandler) ListSIMStockCountLines(w http.ResponseWriter, r *http.Request) {
	brand, ok := h.stockCountBrand(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	limit, offset := pageParams(q.Get("page_size"), q.Get("offset"))
	l, err := h.stockCountUC.Lines(r.Context(), GetTenantID(r.Context()), brand, r.PathValue("id"),
		strings.ToUpper(q.Get("outcome")), limit, offset)
	if err != nil {
		h.stockCountError(w, r, err)
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"data": l})
}

func pageParams(size, offset string) (int, int) {
	l, _ := strconv.Atoi(size)
	o, _ := strconv.Atoi(offset)
	return l, o
}

func (h *HTTPHandler) stockCountError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, dom.ErrBrandRequired):
		writeErrorReq(w, r, http.StatusBadRequest, "BRAND_REQUIRED", err.Error())
	case errors.Is(err, dom.ErrControlTotal):
		writeErrorReq(w, r, http.StatusBadRequest, "CONTROL_TOTAL_MISMATCH", err.Error())
	case errors.Is(err, dom.ErrTooManyLines):
		writeErrorReq(w, r, http.StatusBadRequest, "TOO_MANY_LINES", err.Error())
	case errors.Is(err, dom.ErrInvalidCount), errors.Is(err, dom.ErrInvalidFilter):
		writeErrorReq(w, r, http.StatusBadRequest, "INVALID_INPUT", err.Error())
	case errors.Is(err, dom.ErrNotFound):
		writeErrorReq(w, r, http.StatusNotFound, "NOT_FOUND", err.Error())
	case errors.Is(err, dom.ErrReferenceConflict):
		writeErrorReq(w, r, http.StatusConflict, "COUNT_REFERENCE_CONFLICT", err.Error())
	default:
		writeErrorReq(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "The stock count could not be processed.")
	}
}
