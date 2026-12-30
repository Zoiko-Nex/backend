package http

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/zoiko/zoikonex/packages/platform/contextkeys"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/delivery/http/dto"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/delivery/http/mapper"
	billing "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/billing"
	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/repository/postgres"
	usecase "github.com/zoiko/zoikonex/services/billing-invoice/internal/usecase/billing"
)

type HTTPHandler struct {
	logger  *slog.Logger
	usecase usecase.BillingUsecase
}

func NewHTTPHandler(logger *slog.Logger, uc usecase.BillingUsecase) *HTTPHandler {
	return &HTTPHandler{logger: logger, usecase: uc}
}

// tenantID / brandID are derived from the verified JWT by AuthMiddleware.
func tenantID(r *http.Request) string {
	v, _ := contextkeys.TenantID(r.Context())
	return v
}

func brandID(r *http.Request) string {
	v, _ := contextkeys.BrandID(r.Context())
	return v
}

func parsePagination(r *http.Request) (limit, offset int) {
	limit, offset = 20, 0
	if l := r.URL.Query().Get("limit"); l != "" {
		if n, err := strconv.Atoi(l); err == nil && n > 0 && n <= 100 {
			limit = n
		}
	}
	if o := r.URL.Query().Get("offset"); o != "" {
		if n, err := strconv.Atoi(o); err == nil && n >= 0 {
			offset = n
		}
	}
	return
}

// ─── Invoices ─────────────────────────────────────────────────────────────────

// POST /v1/invoices
func (h *HTTPHandler) CreateInvoice(w http.ResponseWriter, r *http.Request) {
	var req struct {
		BrandID       string    `json:"brand_id"`
		BillCycleID   string    `json:"bill_cycle_id"`
		AccountID     string    `json:"account_id"`
		CustomerID    string    `json:"customer_id"`
		InvoiceNumber string    `json:"invoice_number"`
		CurrencyCode  string    `json:"currency_code"`
		IssueDate     time.Time `json:"issue_date"`
		DueDate       time.Time `json:"due_date"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid body: "+err.Error())
		return
	}

	if req.InvoiceNumber == "" {
		req.InvoiceNumber = "INV-" + time.Now().Format("20060102150405")
	}
	brand := req.BrandID
	if brand == "" {
		brand = brandID(r)
	}

	var issueDate, dueDate *time.Time
	if !req.IssueDate.IsZero() {
		issueDate = &req.IssueDate
	} else {
		now := time.Now().UTC()
		issueDate = &now
	}
	if !req.DueDate.IsZero() {
		dueDate = &req.DueDate
	} else {
		fut := time.Now().UTC().AddDate(0, 0, 30) // Net 30 default
		dueDate = &fut
	}

	inv, err := h.usecase.CreateDraftInvoice(
		r.Context(), tenantID(r), brand, req.BillCycleID, req.AccountID, req.CustomerID,
		req.InvoiceNumber, req.CurrencyCode, "HALF_UP", issueDate, dueDate,
	)
	if err != nil {
		writeMappedError(w, err)
		return
	}
	h.writeInvoiceJSON(w, http.StatusCreated, inv, nil)
}

// POST /v1/invoices/{id}/line-items
func (h *HTTPHandler) AddLineItem(w http.ResponseWriter, r *http.Request) {
	invoiceID := r.PathValue("id")
	var req struct {
		ProductID             string  `json:"product_id"`
		CatalogVersionID      string  `json:"catalog_version_id"`
		LineDescription       string  `json:"line_description"`
		UsageType             string  `json:"usage_type"`
		Quantity              float64 `json:"quantity"`
		QuantityUnit          string  `json:"quantity_unit"`
		UnitAmountMinorUnits  int64   `json:"unit_amount_minor_units"`
		LineAmountMinorUnits  int64   `json:"line_amount_minor_units"`
		TaxAmountMinorUnits   int64   `json:"tax_amount_minor_units"`
		TotalAmountMinorUnits int64   `json:"total_amount_minor_units"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid body: "+err.Error())
		return
	}

	if req.CatalogVersionID == "" {
		req.CatalogVersionID = "v1"
	}
	if req.Quantity == 0 {
		req.Quantity = 1.0
	}
	if req.LineAmountMinorUnits == 0 {
		req.LineAmountMinorUnits = req.UnitAmountMinorUnits
	}
	if req.TotalAmountMinorUnits == 0 {
		req.TotalAmountMinorUnits = req.LineAmountMinorUnits + req.TaxAmountMinorUnits
	}

	item, err := h.usecase.AddLineItem(
		r.Context(), tenantID(r), invoiceID, req.ProductID, req.CatalogVersionID,
		req.LineDescription, req.UsageType, req.QuantityUnit, req.Quantity,
		req.UnitAmountMinorUnits, req.LineAmountMinorUnits, req.TaxAmountMinorUnits, req.TotalAmountMinorUnits,
	)
	if err != nil {
		writeMappedError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, mapper.ToInvoiceLineItemsResponse([]*postgres.InvoiceLineItem{item})[0])
}

