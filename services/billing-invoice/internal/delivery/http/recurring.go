package http

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/zoiko/zoikonex/packages/platform/authz"
	"github.com/zoiko/zoikonex/packages/platform/contextkeys"
	"github.com/zoiko/zoikonex/packages/platform/evidenceclient"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/delivery/http/dto"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/delivery/http/mapper"
	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
	uc "github.com/zoiko/zoikonex/services/billing-invoice/internal/usecase/recurring"
)

// RecurringHandler serves monthly billing: running plans, offers, bill runs and
// write-offs.
type RecurringHandler struct{ uc *uc.Usecase }

func NewRecurringHandler(u *uc.Usecase) *RecurringHandler { return &RecurringHandler{uc: u} }

func isSuperAdmin(r *http.Request) bool {
	c := GetClaims(r)
	return c != nil && authz.IsPlatformAdmin(c.PlatformTenant, c.Roles)
}

// ActForTenant lets a super admin name the tenant (and brand) they act for in
// X-Tenant-ID and X-Brand-ID. For anyone else those headers change nothing.
func ActForTenant(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			tenant, brand := normalizeID(r.Header.Get("X-Tenant-ID")), normalizeID(r.Header.Get("X-Brand-ID"))
			if tenant == "" || tenant == tenantID(r) || !isSuperAdmin(r) {
				next.ServeHTTP(w, r)
				return
			}
			if uuid.Validate(tenant) != nil || (brand != "" && uuid.Validate(brand) != nil) {
				writeError(w, http.StatusBadRequest, "INVALID_INPUT", "X-Tenant-ID and X-Brand-ID must be UUIDs")
				return
			}
			logger.Warn("super admin acts for a tenant", slog.String("audit_event", "billing.auth.tenant_override"),
				slog.String("subject", GetClaims(r).Sub), slog.String("tenant_id", tenant),
				slog.String("method", r.Method), slog.String("path", r.URL.Path))
			ctx := contextkeys.WithBrandID(contextkeys.WithTenantID(r.Context(), tenant), brand)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// ScopeUnpaidBills lets the missed-payment schedule read a tenant's unpaid
// bills: it runs by itself, so there is no tenant token.
const ScopeUnpaidBills = "platform:billing:unpaid"

// RequirePlatformService admits only a machine identity of the platform tenant
// holding exactly scope, and takes the tenant from X-Tenant-ID.
func RequirePlatformService(scope string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var tenant string
			allowed := false
			if c := GetClaims(r); c != nil {
				tenant, allowed = authz.ServiceTenant(c.PlatformTenant, c.IdentityType, c.Roles, scope, r.Header.Get("X-Tenant-ID"))
			}
			if !allowed {
				writeError(w, http.StatusForbidden, "FORBIDDEN", "requires a platform service identity with scope "+scope)
				return
			}
			if tenant == "" {
				writeError(w, http.StatusBadRequest, "INVALID_INPUT", "X-Tenant-ID must name the tenant the request is for")
				return
			}
			next.ServeHTTP(w, r.WithContext(contextkeys.WithBrandID(contextkeys.WithTenantID(r.Context(), tenant), "")))
		})
	}
}

// UnpaidBills answers a page of unpaid bills. The caller asks again with after
// set to the last invoice_id until the page is empty.
func (h *RecurringHandler) UnpaidBills(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	brand, invoice, after := normalizeID(q.Get("brand_id")), q.Get("invoice_id"), q.Get("after")
	if !ids(w, map[string]string{"brand_id": brand, "invoice_id": invoice, "after": after}) {
		return
	}
	bills, err := h.uc.UnpaidBills(r.Context(), tenantID(r), brand, invoice, after)
	if bills == nil {
		bills = []dom.UnpaidBill{}
	}
	reply(w, http.StatusOK, map[string]any{"bills": bills}, err)
}

// RequireSuperAdmin admits only a super admin of the platform tenant.
func RequireSuperAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isSuperAdmin(r) {
			writeError(w, http.StatusForbidden, "SUPER_ADMIN_ONLY", "only a super admin can write off a bill")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// person is who is asking, or "" for a machine identity: approvals are a
// person's decision.
func person(r *http.Request) string {
	if c := GetClaims(r); c != nil && c.IdentityType != "Machine" {
		return c.Sub
	}
	return ""
}

func subject(r *http.Request) string {
	if c := GetClaims(r); c != nil {
		return c.Sub
	}
	return ""
}

func decode(w http.ResponseWriter, r *http.Request, into any) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	d.DisallowUnknownFields()
	if err := d.Decode(into); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid body: "+err.Error())
		return false
	}
	return true
}

