package http

import (
	"net/http"
	"strconv"

	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
)

// actionWriteOffPolicy changes whether a tenant's staff need a second person.
// Tenant admins have it. billing:write does not give it: someone who may write
// off a bill must not be able to switch their own check off.
const actionWriteOffPolicy = "billing:write-off-settings:manage"

// WriteOff answers POST /v1/invoices/{id}/write-offs: 201 when it is posted, 202
// when it waits for a second person.
func (h *RecurringHandler) WriteOff(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	var b struct {
		AmountMinorUnits *int64 `json:"amount_minor_units"`
		Reason           string `json:"reason"`
	}
	if !ok || !decode(w, r, &b) {
		return
	}
	var amount int64 // 0: everything still owed
	if b.AmountMinorUnits != nil {
		if amount = *b.AmountMinorUnits; amount <= 0 {
			writeError(w, http.StatusBadRequest, "INVALID_INPUT", "amount_minor_units must be above zero; leave it out to write off everything owed")
			return
		}
	}
	out, err := h.uc.WriteOff(r.Context(), tenantID(r), id, r.Header.Get("Idempotency-Key"), amount, b.Reason, person(r), isSuperAdmin(r))
	status := http.StatusCreated
	if err == nil && out.Status == dom.WriteOffPending {
		status = http.StatusAccepted
	}
	reply(w, status, out, err)
}

// DecideWriteOff answers POST /v1/write-offs/{id}/approve and /reject.
func (h *RecurringHandler) DecideWriteOff(approve bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(w, r)
		var b struct {
			Note string `json:"note"`
		}
		if !ok || !decode(w, r, &b) {
			return
		}
		out, err := h.uc.DecideWriteOff(r.Context(), tenantID(r), id, approve, b.Note, person(r), isSuperAdmin(r))
		reply(w, http.StatusOK, out, err)
	}
}

func (h *RecurringHandler) ListWriteOffs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, offset := 50, 0
	for name, n := range map[string]*int{"limit": &limit, "offset": &offset} {
		if v := q.Get(name); v != "" {
			var err error
			if *n, err = strconv.Atoi(v); err != nil {
				*n = -1
			}
		}
	}
	if limit < 1 || limit > 200 || offset < 0 {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "limit must be 1 to 200 and offset 0 or more")
		return
	}
	if !ids(w, map[string]string{"invoice_id": q.Get("invoice_id")}) {
		return
	}
	list, err := h.uc.WriteOffs(r.Context(), tenantID(r), q.Get("invoice_id"), q.Get("status"), limit, offset)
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
		SecondPersonRequired *bool  `json:"second_person_required"`
		Reason               string `json:"reason"`
	}
	if !decode(w, r, &b) {
		return
	}
	if b.SecondPersonRequired == nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "second_person_required must be true or false")
		return
	}
	s, err := h.uc.SaveWriteOffSettings(r.Context(), dom.WriteOffSettings{TenantID: tenantID(r), SecondPersonRequired: *b.SecondPersonRequired,
		UpdatedBy: person(r), Reason: b.Reason})
	reply(w, http.StatusOK, s, err)
}