// POST /v1/invoices/{id}/submit
func (h *HTTPHandler) SubmitInvoice(w http.ResponseWriter, r *http.Request) {
	inv, err := h.usecase.SubmitInvoice(r.Context(), tenantID(r), r.PathValue("id"))
	if err != nil {
		writeMappedError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, mapper.ToInvoiceResponse(inv))
}

// POST /v1/invoices/{id}/issue
func (h *HTTPHandler) IssueInvoice(w http.ResponseWriter, r *http.Request) {
	invoiceID := r.PathValue("id")
	var req struct {
		EvidenceID string `json:"evidence_id"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	evidenceID := req.EvidenceID
	if evidenceID == "" {
		evidenceID = uuid.NewString()
	}

	inv, err := h.usecase.IssueInvoice(r.Context(), tenantID(r), invoiceID, evidenceID)
	if err != nil {
		writeMappedError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, mapper.ToInvoiceResponse(inv))
}

// POST /v1/invoices/{id}/cancel
func (h *HTTPHandler) CancelInvoice(w http.ResponseWriter, r *http.Request) {
	invoiceID := r.PathValue("id")
	var req struct {
		Reason     string `json:"reason"`
		EvidenceID string `json:"evidence_id"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	inv, err := h.usecase.CancelInvoice(r.Context(), tenantID(r), invoiceID, req.Reason, req.EvidenceID)
	if err != nil {
		writeMappedError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, mapper.ToInvoiceResponse(inv))
}

// GET /v1/invoices/{id}
func (h *HTTPHandler) GetInvoice(w http.ResponseWriter, r *http.Request) {
	invoiceID := r.PathValue("id")
	inv, items, err := h.usecase.GetInvoice(r.Context(), tenantID(r), invoiceID)
	if err != nil {
		writeMappedError(w, err)
		return
	}
	h.writeInvoiceJSON(w, http.StatusOK, inv, items)
}

// GET /v1/invoices
func (h *HTTPHandler) ListInvoices(w http.ResponseWriter, r *http.Request) {
	limit, offset := parsePagination(r)
	invoices, err := h.usecase.ListInvoices(r.Context(), tenantID(r), r.URL.Query().Get("account_id"), strings.TrimSpace(r.URL.Query().Get("invoice_number")), limit, offset)
	if err != nil {
		writeMappedError(w, err)
		return
	}

	items := make([]dto.InvoiceResponse, 0, len(invoices))
	for _, inv := range invoices {
		items = append(items, mapper.ToInvoiceResponse(inv))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

// ─── Bill cycles ──────────────────────────────────────────────────────────────

// POST /v1/bill-cycles
func (h *HTTPHandler) OpenBillCycle(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AccountID        string    `json:"account_id"`
		CustomerID       string    `json:"customer_id"`
		CycleType        string    `json:"cycle_type"`
		JurisdictionCode string    `json:"jurisdiction_code"`
		CycleStartAt     time.Time `json:"cycle_start_at"`
		CycleEndAt       time.Time `json:"cycle_end_at"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid body: "+err.Error())
		return
	}
	if req.CycleStartAt.IsZero() {
		req.CycleStartAt = time.Now().UTC()
	}
	if req.CycleEndAt.IsZero() {
		req.CycleEndAt = req.CycleStartAt.AddDate(0, 1, 0)
	}

	cycle, err := h.usecase.OpenBillCycle(r.Context(), tenantID(r), brandID(r), req.AccountID, req.CustomerID, req.CycleType, req.JurisdictionCode, req.CycleStartAt, req.CycleEndAt)
	if err != nil {
		writeMappedError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, mapper.ToBillCycleResponse(cycle))
}

// GET /v1/bill-cycles/{id}
func (h *HTTPHandler) GetBillCycle(w http.ResponseWriter, r *http.Request) {
	cycle, err := h.usecase.GetBillCycle(r.Context(), tenantID(r), r.PathValue("id"))
	if err != nil {
		writeMappedError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, cycle)
}

// GET /v1/bill-cycles
func (h *HTTPHandler) ListBillCycles(w http.ResponseWriter, r *http.Request) {
	limit, offset := parsePagination(r)
	cycles, err := h.usecase.ListBillCycles(r.Context(), tenantID(r), r.URL.Query().Get("account_id"), limit, offset)
	if err != nil {
		writeMappedError(w, err)
		return
	}
	items := make([]dto.BillCycleResponse, 0, len(cycles))
	for _, c := range cycles {
		items = append(items, mapper.ToBillCycleResponse(c))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

// POST /v1/bill-cycles/{id}/close
func (h *HTTPHandler) CloseBillCycle(w http.ResponseWriter, r *http.Request) {
	cycle, err := h.usecase.CloseBillCycle(r.Context(), tenantID(r), r.PathValue("id"))
	if err != nil {
		writeMappedError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, cycle)
}

// ─── Credit / debit notes ─────────────────────────────────────────────────────

type noteRequest struct {
	NoteNumber        string `json:"note_number"`
	ReasonCode        string `json:"reason_code"`
	ReasonDescription string `json:"reason_description"`
	AmountMinorUnits  int64  `json:"amount_minor_units"`
	TaxMinorUnits     int64  `json:"tax_minor_units"`
	EvidenceID        string `json:"evidence_id"`
}

// POST /v1/invoices/{id}/credit-notes
func (h *HTTPHandler) CreateCreditNote(w http.ResponseWriter, r *http.Request) {
	invoiceID := r.PathValue("id")
	var req noteRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid body: "+err.Error())
		return
	}
	cn, err := h.usecase.CreateCreditNote(r.Context(), tenantID(r), invoiceID, req.NoteNumber, req.ReasonCode, req.ReasonDescription, req.AmountMinorUnits, req.TaxMinorUnits, req.EvidenceID)
	if err != nil {
		writeMappedError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, mapper.ToCreditNoteResponse(cn))
}

// GET /v1/invoices/{id}/credit-notes
func (h *HTTPHandler) ListCreditNotes(w http.ResponseWriter, r *http.Request) {
	notes, err := h.usecase.ListCreditNotes(r.Context(), tenantID(r), r.PathValue("id"))
	if err != nil {
		writeMappedError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": mapped(notes, mapper.ToCreditNoteResponse)})
}

// POST /v1/invoices/{id}/debit-notes
func (h *HTTPHandler) CreateDebitNote(w http.ResponseWriter, r *http.Request) {
	invoiceID := r.PathValue("id")
	var req noteRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid body: "+err.Error())
		return
	}
	dn, err := h.usecase.CreateDebitNote(r.Context(), tenantID(r), invoiceID, req.NoteNumber, req.ReasonCode, req.ReasonDescription, req.AmountMinorUnits, req.TaxMinorUnits, req.EvidenceID)
	if err != nil {
		writeMappedError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, mapper.ToDebitNoteResponse(dn))
}

// GET /v1/invoices/{id}/debit-notes
func (h *HTTPHandler) ListDebitNotes(w http.ResponseWriter, r *http.Request) {
	notes, err := h.usecase.ListDebitNotes(r.Context(), tenantID(r), r.PathValue("id"))
	if err != nil {
		writeMappedError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": mapped(notes, mapper.ToDebitNoteResponse)})
}

// ─── helpers ──────────────────────────────────────────────────────────────────

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Accel-Buffering", "no")
	w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func (h *HTTPHandler) writeInvoiceJSON(w http.ResponseWriter, status int, inv *billing.Invoice, items []*postgres.InvoiceLineItem) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Accel-Buffering", "no")
	w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
	w.Header().Set("X-Invoice-Version", strconv.Itoa(inv.Version))
	if inv.IssuedAt != nil {
		w.Header().Set("X-Invoice-Generated-At", inv.IssuedAt.UTC().Format(time.RFC3339))
	}

	w.WriteHeader(status)

	var resp any
	if items == nil {
		resp = mapper.ToInvoiceResponse(inv)
	} else {
		resp = map[string]any{
			"invoice":    mapper.ToInvoiceResponse(inv),
			"line_items": mapper.ToInvoiceLineItemsResponse(items),
		}
	}
	_ = json.NewEncoder(w).Encode(resp)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeErrorEnvelope(w, "", status, code, message)
}

// writeErrorEnvelope emits the mandated platform error envelope
// (CLAUDE.md §9): {code, message, details, correlation_id, retryable}.
func writeErrorEnvelope(w http.ResponseWriter, correlationID string, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"code":           code,
		"message":        message,
		"details":        map[string]any{},
		"correlation_id": correlationID,
		"retryable":      status >= 500,
	})
}

// writeErrorReq is the request-aware error writer: it pulls the correlation id
// from the request context so the envelope is fully populated.
func writeErrorReq(w http.ResponseWriter, r *http.Request, status int, code, message string) {
	corrID, _ := contextkeys.CorrelationID(r.Context())
	writeErrorEnvelope(w, corrID, status, code, message)
}

// writeMappedError translates domain/usecase errors into the right HTTP status.
func writeMappedError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, billing.ErrInvalidTransition),
		errors.Is(err, billing.ErrImmutableAfterIssuance),
		errors.Is(err, billing.ErrInvoiceNotIssued),
		errors.Is(err, billing.ErrInvalidCycleType),
		errors.Is(err, billing.ErrInvalidCycleDates),
		errors.Is(err, billing.ErrVersionConflict):
		writeError(w, http.StatusUnprocessableEntity, "BUSINESS_ERROR", err.Error())
	case errors.Is(err, billing.ErrMissingTenantID),
		errors.Is(err, billing.ErrMissingAccountID),
		errors.Is(err, billing.ErrMissingCustomerID),
		errors.Is(err, billing.ErrMissingCurrencyCode),
		errors.Is(err, billing.ErrMissingInvoiceNumber),
		errors.Is(err, billing.ErrMissingReasonCode),
		errors.Is(err, billing.ErrMissingNoteNumber),
		errors.Is(err, billing.ErrMissingEvidenceID):
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", err.Error())
	case errors.Is(err, billing.ErrIdentityRequired):
		writeError(w, http.StatusUnauthorized, "IDENTITY_REQUIRED", err.Error())
	case errors.Is(err, billing.ErrSelfApproval):
		writeError(w, http.StatusForbidden, "SELF_APPROVAL", err.Error())
	case errors.Is(err, dom.ErrNoBillDetails):
		writeError(w, http.StatusConflict, "BILL_DETAILS_MISSING", err.Error())
	case errors.Is(err, billing.ErrAccountNotFound):
		writeError(w, http.StatusNotFound, "ACCOUNT_NOT_FOUND", err.Error())
	case errors.Is(err, billing.ErrAccountCustomerMismatch):
		writeError(w, http.StatusUnprocessableEntity, "ACCOUNT_CUSTOMER_MISMATCH", err.Error())
	case errors.Is(err, billing.ErrAccountJurisdictionMissing):
		writeError(w, http.StatusUnprocessableEntity, "ACCOUNT_JURISDICTION_MISSING", err.Error())
	case errors.Is(err, billing.ErrAccountLookupForbidden):
		writeError(w, http.StatusForbidden, "ACCOUNT_LOOKUP_FORBIDDEN", err.Error())
	case errors.Is(err, billing.ErrAccountLookupUnavailable):
		writeError(w, http.StatusServiceUnavailable, "ACCOUNT_LOOKUP_UNAVAILABLE", err.Error())
	case errors.Is(err, billing.ErrTaxDeterminationFailed):
		writeError(w, http.StatusServiceUnavailable, "TAX_DETERMINATION_FAILED", err.Error())
	case err.Error() == "invoice not found" || err.Error() == "bill cycle not found":
		writeError(w, http.StatusNotFound, "NOT_FOUND", err.Error())
	default:
		writeError(w, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
	}
}

// mapped answers a list as its DTOs, and an empty one as [].
func mapped[T, D any](list []*T, to func(*T) D) []D {
	out := make([]D, 0, len(list))
	for _, v := range list {
		out = append(out, to(v))
	}
	return out
}