// ids checks that the named values are UUIDs, so a typing mistake is a 400 and
// not a database error. An empty value is left to the usecase.
func ids(w http.ResponseWriter, values map[string]string) bool {
	for name, v := range values {
		if v != "" && uuid.Validate(v) != nil {
			writeError(w, http.StatusBadRequest, "INVALID_INPUT", name+" must be a UUID")
			return false
		}
	}
	return true
}

func pathID(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := r.PathValue("id")
	return id, ids(w, map[string]string{"id": id})
}

func reply(w http.ResponseWriter, status int, body any, err error) {
	if err != nil {
		writeRecurringError(w, err)
		return
	}
	writeJSON(w, status, body)
}

func writeRecurringError(w http.ResponseWriter, err error) {
	for _, m := range []struct {
		err    error
		status int
		code   string
	}{
		{dom.ErrNotFound, http.StatusNotFound, "NOT_FOUND"},
		{dom.ErrInvalid, http.StatusBadRequest, "INVALID_INPUT"},
		{dom.ErrIdentityRequired, http.StatusForbidden, "PERSON_REQUIRED"},
		{dom.ErrSelfApproval, http.StatusForbidden, "SELF_APPROVAL"},
		{dom.ErrVersionConflict, http.StatusConflict, "VERSION_CONFLICT"},
		{dom.ErrConflict, http.StatusConflict, "CONFLICT"},
		{dom.ErrRunNotReady, http.StatusConflict, "RUN_NOT_READY"},
		{dom.ErrNotEnabled, http.StatusConflict, "MONTHLY_BILLING_OFF"},
		{dom.ErrNotEligible, http.StatusUnprocessableEntity, "NOT_ELIGIBLE"},
		{dom.ErrPriceUnusable, http.StatusUnprocessableEntity, "PRICE_UNUSABLE"},
		{dom.ErrCatalogue, http.StatusServiceUnavailable, "CATALOGUE_UNAVAILABLE"},
		{dom.ErrNotConfigured, http.StatusServiceUnavailable, "MONTHLY_BILLING_NOT_CONFIGURED"},
		{evidenceclient.ErrUnavailable, http.StatusServiceUnavailable, "EVIDENCE_UNAVAILABLE"},
	} {
		if errors.Is(err, m.err) {
			writeError(w, m.status, m.code, err.Error())
			return
		}
	}
	writeMappedError(w, err)
}

// ─── Running plans ───────────────────────────────────────────────────────────

func subscriptionDTO(s *dom.Subscription) dto.SubscriptionResponse {
	return dto.SubscriptionResponse{ID: s.ID, BrandID: s.BrandID, AccountID: s.AccountID, CustomerID: s.CustomerID,
		LineReference: s.LineReference, ProductID: s.ProductID, PriceRuleID: s.PriceRuleID, PlanName: s.PlanName,
		AmountMinorUnits: s.AmountMinorUnits, CurrencyCode: s.CurrencyCode, Status: s.Status, StatusReason: s.StatusReason,
		StartedOn: s.StartedOn.Format(time.DateOnly), NextBillOn: s.NextBillOn.Format(time.DateOnly), CancelledAt: s.CancelledAt}
}

func replyPlan(w http.ResponseWriter, status int, s *dom.Subscription, err error) {
	if err != nil {
		writeRecurringError(w, err)
		return
	}
	writeJSON(w, status, subscriptionDTO(s))
}

func orOwnBrand(brand string, r *http.Request) string {
	if brand == "" {
		return brandID(r)
	}
	return normalizeID(brand)
}

// GET /v1/signup-quotes?brand_id=&product_id=&price_rule_id=
func (h *RecurringHandler) SignupQuote(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	brand, product, rule := orOwnBrand(q.Get("brand_id"), r), q.Get("product_id"), q.Get("price_rule_id")
	if brand == "" || product == "" || rule == "" {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "brand_id, product_id and price_rule_id are required")
		return
	}
	if !ids(w, map[string]string{"brand_id": brand, "product_id": product, "price_rule_id": rule}) {
		return
	}
	out, err := h.uc.SignupQuote(r.Context(), tenantID(r), brand, product, rule)
	reply(w, http.StatusOK, out, err)
}

// POST /v1/subscriptions
func (h *RecurringHandler) StartPlan(w http.ResponseWriter, r *http.Request) {
	var b struct {
		BrandID       string `json:"brand_id"`
		AccountID     string `json:"account_id"`
		CustomerID    string `json:"customer_id"`
		LineReference string `json:"line_reference"`
		ProductID     string `json:"product_id"`
		PriceRuleID   string `json:"price_rule_id"`
	}
	if !decode(w, r, &b) {
		return
	}
	b.BrandID = orOwnBrand(b.BrandID, r)
	if !ids(w, map[string]string{"brand_id": b.BrandID, "account_id": b.AccountID, "customer_id": b.CustomerID,
		"product_id": b.ProductID, "price_rule_id": b.PriceRuleID}) {
		return
	}
	s, err := h.uc.StartPlan(r.Context(), uc.Start{TenantID: tenantID(r), BrandID: b.BrandID, AccountID: b.AccountID,
		CustomerID: b.CustomerID, LineReference: b.LineReference, ProductID: b.ProductID, PriceRuleID: b.PriceRuleID, Actor: subject(r)})
	replyPlan(w, http.StatusCreated, s, err)
}

