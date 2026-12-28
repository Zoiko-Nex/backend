package http

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/zoiko/zoikonex/packages/platform/authz"
	"zoikonex/finance-fabric-ledger/internal/domain/journal"
)

const (
	// actionPeriod closes and reopens months. finance:write does not give it.
	actionPeriod = "finance:period:manage"
	// ScopePeriodCheck lets a platform service ask whether a month is closed.
	ScopePeriodCheck = "platform:finance:period-check"
)

// ChangePeriod answers POST /v1/accounting-periods/{period}/close and /reopen.
func (h *HTTPHandler) ChangePeriod(closed bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if c := GetClaims(r.Context()); c == nil || c.IdentityType == "Machine" {
			respondError(w, r, http.StatusForbidden, "PERSON_REQUIRED", "Only a signed-in person may close or reopen a period.")
			return
		}
		var b struct {
			Reason string `json:"reason"`
		}
		if !decodeSmall(w, r, &b) {
			return
		}
		c, err := h.journalUC.ChangePeriod(r.Context(), journal.PeriodChange{TenantID: GetTenantID(r.Context()),
			Period: r.PathValue("period"), Closed: closed, Reason: b.Reason, ChangedBy: actorOf(r)})
		h.replyPeriod(w, r, c, err)
	}
}

func (h *HTTPHandler) ListPeriodChanges(w http.ResponseWriter, r *http.Request) {
	limit, offset := queryInt(r, "limit", 50), queryInt(r, "offset", 0)
	if limit < 1 || limit > 200 || offset < 0 {
		respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", "limit must be 1 to 200 and offset 0 or more.")
		return
	}
	list, err := h.journalUC.PeriodChanges(r.Context(), GetTenantID(r.Context()), r.URL.Query().Get("period"), limit, offset)
	if list == nil {
		list = []journal.PeriodChange{}
	}
	h.replyPeriod(w, r, map[string]any{"data": list}, err)
}

// CheckPeriod answers POST /v1/closed-period-checks, for platform services only.
func (h *HTTPHandler) CheckPeriod(w http.ResponseWriter, r *http.Request) {
	var tenant string
	allowed := false
	if c := GetClaims(r.Context()); c != nil {
		tenant, allowed = authz.ServiceTenant(c.PlatformTenant, c.IdentityType, c.Roles, ScopePeriodCheck, r.Header.Get("X-Tenant-ID"))
	}
	if !allowed {
		respondError(w, r, http.StatusForbidden, "FORBIDDEN", "requires a platform service identity with scope "+ScopePeriodCheck)
		return
	}
	var b struct {
		Period string `json:"period"`
	}
	if !decodeSmall(w, r, &b) {
		return
	}
	if tenant == "" {
		respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", "X-Tenant-ID must name the tenant the request is for.")
		return
	}
	closed, err := h.journalUC.PeriodClosed(r.Context(), tenant, b.Period)
	h.replyPeriod(w, r, map[string]bool{"closed": closed}, err)
}

func decodeSmall(w http.ResponseWriter, r *http.Request, into any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(into); err != nil {
		respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Failed to parse request body.")
		return false
	}
	return true
}

func (h *HTTPHandler) replyPeriod(w http.ResponseWriter, r *http.Request, body any, err error) {
	switch {
	case err == nil:
		h.respondJSON(w, http.StatusOK, body)
	case errors.Is(err, journal.ErrPeriodInvalid):
		respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", err.Error())
	case errors.Is(err, journal.ErrPeriodRequest):
		respondError(w, r, http.StatusConflict, "CONFLICT", err.Error())
	default:
		h.logger.ErrorContext(r.Context(), "accounting period", slog.String("error", err.Error()))
		respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "The request could not be completed.")
	}
}
