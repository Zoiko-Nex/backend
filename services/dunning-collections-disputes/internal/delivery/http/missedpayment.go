package http

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"time"

	"github.com/zoiko/zoikonex/packages/platform/authz"
	"github.com/zoiko/zoikonex/packages/platform/evidenceclient"
	dom "zoikonex/dunning-collections-disputes/internal/domain/missedpayment"
	uc "zoikonex/dunning-collections-disputes/internal/usecase/missedpayment"
)

// MissedPaymentHandler serves the missed-payment schedule (backend #227).
type MissedPaymentHandler struct {
	logger *slog.Logger
	uc     *uc.Usecase
}

func NewMissedPaymentHandler(logger *slog.Logger, u *uc.Usecase) *MissedPaymentHandler {
	return &MissedPaymentHandler{logger: logger, uc: u}
}

func (h *MissedPaymentHandler) routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/missed-payment-settings", h.getSettings)
	mux.HandleFunc("POST /v1/missed-payment-settings", h.person(h.saveSettings))
	mux.Handle("GET /v1/missed-payments", customerRecords(h.logger)(http.HandlerFunc(h.list)))
	mux.HandleFunc("POST /v1/missed-payments/{id}/warning", h.person(h.warning))
	mux.HandleFunc("POST /v1/missed-payment-steps/{id}/start", h.person(h.start))
	mux.HandleFunc("POST /v1/missed-payment-steps/{id}/release", h.person(h.release))
	mux.HandleFunc("POST /v1/missed-payment-steps/{id}/finish", h.person(h.finish))
}

// ScopeDisputeCheck lets billing ask whether a bill is disputed.
const ScopeDisputeCheck = "platform:dunning:dispute-check"

