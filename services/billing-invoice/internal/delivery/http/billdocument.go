package http

import (
	"encoding/json"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/delivery/http/dto"
	"net/http"
	"strconv"
	"strings"

	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
)

// actionBillDetails changes who a tenant's bills come from. Tenant admins have
// it; billing:write does not give it.
const actionBillDetails = "billing:bill-details:manage"

// ScopeIssuedBill lets a platform service read the PDF of an issued bill.
const ScopeIssuedBill = "platform:billing:issued-bill"

// ScopeCustomerRecord lets customer-account read one customer's bills and plans.
const ScopeCustomerRecord = "platform:billing:customer-record"

// ScopeLinePlan lets customer-account read a line's plan and price a change of it.
const ScopeLinePlan = "platform:billing:line-plan"

// ScopeBillHolder lets customer-account's customer search ask whose bill it is.
const ScopeBillHolder = "platform:billing:holder"

func (h *RecurringHandler) ListBillDetails(w http.ResponseWriter, r *http.Request) {
	brand := orOwnBrand(r.URL.Query().Get("brand_id"), r)
	if !ids(w, map[string]string{"brand_id": brand}) {
		return
	}
	list, err := h.uc.BillDetails(r.Context(), tenantID(r), brand)
	if list == nil {
		list = []dom.BillDetails{}
	}
	reply(w, http.StatusOK, map[string]any{"data": list}, err)
}

func (h *RecurringHandler) PublishBillDetails(w http.ResponseWriter, r *http.Request) {
	var b struct {
		BrandID      string `json:"brand_id"`
		BrandName    string `json:"brand_name"`
		LegalName    string `json:"legal_name"`
		Address      string `json:"address"`
		SupportPhone string `json:"support_phone"`
		SupportEmail string `json:"support_email"`
		Website      string `json:"website"`
		Note         string `json:"note"`
		Logo         []byte `json:"logo"`
		Reason       string `json:"reason"`
	}
	if !decode(w, r, &b) {
		return
	}
	brand := orOwnBrand(b.BrandID, r)
	if !ids(w, map[string]string{"brand_id": brand}) {
		return
	}
	d, err := h.uc.PublishBillDetails(r.Context(), dom.BillDetails{TenantID: tenantID(r), BrandID: brand, BrandName: b.BrandName,
		LegalName: b.LegalName, Address: b.Address, SupportPhone: b.SupportPhone, SupportEmail: b.SupportEmail, Website: b.Website,
		Note: b.Note, Logo: b.Logo, Reason: b.Reason, PublishedBy: person(r)})
	reply(w, http.StatusCreated, d, err)
}

// BillPDF answers GET /v1/invoices/{id}/pdf.
func (h *RecurringHandler) BillPDF(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	pdf, number, err := h.uc.BillPDF(r.Context(), tenantID(r), id)
	writePDF(w, pdf, number, err)
}

// NotePDF answers GET /v1/invoices/{id}/credit-notes/{note_id}/pdf, and the same
// for debit notes.
func (h *RecurringHandler) NotePDF(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, note := r.PathValue("id"), r.PathValue("note_id")
		if !ids(w, map[string]string{"id": id, "note_id": note}) {
			return
		}
		pdf, number, err := h.uc.NotePDF(r.Context(), tenantID(r), id, kind, note)
		writePDF(w, pdf, number, err)
	}
}

// IssuedBillPDF answers GET /v1/issued-bills/{id}/pdf, for the service that
// emails the bill. A bill that is not issued, or was cancelled, is 404.
func (h *RecurringHandler) IssuedBillPDF(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	pdf, number, err := h.uc.IssuedBillPDF(r.Context(), tenantID(r), id)
	writePDF(w, pdf, number, err)
}

// IssuedCreditNotePDF answers GET /v1/issued-bills/{id}/credit-notes/{note_id}/pdf,
// for the service that emails it. A cancelled credit note is 404.
func (h *RecurringHandler) IssuedCreditNotePDF(w http.ResponseWriter, r *http.Request) {
	id, note := r.PathValue("id"), r.PathValue("note_id")
	if !ids(w, map[string]string{"id": id, "note_id": note}) {
		return
	}
	pdf, number, err := h.uc.IssuedCreditNotePDF(r.Context(), tenantID(r), id, note)
	writePDF(w, pdf, number, err)
}

// EmailBill answers POST /v1/invoices/{id}/email.
func (h *RecurringHandler) EmailBill(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	e, err := h.uc.EmailBill(r.Context(), tenantID(r), id, person(r))
	reply(w, http.StatusOK, e, err)
}

func writePDF(w http.ResponseWriter, pdf []byte, number string, err error) {
	if err != nil {
		writeRecurringError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", "inline; filename="+strconv.Quote(number+".pdf"))
	w.Header().Set("Cache-Control", "private, no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(pdf)
}

// BillHolder answers POST /v1/holder-lookups {by: BILL, value} with customer ids only.
func (h *RecurringHandler) BillHolder(w http.ResponseWriter, r *http.Request) {
	var req struct {
		By    string `json:"by"`
		Value string `json:"value"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil || req.By != "BILL" {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "by must be BILL, with a value")
		return
	}
	ids, err := h.uc.BillHolders(r.Context(), tenantID(r), req.Value)
	if ids == nil {
		ids = []string{}
	}
	reply(w, http.StatusOK, map[string]any{"customer_ids": ids}, err)
}

// CustomerRecord answers GET /v1/customer-records/{id}, for the customer page of
// customer-account, which checks the customer's identity first.
func (h *RecurringHandler) CustomerRecord(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	bills, list, err := h.uc.CustomerRecord(r.Context(), tenantID(r), id)
	plans := make([]dto.SubscriptionResponse, 0, len(list))
	for i := range list {
		plans = append(plans, subscriptionDTO(&list[i]))
	}
	reply(w, http.StatusOK, map[string]any{"bills": bills, "plans": plans}, err)
}

// LinePlan answers POST /v1/line-plans: the running plan of a line, null when
// there is none, and what a change to another plan would cost before tax.
func (h *RecurringHandler) LinePlan(w http.ResponseWriter, r *http.Request) {
	var req struct {
		CustomerID     string   `json:"customer_id"`
		LineReferences []string `json:"line_references"`
		ProductID      string   `json:"product_id"`
		PriceRuleID    string   `json:"price_rule_id"`
	}
	if !decode(w, r, &req) || !ids(w, map[string]string{"customer_id": req.CustomerID}) {
		return
	}
	if len(req.LineReferences) == 0 || (req.ProductID == "") != (req.PriceRuleID == "") {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "line_references is required, and product_id goes with price_rule_id")
		return
	}
	s, next, err := h.uc.LinePlan(r.Context(), tenantID(r), req.CustomerID, req.LineReferences, req.ProductID, req.PriceRuleID)
	out := map[string]any{"plan": nil, "new_plan": next, "suspended_for_missed_payment": false}
	if s != nil {
		out["plan"] = subscriptionDTO(s)
		out["suspended_for_missed_payment"] = s.Status == dom.SubSuspended && strings.HasPrefix(s.StatusReason, dom.MissedReasonPrefix)
	}
	reply(w, http.StatusOK, out, err)
}
