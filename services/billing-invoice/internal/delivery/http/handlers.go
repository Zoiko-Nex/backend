package http

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/usecase/billing"
)

type HTTPHandler struct {
	logger  *slog.Logger
	usecase billing.BillingUsecase
}

func NewHTTPHandler(logger *slog.Logger, usecase billing.BillingUsecase) *HTTPHandler {
	return &HTTPHandler{
		logger:  logger,
		usecase: usecase,
	}
}

// POST /v1/invoices
func (h *HTTPHandler) CreateInvoice(w http.ResponseWriter, r *http.Request) {
	tenantID := r.Header.Get("X-Tenant-ID")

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
		r.Context(), tenantID, req.BrandID, req.BillCycleID, req.AccountID, req.CustomerID,
		req.InvoiceNumber, req.CurrencyCode, "HALF_UP", issueDate, dueDate,
	)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}

	writeJSON(w, http.StatusCreated, inv)
}

// POST /v1/invoices/{id}/line-items
func (h *HTTPHandler) AddLineItem(w http.ResponseWriter, r *http.Request) {
	tenantID := r.Header.Get("X-Tenant-ID")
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
		r.Context(), tenantID, invoiceID, req.ProductID, req.CatalogVersionID,
		req.LineDescription, req.UsageType, req.QuantityUnit, req.Quantity,
		req.UnitAmountMinorUnits, req.LineAmountMinorUnits, req.TaxAmountMinorUnits, req.TotalAmountMinorUnits,
	)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}

	writeJSON(w, http.StatusCreated, item)
}

// POST /v1/invoices/{id}/issue
func (h *HTTPHandler) IssueInvoice(w http.ResponseWriter, r *http.Request) {
	tenantID := r.Header.Get("X-Tenant-ID")
	invoiceID := r.PathValue("id")

	var req struct {
		EvidenceID string `json:"evidence_id"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	// Dynamic auto-generation of evidence_id if missing (for rapid local developer verification path)
	evidenceID := req.EvidenceID
	if evidenceID == "" {
		evidenceID = uuid.NewString()
	}

	inv, err := h.usecase.IssueInvoice(r.Context(), tenantID, invoiceID, evidenceID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}

	writeJSON(w, http.StatusOK, inv)
}

// GET /v1/invoices/{id}
func (h *HTTPHandler) GetInvoice(w http.ResponseWriter, r *http.Request) {
	tenantID := r.Header.Get("X-Tenant-ID")
	invoiceID := r.PathValue("id")

	inv, items, err := h.usecase.GetInvoice(r.Context(), tenantID, invoiceID)
	if err != nil {
		writeError(w, http.StatusNotFound, "NOT_FOUND", err.Error())
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"invoice":    inv,
		"line_items": items,
	})
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"code":      code,
		"message":   message,
		"retryable": false,
	})
}
