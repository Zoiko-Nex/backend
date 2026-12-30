package http

import (
	"net/http"
	"strconv"
)

// What write-offs and refunds share: an amount that may be left out, a decision
// with a note, and a filtered page.

// optionalAmount is 0 when the caller sent none. all says what that then means.
func optionalAmount(w http.ResponseWriter, sent *int64, all string) (int64, bool) {
	if sent == nil {
		return 0, true
	}
	if *sent <= 0 {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "amount_minor_units must be above zero; leave it out to "+all)
		return 0, false
	}
	return *sent, true
}

func (h *RecurringHandler) decide(do func(r *http.Request, id, note string) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(w, r)
		var b struct {
			Note string `json:"note"`
		}
		if !ok || !decode(w, r, &b) {
			return
		}
		out, err := do(r, id, b.Note)
		reply(w, http.StatusOK, out, err)
	}
}

func billPage(w http.ResponseWriter, r *http.Request) (invoice, status string, limit, offset int, ok bool) {
	q := r.URL.Query()
	limit = 50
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
	invoice, status = q.Get("invoice_id"), q.Get("status")
	return invoice, status, limit, offset, ids(w, map[string]string{"invoice_id": invoice})
}