// GET /v1/subscriptions?account_id=
func (h *RecurringHandler) ListPlans(w http.ResponseWriter, r *http.Request) {
	account := r.URL.Query().Get("account_id")
	if !ids(w, map[string]string{"account_id": account}) {
		return
	}
	limit, offset := parsePagination(r)
	list, err := h.uc.Plans(r.Context(), tenantID(r), account, limit, offset)
	out := make([]dto.SubscriptionResponse, 0, len(list))
	for i := range list {
		out = append(out, subscriptionDTO(&list[i]))
	}
	reply(w, http.StatusOK, map[string]any{"data": out}, err)
}

// GET /v1/subscriptions/{id}
func (h *RecurringHandler) GetPlan(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	s, offers, err := h.uc.Plan(r.Context(), tenantID(r), id)
	if err != nil {
		writeRecurringError(w, err)
		return
	}
	out := subscriptionDTO(s)
	out.Offers = offers
	writeJSON(w, http.StatusOK, out)
}

// POST /v1/subscriptions/{id}/change-plan
func (h *RecurringHandler) ChangePlan(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	var b struct {
		ProductID   string `json:"product_id"`
		PriceRuleID string `json:"price_rule_id"`
	}
	if !ok || !decode(w, r, &b) {
		return
	}
	if b.ProductID == "" || b.PriceRuleID == "" {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "product_id and price_rule_id are required")
		return
	}
	if !ids(w, map[string]string{"product_id": b.ProductID, "price_rule_id": b.PriceRuleID}) {
		return
	}
	s, err := h.uc.ChangePlan(r.Context(), tenantID(r), id, b.ProductID, b.PriceRuleID, subject(r))
	replyPlan(w, http.StatusOK, s, err)
}

// PlanStatus serves POST /v1/subscriptions/{id}/suspend, /resume and /cancel.
func (h *RecurringHandler) PlanStatus(to string) http.HandlerFunc {
	do := map[string]func(*http.Request, string, string) (*dom.Subscription, error){
		"suspend": func(r *http.Request, id, why string) (*dom.Subscription, error) {
			return h.uc.Suspend(r.Context(), tenantID(r), id, why, subject(r))
		},
		"resume": func(r *http.Request, id, why string) (*dom.Subscription, error) {
			return h.uc.Resume(r.Context(), tenantID(r), id, why, subject(r))
		},
		"cancel": func(r *http.Request, id, why string) (*dom.Subscription, error) {
			return h.uc.Cancel(r.Context(), tenantID(r), id, why, subject(r))
		},
	}[to]
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(w, r)
		var b struct {
			Reason string `json:"reason"`
		}
		if !ok || !decode(w, r, &b) {
			return
		}
		s, err := do(r, id, b.Reason)
		replyPlan(w, http.StatusOK, s, err)
	}
}

// ─── Offers ──────────────────────────────────────────────────────────────────

// POST /v1/subscriptions/{id}/promotions
func (h *RecurringHandler) Enrol(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	var b struct {
		PromotionID string `json:"promotion_id"`
	}
	if !ok || !decode(w, r, &b) {
		return
	}
	if uuid.Validate(b.PromotionID) != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "promotion_id must be a UUID")
		return
	}
	list, err := h.uc.Enrol(r.Context(), tenantID(r), id, b.PromotionID, subject(r))
	reply(w, http.StatusCreated, map[string]any{"data": list}, err)
}

// POST /v1/promotions
func (h *RecurringHandler) CreatePromotion(w http.ResponseWriter, r *http.Request) {
	var b dto.PromotionRequest
	if !decode(w, r, &b) {
		return
	}
	brand := orOwnBrand(b.BrandID, r)
	if !ids(w, map[string]string{"brand_id": brand}) {
		return
	}
	for _, p := range b.ProductIDs {
		if uuid.Validate(p) != nil {
			writeError(w, http.StatusBadRequest, "INVALID_INPUT", "product_ids must be UUIDs")
			return
		}
	}
	p, err := h.uc.CreatePromotion(r.Context(), dom.Promotion{TenantID: tenantID(r), BrandID: brand, Code: b.Code, Name: b.Name,
		PercentBps: b.PercentBps, MaxPaidCycles: b.MaxPaidCycles, ProductIDs: b.ProductIDs, Combinable: b.Combinable,
		EnrolFrom: b.EnrolFrom, EnrolUntil: b.EnrolUntil, TermsReference: b.TermsReference, CreatedBy: subject(r)})
	reply(w, http.StatusCreated, p, err)
}

