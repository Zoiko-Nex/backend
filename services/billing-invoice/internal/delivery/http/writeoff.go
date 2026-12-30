package http

import (
	"net/http"
	"time"

	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/usecase/recurring"
)

// actionWriteOffPolicy changes who may write off a tenant's bills.
// Tenant admins have it. billing:write does not give it: someone who may write
// off a bill must not be able to switch their own check off.
const actionWriteOffPolicy = "billing:write-off-settings:manage"

// WriteOff answers POST /v1/invoices/{id}/write-offs: 201 when it is posted, 202
// when it waits for a second person.
func (h *RecurringHandler) WriteOff(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	var b struct {
		AmountMinorUnits *int64 `json:"amount_minor_units"`
		AccountingDate   string `json:"accounting_date"`
		Reason           string `json:"reason"`
	}
	if !ok || !decode(w, r, &b) {
		return
	}
	amount, ok := optionalAmount(w, b.AmountMinorUnits, "write off everything owed")
	if !ok {
		return
	}
	q := writeOffRequest(r, b.AccountingDate, b.Reason)
	q.InvoiceID, q.Amount = id, amount
	out, err := h.uc.WriteOff(r.Context(), q)
	replyWriteOff(w, out, err)
}

// BillBalance answers GET /v1/invoices/{id}/balance.
func (h *RecurringHandler) BillBalance(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	out, err := h.uc.BillBalance(r.Context(), tenantID(r), id)
	reply(w, http.StatusOK, out, err)
}

// CorrectWriteOff answers POST /v1/write-offs/{id}/correct, with the same statuses.
func (h *RecurringHandler) CorrectWriteOff(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	var b struct {
		AccountingDate string `json:"accounting_date"`
		Reason         string `json:"reason"`
	}
	if !ok || !decode(w, r, &b) {
		return
	}
	out, err := h.uc.CorrectWriteOff(r.Context(), id, writeOffRequest(r, b.AccountingDate, b.Reason))
	replyWriteOff(w, out, err)
}

func writeOffRequest(r *http.Request, date, reason string) recurring.WriteOffRequest {
	return recurring.WriteOffRequest{TenantID: tenantID(r), Reference: r.Header.Get("Idempotency-Key"), AccountingDate: date,
		Reason: reason, Actor: person(r), SuperAdmin: isSuperAdmin(r)}
}

func replyWriteOff(w http.ResponseWriter, out *dom.WriteOff, err error) {
	status := http.StatusCreated
	if err == nil && out.Status == dom.WriteOffPending {
		status = http.StatusAccepted
	}
	reply(w, status, out, err)
}

// DecideWriteOff answers POST /v1/write-offs/{id}/approve and /reject.
func (h *RecurringHandler) DecideWriteOff(approve bool) http.HandlerFunc {
	return h.decide(func(r *http.Request, id, note string) (any, error) {
		return h.uc.DecideWriteOff(r.Context(), tenantID(r), id, approve, note, person(r), isSuperAdmin(r))
	})
}

func (h *RecurringHandler) ListWriteOffs(w http.ResponseWriter, r *http.Request) {
	invoice, status, limit, offset, ok := billPage(w, r)
	if !ok {
		return
	}
	list, err := h.uc.WriteOffs(r.Context(), tenantID(r), dom.WriteOffFilter{InvoiceID: invoice, Status: status,
		From: r.URL.Query().Get("from"), To: r.URL.Query().Get("to"), Limit: limit, Offset: offset})
	if list == nil {
		list = []dom.WriteOff{}
	}
	reply(w, http.StatusOK, map[string]any{"data": list}, err)
}

func (h *RecurringHandler) GetWriteOffSettings(w http.ResponseWriter, r *http.Request) {
	s, err := h.uc.WriteOffSettings(r.Context(), tenantID(r))
	reply(w, http.StatusOK, s, err)
}

func (h *RecurringHandler) SaveWriteOffSettings(w http.ResponseWriter, r *http.Request) {
	var b struct {
		ApprovalMode      string     `json:"approval_mode"`
		SuperAdminAllowed bool       `json:"super_admin_allowed"`
		SuperAdminUntil   *time.Time `json:"super_admin_until"`
		Reason            string     `json:"reason"`
	}
	if !decode(w, r, &b) {
		return
	}
	s, err := h.uc.SaveWriteOffSettings(r.Context(), dom.WriteOffSettings{TenantID: tenantID(r), ApprovalMode: b.ApprovalMode,
		SuperAdminAllowed: b.SuperAdminAllowed, SuperAdminUntil: b.SuperAdminUntil, UpdatedBy: person(r), Reason: b.Reason}, isSuperAdmin(r))
	reply(w, http.StatusOK, s, err)
}