// checkDispute answers POST /v1/open-dispute-checks, for platform services only.
func (h *MissedPaymentHandler) checkDispute(w http.ResponseWriter, r *http.Request) {
	var tenant string
	allowed := false
	if c := GetClaims(r.Context()); c != nil {
		tenant, allowed = authz.ServiceTenant(c.PlatformTenant, c.IdentityType, c.Roles, ScopeDisputeCheck, r.Header.Get("X-Tenant-ID"))
	}
	if !allowed {
		respondError(w, r, http.StatusForbidden, "FORBIDDEN", "requires a platform service identity with scope "+ScopeDisputeCheck)
		return
	}
	var req struct {
		InvoiceID string `json:"invoice_id"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil || tenant == "" || !uuidPattern.MatchString(req.InvoiceID) {
		respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", "X-Tenant-ID and an invoice_id, a UUID, are required.")
		return
	}
	open, err := h.uc.Disputed(r.Context(), tenant, req.InvoiceID)
	h.reply(w, r, map[string]bool{"open": open}, err)
}

var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

func (h *MissedPaymentHandler) reply(w http.ResponseWriter, r *http.Request, body any, err error) {
	if err == nil {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(body)
		return
	}
	for _, m := range []struct {
		err    error
		status int
		code   string
	}{
		{dom.ErrInvalid, http.StatusBadRequest, "INVALID_INPUT"},
		{dom.ErrNotFound, http.StatusNotFound, "NOT_FOUND"},
		{dom.ErrHeld, http.StatusConflict, "ON_HOLD"},
		{dom.ErrConflict, http.StatusConflict, "CONFLICT"},
		{errPersonRequired, http.StatusForbidden, "PERSON_REQUIRED"},
		{dom.ErrNotConfigured, http.StatusServiceUnavailable, "NOT_CONFIGURED"},
		{dom.ErrUnchecked, http.StatusServiceUnavailable, "CHECK_UNAVAILABLE"},
		{evidenceclient.ErrUnavailable, http.StatusServiceUnavailable, "EVIDENCE_UNAVAILABLE"},
	} {
		if errors.Is(err, m.err) {
			respondError(w, r, m.status, m.code, err.Error())
			return
		}
	}
	h.logger.ErrorContext(r.Context(), "missed payments", slog.String("error", err.Error()))
	respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "The request could not be completed.")
}

var errPersonRequired = errors.New("only a signed-in person may do this")

// person refuses service accounts: these decisions are recorded as someone's.
func (h *MissedPaymentHandler) person(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if c := GetClaims(r.Context()); c == nil || c.IdentityType == "Machine" {
			h.reply(w, r, nil, errPersonRequired)
			return
		}
		next(w, r)
	}
}

func read(w http.ResponseWriter, r *http.Request, into any) error {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	d.DisallowUnknownFields()
	if err := d.Decode(into); err != nil {
		return dom.Invalid("body: %v", err)
	}
	return nil
}

// brand is the one asked for, or the token's own.
func brand(r *http.Request, asked string) (string, error) {
	if asked == "" {
		asked = GetBrandID(r.Context())
	}
	asked = normalizeID(asked)
	if !uuidPattern.MatchString(asked) {
		return "", dom.Invalid("brand_id must be a UUID")
	}
	return asked, nil
}

type settingsJSON struct {
	BrandID    string `json:"brand_id"`
	Timezone   string `json:"timezone"`
	Enabled    bool   `json:"enabled"`
	StartsOn   string `json:"starts_on,omitempty"`
	WarnDay    int    `json:"warn_day"`
	RetryDays  []int  `json:"retry_days"`
	SuspendDay int    `json:"suspend_day"`
	CancelDay  int    `json:"cancel_day"`
	ApprovedBy string `json:"approved_by"`
	Reason     string `json:"reason"`
	Version    int    `json:"version"`
	// Ready is false when this server cannot run the schedule: the service
	// account or the Evidence Ledger is not configured.
	Ready bool `json:"ready"`
}

func date(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.Format(time.DateOnly)
}

func (h *MissedPaymentHandler) settingsBody(s *dom.Settings) any {
	if s == nil {
		return nil
	}
	return settingsJSON{BrandID: s.BrandID, Timezone: s.Timezone, Enabled: s.Enabled, StartsOn: date(s.StartsOn), WarnDay: s.WarnDay, RetryDays: s.RetryDays,
		SuspendDay: s.SuspendDay, CancelDay: s.CancelDay, ApprovedBy: s.ApprovedBy, Reason: s.Reason, Version: s.Version, Ready: h.uc.Ready()}
}

func (h *MissedPaymentHandler) getSettings(w http.ResponseWriter, r *http.Request) {
	id, err := brand(r, r.URL.Query().Get("brand_id"))
	var s *dom.Settings
	if err == nil {
		s, err = h.uc.Settings(r.Context(), GetTenantID(r.Context()), id)
	}
	h.reply(w, r, h.settingsBody(s), err)
}

// saveSettings: days left out are the default schedule.
func (h *MissedPaymentHandler) saveSettings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		BrandID    string `json:"brand_id"`
		Timezone   string `json:"timezone"`
		Enabled    bool   `json:"enabled"`
		WarnDay    *int   `json:"warn_day"`
		RetryDays  *[]int `json:"retry_days"`
		SuspendDay *int   `json:"suspend_day"`
		CancelDay  *int   `json:"cancel_day"`
		Reason     string `json:"reason"`
	}
	err := read(w, r, &req)
	if err == nil {
		req.BrandID, err = brand(r, req.BrandID)
	}
	if err != nil {
		h.reply(w, r, nil, err)
		return
	}
	days := dom.DefaultSchedule
	if req.WarnDay != nil {
		days.WarnDay = *req.WarnDay
	}
	if req.RetryDays != nil {
		days.RetryDays = *req.RetryDays
	}
	if req.SuspendDay != nil {
		days.SuspendDay = *req.SuspendDay
	}
	if req.CancelDay != nil {
		days.CancelDay = *req.CancelDay
	}
	s, err := h.uc.SaveSettings(r.Context(), dom.Settings{TenantID: GetTenantID(r.Context()), BrandID: req.BrandID, Timezone: req.Timezone,
		Enabled: req.Enabled, Schedule: days, ApprovedBy: actorOf(r), Reason: req.Reason})
	h.reply(w, r, h.settingsBody(s), err)
}

type stepJSON struct {
	ID               string     `json:"step_id"`
	Kind             string     `json:"kind"`
	Day              int        `json:"day,omitempty"`
	DueOn            string     `json:"due_on"`
	Status           string     `json:"status"`
	Note             string     `json:"note,omitempty"`
	CarrierReference string     `json:"carrier_reference,omitempty"`
	StartedBy        string     `json:"started_by,omitempty"`
	StartedAt        *time.Time `json:"started_at,omitempty"`
	DoneBy           string     `json:"done_by,omitempty"`
	DoneAt           *time.Time `json:"done_at,omitempty"`
	EvidenceID       string     `json:"evidence_id,omitempty"`
	// Notice is the message that told the customer about the finished step.
	Notice *noticeJSON `json:"notice,omitempty"`
}

// noticeJSON: ACCEPTED means the mail server took the message, not that the
// customer has it. The full log is in customer-account under message_id.
type noticeJSON struct {
	MessageID string `json:"message_id,omitempty"`
	Status    string `json:"status"`
	Reason    string `json:"reason,omitempty"`
}

type warningJSON struct {
	noticeJSON
	WarnedOn  string `json:"warned_on,omitempty"`
	WarnedBy  string `json:"warned_by,omitempty"`
	WarnedHow string `json:"warned_how,omitempty"`
}

type caseJSON struct {
	ID            string      `json:"missed_payment_id"`
	BrandID       string      `json:"brand_id"`
	InvoiceID     string      `json:"invoice_id"`
	InvoiceNumber string      `json:"invoice_number"`
	AccountID     string      `json:"account_id"`
	CustomerID    string      `json:"customer_id"`
	Outstanding   int64       `json:"outstanding_minor_units"`
	CurrencyCode  string      `json:"currency_code"`
	Plans         []dom.Plan  `json:"plans"`
	DayZero       string      `json:"day_zero"`
	WarnDay       int         `json:"warn_day"`
	RetryDays     []int       `json:"retry_days"`
	SuspendDay    int         `json:"suspend_day"`
	CancelDay     int         `json:"cancel_day"`
	Status        string      `json:"status"`
	Hold          string      `json:"hold"`
	Warning       warningJSON `json:"warning"`
	LateFee       lateFeeJSON `json:"late_fee"`
	SuspendOn     string      `json:"suspend_on,omitempty"`
	SuspendedOn   string      `json:"suspended_on,omitempty"`
	CancelOn      string      `json:"cancel_on,omitempty"`
	PaidAt        *time.Time  `json:"paid_at,omitempty"`
	ClosedAt      *time.Time  `json:"closed_at,omitempty"`
	Steps         []stepJSON  `json:"steps"`
}

type lateFeeJSON struct {
	AskedOn string `json:"asked_on,omitempty"`
	Reason  string `json:"reason,omitempty"`
	ID      string `json:"fee_charge_id,omitempty"`
	Amount  int64  `json:"amount_minor_units,omitempty"`
}

func caseBody(c *dom.Case) any {
	if c == nil {
		return nil
	}
	out := caseJSON{ID: c.ID, BrandID: c.BrandID, InvoiceID: c.InvoiceID, InvoiceNumber: c.InvoiceNumber, AccountID: c.AccountID,
		CustomerID: c.CustomerID, Outstanding: c.Outstanding, CurrencyCode: c.CurrencyCode, Plans: c.Plans, DayZero: date(&c.DayZero),
		Warning: warningJSON{noticeJSON{c.Warning.MessageID, c.Warning.Status, c.Warning.Reason}, date(c.Warning.On), c.Warning.By, c.Warning.How},
		LateFee: lateFeeJSON{date(c.LateFee.AskedOn), c.LateFee.Reason, c.LateFee.ID, c.LateFee.Amount},
		WarnDay: c.WarnDay, RetryDays: c.RetryDays, SuspendDay: c.SuspendDay, CancelDay: c.CancelDay, Status: c.Status, Hold: c.Hold,
		SuspendedOn: date(c.SuspendedOn), PaidAt: c.PaidAt, ClosedAt: c.ClosedAt, Steps: []stepJSON{}}
	if c.Status == dom.Open && c.Warning.On != nil {
		on := c.SuspendOn(*c.Warning.On)
		out.SuspendOn = date(&on)
	}
	if c.Status == dom.Suspended && c.PaidAt == nil {
		on := c.CancelOn()
		out.CancelOn = date(&on)
	}
	for _, s := range c.Steps {
		var notice *noticeJSON
		if s.NoticeStatus != "" {
			notice = &noticeJSON{s.NoticeMessageID, s.NoticeStatus, s.NoticeReason}
		}
		out.Steps = append(out.Steps, stepJSON{Notice: notice, ID: s.ID, Kind: s.Kind, Day: s.Day, DueOn: date(&s.DueOn), Status: s.Status, Note: s.Note,
			CarrierReference: s.CarrierReference, StartedBy: s.StartedBy, StartedAt: s.StartedAt, DoneBy: s.DoneBy, DoneAt: s.DoneAt, EvidenceID: s.EvidenceID})
	}
	return out
}

func (h *MissedPaymentHandler) list(w http.ResponseWriter, r *http.Request) {
	id := normalizeID(r.URL.Query().Get("brand_id"))
	limit, offset := queryInt(r, "limit", 50), queryInt(r, "offset", 0)
	if (id != "" && !uuidPattern.MatchString(id)) || limit < 1 || limit > 200 || offset < 0 {
		h.reply(w, r, nil, dom.Invalid("brand_id must be a UUID, limit 1 to 200 and offset 0 or more"))
		return
	}
	cases, err := h.uc.List(r.Context(), GetTenantID(r.Context()), id, r.URL.Query().Get("status"), limit, offset)
	out := make([]any, len(cases))
	for i := range cases {
		out[i] = caseBody(&cases[i])
	}
	h.reply(w, r, map[string]any{"missed_payments": out, "count": len(out)}, err)
}

func stepID(r *http.Request) (string, error) {
	id := r.PathValue("id")
	if !uuidPattern.MatchString(id) {
		return "", dom.Invalid("the step id must be a UUID")
	}
	return id, nil
}

func (h *MissedPaymentHandler) warning(w http.ResponseWriter, r *http.Request) {
	var req struct {
		How string `json:"how"`
	}
	id := r.PathValue("id")
	var err error
	if !uuidPattern.MatchString(id) {
		err = dom.Invalid("the missed payment id must be a UUID")
	} else {
		err = read(w, r, &req)
	}
	var c *dom.Case
	if err == nil {
		c, err = h.uc.RecordWarning(r.Context(), GetTenantID(r.Context()), id, req.How, actorOf(r))
	}
	h.reply(w, r, caseBody(c), err)
}

func (h *MissedPaymentHandler) start(w http.ResponseWriter, r *http.Request) {
	id, err := stepID(r)
	var c *dom.Case
	if err == nil {
		c, err = h.uc.Begin(r.Context(), GetTenantID(r.Context()), id, actorOf(r))
	}
	h.reply(w, r, caseBody(c), err)
}

func (h *MissedPaymentHandler) release(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Reason string `json:"reason"`
	}
	id, err := stepID(r)
	if err == nil {
		err = read(w, r, &req)
	}
	var c *dom.Case
	if err == nil {
		c, err = h.uc.Release(r.Context(), GetTenantID(r.Context()), id, req.Reason, actorOf(r))
	}
	h.reply(w, r, caseBody(c), err)
}

func (h *MissedPaymentHandler) finish(w http.ResponseWriter, r *http.Request) {
	var req struct {
		CarrierReference string `json:"carrier_reference"`
	}
	id, err := stepID(r)
	if err == nil {
		err = read(w, r, &req)
	}
	var c *dom.Case
	if err == nil {
		c, err = h.uc.Finish(r.Context(), GetTenantID(r.Context()), id, req.CarrierReference, actorOf(r))
	}
	h.reply(w, r, caseBody(c), err)
}