// GET /v1/promotions
func (h *RecurringHandler) ListPromotions(w http.ResponseWriter, r *http.Request) {
	list, err := h.uc.Promotions(r.Context(), tenantID(r))
	reply(w, http.StatusOK, map[string]any{"data": list}, err)
}

// POST /v1/promotions/{id}/approve
func (h *RecurringHandler) ApprovePromotion(w http.ResponseWriter, r *http.Request) {
	if id, ok := pathID(w, r); ok {
		p, err := h.uc.ApprovePromotion(r.Context(), tenantID(r), id, person(r), isSuperAdmin(r))
		reply(w, http.StatusOK, p, err)
	}
}

// POST /v1/promotions/{id}/close
func (h *RecurringHandler) ClosePromotion(w http.ResponseWriter, r *http.Request) {
	if id, ok := pathID(w, r); ok {
		p, err := h.uc.ClosePromotion(r.Context(), tenantID(r), id)
		reply(w, http.StatusOK, p, err)
	}
}

// ─── Settings and bill runs ──────────────────────────────────────────────────

// GET /v1/billing-settings?brand_id=
func (h *RecurringHandler) GetSettings(w http.ResponseWriter, r *http.Request) {
	brand := orOwnBrand(r.URL.Query().Get("brand_id"), r)
	if uuid.Validate(brand) != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "brand_id must be a UUID")
		return
	}
	s, err := h.uc.Settings(r.Context(), tenantID(r), brand)
	reply(w, http.StatusOK, s, err)
}

// POST /v1/billing-settings
func (h *RecurringHandler) SaveSettings(w http.ResponseWriter, r *http.Request) {
	var b struct {
		BrandID   string `json:"brand_id"`
		Timezone  string `json:"timezone"`
		Enabled   bool   `json:"enabled"`
		AutoIssue bool   `json:"auto_issue"`
		Reason    string `json:"reason"`
	}
	if !decode(w, r, &b) {
		return
	}
	brand := orOwnBrand(b.BrandID, r)
	if !ids(w, map[string]string{"brand_id": brand}) {
		return
	}
	s, err := h.uc.SaveSettings(r.Context(), dom.Settings{TenantID: tenantID(r), BrandID: brand, Timezone: b.Timezone,
		Enabled: b.Enabled, AutoIssue: b.AutoIssue, Reason: b.Reason, ApprovedBy: person(r)})
	reply(w, http.StatusOK, s, err)
}

// GET /v1/bill-runs?brand_id=
func (h *RecurringHandler) ListRuns(w http.ResponseWriter, r *http.Request) {
	brand := normalizeID(r.URL.Query().Get("brand_id"))
	if !ids(w, map[string]string{"brand_id": brand}) {
		return
	}
	list, err := h.uc.Runs(r.Context(), tenantID(r), brand)
	reply(w, http.StatusOK, map[string]any{"data": list}, err)
}

// GET /v1/bill-runs/{id}
func (h *RecurringHandler) GetRun(w http.ResponseWriter, r *http.Request) {
	if id, ok := pathID(w, r); ok {
		run, err := h.uc.Run(r.Context(), tenantID(r), id)
		reply(w, http.StatusOK, run, err)
	}
}

// POST /v1/bill-runs asks for a pass now instead of at the next hour.
func (h *RecurringHandler) RequestRun(w http.ResponseWriter, r *http.Request) {
	var b struct {
		BrandID string `json:"brand_id"`
	}
	if !decode(w, r, &b) {
		return
	}
	brand := orOwnBrand(b.BrandID, r)
	if uuid.Validate(brand) != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "brand_id must be a UUID")
		return
	}
	err := h.uc.Request(r.Context(), tenantID(r), brand)
	reply(w, http.StatusAccepted, map[string]string{"status": "REQUESTED"}, err)
}

// POST /v1/bill-runs/{id}/approve
func (h *RecurringHandler) ApproveRun(w http.ResponseWriter, r *http.Request) {
	if id, ok := pathID(w, r); ok {
		run, err := h.uc.ApproveRun(r.Context(), tenantID(r), id, person(r))
		reply(w, http.StatusOK, run, err)
	}
}

// POST /v1/invoices/{id}/write-offs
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
	inv, err := h.uc.WriteOff(r.Context(), tenantID(r), id, r.Header.Get("Idempotency-Key"), amount, b.Reason, person(r))
	if err != nil {
		writeRecurringError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, mapper.ToInvoiceResponse(inv))
}
