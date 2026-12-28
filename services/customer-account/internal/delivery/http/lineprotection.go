package http

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"time"

	"github.com/zoiko/zoikonex/packages/platform/authz"

	dom "zoikonex/customer-account/internal/domain/lineprotection"
	"zoikonex/customer-account/internal/repository/postgres"
	lpUC "zoikonex/customer-account/internal/usecase/lineprotection"
)

// Service scopes, granted to integration-ecosystem's platform service account.
// ScopePortOutValidate asks for a port-out decision (relaying the MVNO-C host's
// validation); ScopeSIMChangeCheck asks whether a SIM change or a
// line cancellation may be sent.
const (
	ScopePortOutValidate = "platform:port-out:validate"
	ScopeSIMChangeCheck  = "platform:sim-change:check"
	// ScopeLineAlertContact reads the email to alert when a line's SMS alert
	// could not be delivered.
	ScopeLineAlertContact = "platform:line-alert:contact"
	// ScopeAccountHoldCheck asks whether an account may not be suspended or
	// cancelled for a missed payment (backend #227).
	ScopeAccountHoldCheck = "platform:account:hold-check"

	// Agent permissions, kept separate (D08 A2.4): registering a line, a new
	// PIN and resolving held requests need manage; turning a lock on needs
	// lock; turning one off needs unlock. Read is customer:line-protection:read.
	ScopeLineManage = "customer:line-protection:manage"
	ScopeLineLock   = "customer:line-protection:lock"
	ScopeLineUnlock = "customer:line-protection:unlock"

	// ScopeSafeConnections opens Safe Connections cases and alert holds. It
	// must be granted by name (RequireExplicitScope): tenant and platform
	// admins and wildcard roles do not have it. Grant it only to trained,
	// restricted handlers; customer:line-protection:read does not show holds.
	ScopeSafeConnections = "customer:safe-connections:manage"
)

var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// RequirePlatformService admits only a machine identity of the platform tenant
// holding exactly scope, and takes the tenant the request is for from
// X-Tenant-ID. Admin roles do not satisfy it: these decisions are not a
// person's call through these routes.
func RequirePlatformService(scope string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			c := GetClaims(r.Context())
			var tenant string
			allowed := false
			if c != nil {
				tenant, allowed = authz.ServiceTenant(c.PlatformTenant, c.IdentityType, c.Roles, scope, r.Header.Get("X-Tenant-ID"))
			}
			if !allowed {
				respondMiddlewareError(w, r, http.StatusForbidden, "FORBIDDEN", "Requires a platform service identity with scope "+scope+".")
				return
			}
			if tenant == "" {
				respondMiddlewareError(w, r, http.StatusBadRequest, "INVALID_INPUT", "X-Tenant-ID must name the tenant the request is for.")
				return
			}
			ctx := context.WithValue(r.Context(), postgres.TenantIDKey, tenant)
			ctx = context.WithValue(ctx, postgres.BrandIDKey, "")
			if crw, ok := w.(*customResponseWriter); ok {
				crw.ctx = ctx
			}
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func actorOf(ctx context.Context) string {
	if c := GetClaims(ctx); c != nil {
		if c.Email != "" {
			return c.Email
		}
		return c.Sub
	}
	return ""
}

type portOutValidationRequest struct {
	ConnectorID   string `json:"connector_id"`
	MSISDN        string `json:"msisdn"`
	AccountNumber string `json:"account_number"`
	PIN           string `json:"pin"`
	ZIP           string `json:"zip"`
	Name          string `json:"name"`
}

func decodeBody(w http.ResponseWriter, r *http.Request, v any) bool {
	return json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(v) == nil
}

func decisionResponse(d dom.Decision) map[string]any {
	return map[string]any{"code": d.Code, "reason": d.Reason, "review_status": d.Review, "request_id": d.RequestID}
}

// ValidatePortOut answers POST /v1/port-out-validations (service only). The
// response carries the code to give the host; it never echoes the PIN or
// account number.
func (h *HTTPHandler) ValidatePortOut(w http.ResponseWriter, r *http.Request) {
	var req portOutValidationRequest
	if !decodeBody(w, r, &req) {
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", "Body must be a JSON port-out validation request.")
		return
	}
	if req.ConnectorID != "" && !uuidPattern.MatchString(req.ConnectorID) {
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", "connector_id must be a UUID.")
		return
	}
	d, err := h.lineProtectionUC.ValidatePortOut(r.Context(), dom.PortOutRequest{
		TenantID: GetTenantID(r.Context()), ConnectorID: req.ConnectorID, MSISDN: req.MSISDN,
		AccountNumber: req.AccountNumber, PIN: req.PIN, ZIP: req.ZIP, Name: req.Name,
	})
	if err != nil {
		h.lineProtectionError(w, err)
		return
	}
	h.respondJSON(w, http.StatusOK, decisionResponse(d))
}

// CheckSIMChange answers POST /v1/sim-change-checks (service only): ALLOWED or
// DENIED, and why.
func (h *HTTPHandler) CheckSIMChange(w http.ResponseWriter, r *http.Request) {
	h.checkLine(w, r, h.lineProtectionUC.CheckSIMChange)
}

// CheckCancellation answers POST /v1/line-cancellation-checks (service only),
// the same question for a line cancellation.
func (h *HTTPHandler) CheckCancellation(w http.ResponseWriter, r *http.Request) {
	h.checkLine(w, r, h.lineProtectionUC.CheckCancellation)
}

func (h *HTTPHandler) checkLine(w http.ResponseWriter, r *http.Request, check func(context.Context, lpUC.LineCheck) (dom.Decision, error)) {
	var req struct {
		ConnectorID string `json:"connector_id"`
		MSISDN      string `json:"msisdn"`
	}
	if !decodeBody(w, r, &req) {
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", "Body must be JSON with the line's msisdn.")
		return
	}
	if req.ConnectorID != "" && !uuidPattern.MatchString(req.ConnectorID) {
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", "connector_id must be a UUID.")
		return
	}
	d, err := check(r.Context(), lpUC.LineCheck{
		TenantID: GetTenantID(r.Context()), ConnectorID: req.ConnectorID, MSISDN: req.MSISDN,
	})
	if err != nil {
		h.lineProtectionError(w, err)
		return
	}
	h.respondJSON(w, http.StatusOK, decisionResponse(d))
}

// LookupAlertContact answers POST /v1/line-alert-contact-lookups (service
// only): the verified email of the customer holding a line, used when the SMS
// alert about a port-out or SIM-change request could not be delivered. The
// number is in the body, not the URL, so it is not written to access logs.
func (h *HTTPHandler) LookupAlertContact(w http.ResponseWriter, r *http.Request) {
	var req struct {
		MSISDN string `json:"msisdn"`
	}
	if !decodeBody(w, r, &req) {
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", "Body must be JSON with the line's msisdn.")
		return
	}
	email, err := h.lineProtectionUC.AlertEmail(r.Context(), GetTenantID(r.Context()), req.MSISDN)
	if err != nil {
		h.lineProtectionError(w, err)
		return
	}
	h.respondJSON(w, http.StatusOK, map[string]string{"email": email})
}

// ConfirmSIMChange answers POST /v1/sim-change-checks/{id}/confirm (service
// only): the recheck right before the carrier call. Only ALLOWED lets it go.
func (h *HTTPHandler) ConfirmSIMChange(w http.ResponseWriter, r *http.Request) {
	h.confirmLine(w, r, h.lineProtectionUC.ConfirmSIMChange)
}

// ConfirmCancellation answers POST /v1/line-cancellation-checks/{id}/confirm
// (service only), the same recheck for a line cancellation.
func (h *HTTPHandler) ConfirmCancellation(w http.ResponseWriter, r *http.Request) {
	h.confirmLine(w, r, h.lineProtectionUC.ConfirmCancellation)
}

func (h *HTTPHandler) confirmLine(w http.ResponseWriter, r *http.Request, confirm func(ctx context.Context, tenantID, requestID string) (dom.Decision, error)) {
	id := r.PathValue("id")
	if !uuidPattern.MatchString(id) {
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", "The request id must be a UUID.")
		return
	}
	d, err := confirm(r.Context(), GetTenantID(r.Context()), id)
	if err != nil {
		h.lineProtectionError(w, err)
		return
	}
	h.respondJSON(w, http.StatusOK, decisionResponse(d))
}

// ListOpenProtectionRequests answers GET /v1/protection-requests?review_status=OPEN:
// the agent queue of held requests.
func (h *HTTPHandler) ListOpenProtectionRequests(w http.ResponseWriter, r *http.Request) {
	if s := r.URL.Query().Get("review_status"); s != "" && s != dom.ReviewOpen {
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", "Only review_status=OPEN can be listed.")
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("page_size"))
	list, err := h.lineProtectionUC.ListOpenRequests(r.Context(), GetTenantID(r.Context()), limit)
	if err != nil {
		h.lineProtectionError(w, err)
		return
	}
	out := make([]map[string]any, 0, len(list))
	for i := range list {
		out = append(out, requestResponse(&list[i]))
	}
	h.respondJSON(w, http.StatusOK, map[string]any{"data": out})
}

// ResolveProtectionRequest answers POST /v1/protection-requests/{id}/resolve.
func (h *HTTPHandler) ResolveProtectionRequest(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Note string `json:"note"`
	}
	if !decodeBody(w, r, &body) {
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", "Body must be JSON with a note.")
		return
	}
	v, err := h.lineProtectionUC.ResolveRequest(r.Context(), GetTenantID(r.Context()), r.PathValue("id"), body.Note, actorOf(r.Context()))
	if err != nil {
		h.lineProtectionError(w, err)
		return
	}
	h.respondJSON(w, http.StatusOK, requestResponse(v))
}

type lockBody struct {
	Locked bool   `json:"locked"`
	Reason string `json:"reason"`
}

// lockScopes lists the permissions a lock request needs: lock to turn one on,
// unlock to turn one off.
func lockScopes(locks ...*lockBody) []string {
	var need []string
	for _, b := range locks {
		if b == nil {
			continue
		}
		if b.Locked {
			need = append(need, ScopeLineLock)
		} else {
			need = append(need, ScopeLineUnlock)
		}
	}
	return need
}

// permitted answers 403 and returns false unless the caller holds every scope.
func (h *HTTPHandler) permitted(w http.ResponseWriter, r *http.Request, scopes []string) bool {
	claims := GetClaims(r.Context())
	for _, s := range scopes {
		if claims == nil || !authz.Allows(claims.Roles, s) {
			h.respondError(w, http.StatusForbidden, "UNAUTHORIZED", "Access denied – missing required permission: "+s)
			return false
		}
	}
	return true
}

func (b *lockBody) change() *lpUC.LockChange {
	if b == nil {
		return nil
	}
	return &lpUC.LockChange{Locked: b.Locked, Reason: b.Reason}
}

// CreateLineProtection answers POST /v1/accounts/{id}/line-protections.
func (h *HTTPHandler) CreateLineProtection(w http.ResponseWriter, r *http.Request) {
	var req struct {
		MSISDN        string    `json:"msisdn"`
		PIN           string    `json:"pin"`
		PortOutLock   *lockBody `json:"port_out_lock"`
		SIMChangeLock *lockBody `json:"sim_change_lock"`
	}
	if !decodeBody(w, r, &req) {
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", "Body must be JSON.")
		return
	}
	// A lock turned on at registration needs the lock permission; an off lock
	// at registration changes nothing.
	var onLocks []*lockBody
	for _, b := range []*lockBody{req.PortOutLock, req.SIMChangeLock} {
		if b != nil && b.Locked {
			onLocks = append(onLocks, b)
		}
	}
	if !h.permitted(w, r, lockScopes(onLocks...)) {
		return
	}
	p, err := h.lineProtectionUC.CreateProtection(r.Context(), lpUC.CreateProtectionInput{
		TenantID: GetTenantID(r.Context()), AccountID: r.PathValue("id"), MSISDN: req.MSISDN, PIN: req.PIN,
		PortOut: req.PortOutLock.change(), SIMChange: req.SIMChangeLock.change(), Actor: actorOf(r.Context()),
	})
	if err != nil {
		h.lineProtectionError(w, err)
		return
	}
	h.respondJSON(w, http.StatusCreated, protectionResponse(p))
}

// ListLineProtections answers GET /v1/accounts/{id}/line-protections.
func (h *HTTPHandler) ListLineProtections(w http.ResponseWriter, r *http.Request) {
	list, err := h.lineProtectionUC.ListProtections(r.Context(), GetTenantID(r.Context()), r.PathValue("id"))
	if err != nil {
		h.lineProtectionError(w, err)
		return
	}
	out := make([]map[string]any, 0, len(list))
	for i := range list {
		out = append(out, protectionResponse(&list[i]))
	}
	h.respondJSON(w, http.StatusOK, map[string]any{"data": out})
}

// GetLineProtection answers GET /v1/line-protections/{id}.
func (h *HTTPHandler) GetLineProtection(w http.ResponseWriter, r *http.Request) {
	p, err := h.lineProtectionUC.GetProtection(r.Context(), GetTenantID(r.Context()), r.PathValue("id"))
	if err != nil {
		h.lineProtectionError(w, err)
		return
	}
	h.respondJSON(w, http.StatusOK, protectionResponse(p))
}

// ChangeLineProtection answers PATCH /v1/line-protections/{id}.
func (h *HTTPHandler) ChangeLineProtection(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Version       int       `json:"version"`
		PIN           *string   `json:"pin"`
		PortOutLock   *lockBody `json:"port_out_lock"`
		SIMChangeLock *lockBody `json:"sim_change_lock"`
	}
	if !decodeBody(w, r, &req) || req.Version <= 0 {
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", "Body must be JSON with the version you read.")
		return
	}
	need := lockScopes(req.PortOutLock, req.SIMChangeLock)
	if req.PIN != nil || len(need) == 0 {
		need = append(need, ScopeLineManage)
	}
	if !h.permitted(w, r, need) {
		return
	}
	p, err := h.lineProtectionUC.ChangeProtection(r.Context(), lpUC.ChangeProtectionInput{
		TenantID: GetTenantID(r.Context()), ProtectionID: r.PathValue("id"), Version: req.Version, PIN: req.PIN,
		PortOut: req.PortOutLock.change(), SIMChange: req.SIMChangeLock.change(), Actor: actorOf(r.Context()),
	})
	if err != nil {
		h.lineProtectionError(w, err)
		return
	}
	h.respondJSON(w, http.StatusOK, protectionResponse(p))
}

// period reads from and to (RFC 3339) from the query.
func period(r *http.Request) (time.Time, time.Time, bool) {
	from, err1 := time.Parse(time.RFC3339, r.URL.Query().Get("from"))
	to, err2 := time.Parse(time.RFC3339, r.URL.Query().Get("to"))
	return from, to, err1 == nil && err2 == nil
}

// SummariseProtectionRequests answers GET /v1/protection-requests/summary?type=&from=&to=.
func (h *HTTPHandler) SummariseProtectionRequests(w http.ResponseWriter, r *http.Request) {
	from, to, ok := period(r)
	if !ok {
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", "from and to are required, as RFC 3339 times.")
		return
	}
	sum, err := h.lineProtectionUC.SummariseRequests(r.Context(), GetTenantID(r.Context()), r.URL.Query().Get("type"), from, to)
	if err != nil {
		h.lineProtectionError(w, err)
		return
	}
	h.respondJSON(w, http.StatusOK, sum)
}

// RecordProtectionMeasure answers POST /v1/protection-measures.
func (h *HTTPHandler) RecordProtectionMeasure(w http.ResponseWriter, r *http.Request) {
	var req struct {
		BrandID     string    `json:"brand_id"`
		Name        string    `json:"name"`
		Description string    `json:"description"`
		AppliesTo   string    `json:"applies_to"`
		DeployedAt  time.Time `json:"deployed_at"`
	}
	if !decodeBody(w, r, &req) {
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", "Body must be JSON; deployed_at is an RFC 3339 time.")
		return
	}
	if req.BrandID != "" && !uuidPattern.MatchString(req.BrandID) {
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", "brand_id must be a UUID.")
		return
	}
	m := &dom.Measure{TenantID: GetTenantID(r.Context()), BrandID: req.BrandID, Name: req.Name,
		Description: req.Description, AppliesTo: req.AppliesTo, DeployedAt: req.DeployedAt.UTC(), CreatedBy: actorOf(r.Context())}
	if err := h.lineProtectionUC.RecordMeasure(r.Context(), m); err != nil {
		h.lineProtectionError(w, err)
		return
	}
	h.respondJSON(w, http.StatusCreated, m)
}

// ListProtectionMeasures answers GET /v1/protection-measures[?from=&to=]: the
// measures in effect at any time in the period, or all of them.
func (h *HTTPHandler) ListProtectionMeasures(w http.ResponseWriter, r *http.Request) {
	var from, to time.Time
	if r.URL.Query().Get("from") != "" || r.URL.Query().Get("to") != "" {
		var ok bool
		if from, to, ok = period(r); !ok {
			h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", "from and to must both be RFC 3339 times.")
			return
		}
	}
	list, err := h.lineProtectionUC.ListMeasures(r.Context(), GetTenantID(r.Context()), from, to)
	if err != nil {
		h.lineProtectionError(w, err)
		return
	}
	h.respondJSON(w, http.StatusOK, map[string]any{"data": list})
}

// RetireProtectionMeasure answers POST /v1/protection-measures/{id}/retire.
func (h *HTTPHandler) RetireProtectionMeasure(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Version   int       `json:"version"`
		RetiredAt time.Time `json:"retired_at"`
		Reason    string    `json:"reason"`
	}
	if !decodeBody(w, r, &req) || req.Version <= 0 || req.RetiredAt.IsZero() {
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", "Body must be JSON with version, retired_at (RFC 3339) and reason.")
		return
	}
	m, err := h.lineProtectionUC.RetireMeasure(r.Context(), lpUC.RetireMeasureInput{
		TenantID: GetTenantID(r.Context()), MeasureID: r.PathValue("id"), Version: req.Version,
		RetiredAt: req.RetiredAt, Reason: req.Reason, Actor: actorOf(r.Context()),
	})
	if err != nil {
		h.lineProtectionError(w, err)
		return
	}
	h.respondJSON(w, http.StatusOK, m)
}

func (h *HTTPHandler) lineProtectionError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, dom.ErrInvalidMSISDN), errors.Is(err, dom.ErrInvalidPIN),
		errors.Is(err, dom.ErrInvalidReason), errors.Is(err, dom.ErrNoteRequired),
		errors.Is(err, dom.ErrInvalidPeriod), errors.Is(err, dom.ErrInvalidType),
		errors.Is(err, dom.ErrInvalidMeasure), errors.Is(err, dom.ErrRetiredBefore):
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", err.Error())
	case errors.Is(err, dom.ErrInvalidCaseRef):
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", err.Error())
	case errors.Is(err, dom.ErrHoldExists), errors.Is(err, dom.ErrHoldReleased):
		h.respondError(w, http.StatusConflict, "CONFLICT", err.Error())
	case errors.Is(err, dom.ErrNoAlertContact):
		h.respondError(w, http.StatusNotFound, "NO_ALERT_CONTACT", err.Error())
	case errors.Is(err, dom.ErrNotFound), errors.Is(err, dom.ErrAccountNotFound):
		h.respondError(w, http.StatusNotFound, "NOT_FOUND", err.Error())
	case errors.Is(err, dom.ErrLineTaken), errors.Is(err, dom.ErrNotOpen), errors.Is(err, dom.ErrVersionConflict),
		errors.Is(err, dom.ErrNotConfirmable),
		errors.Is(err, dom.ErrAlreadyRetired):
		h.respondError(w, http.StatusConflict, "CONFLICT", err.Error())
	case errors.Is(err, lpUC.ErrEvidenceUnavailable):
		h.logger.Error("line protection change not recorded in the evidence ledger", "error", err.Error())
		h.respondError(w, http.StatusServiceUnavailable, "EVIDENCE_UNAVAILABLE", "The change could not be recorded in the evidence ledger, so it was not made.")
	default:
		h.logger.Error("line protection request failed", "error", err.Error())
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "The request could not be completed.")
	}
}

func timeOrNil(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.UTC().Format(time.RFC3339)
}

// The number is returned in full to the tenant's own agents (they need it to
// act); the PIN and its hash never leave the service.
func protectionResponse(p *dom.Protection) map[string]any {
	return map[string]any{
		"protection_id": p.ProtectionID, "account_id": p.AccountID, "brand_id": p.BrandID,
		"msisdn": p.MSISDN, "pin_set": p.PINHash != "", "pin_set_at": timeOrNil(p.PINSetAt),
		"port_out_lock": map[string]any{"locked": p.PortOutLocked, "changed_at": timeOrNil(p.PortLockChangedAt),
			"changed_by": p.PortLockChangedBy, "reason": p.PortLockReason},
		"sim_change_lock": map[string]any{"locked": p.SIMChangeLocked, "changed_at": timeOrNil(p.SIMLockChangedAt),
			"changed_by": p.SIMLockChangedBy, "reason": p.SIMLockReason},
		"status": p.Status, "version": p.Version,
		"created_at": p.CreatedAt.UTC().Format(time.RFC3339), "updated_at": p.UpdatedAt.UTC().Format(time.RFC3339),
	}
}

func requestResponse(v *dom.RequestRecord) map[string]any {
	return map[string]any{
		"request_id": v.RequestID, "request_type": v.RequestType, "protection_id": v.ProtectionID,
		"brand_id": v.BrandID, "msisdn": v.MSISDN, "connector_id": v.ConnectorID,
		"answered_code": v.AnsweredCode, "reason": v.Reason, "review_status": v.ReviewStatus,
		"resolved_at": timeOrNil(v.ResolvedAt), "resolved_by": v.ResolvedBy, "resolution_note": v.ResolutionNote,
		"created_at":   v.CreatedAt.UTC().Format(time.RFC3339),
		"confirmed_at": timeOrNil(v.ConfirmedAt), "confirm_code": v.ConfirmCode, "confirm_reason": v.ConfirmReason,
	}
}

// CheckAlertHold answers POST /v1/line-alert-hold-checks (service only):
// whether the alert sender must stay silent about a line. The number is in
// the body so it is not written to access logs; the answer says only yes or
// no, never why.
func (h *HTTPHandler) CheckAlertHold(w http.ResponseWriter, r *http.Request) {
	var req struct {
		MSISDN string `json:"msisdn"`
	}
	if !decodeBody(w, r, &req) {
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", "Body must be JSON with the line's msisdn.")
		return
	}
	held, err := h.lineProtectionUC.AlertWithheld(r.Context(), GetTenantID(r.Context()), req.MSISDN)
	if err != nil {
		h.lineProtectionError(w, err)
		return
	}
	h.respondJSON(w, http.StatusOK, map[string]bool{"withhold": held})
}

// CheckAccountHold answers POST /v1/account-hold-checks: may this account be
// suspended or cancelled for a missed payment? It says only yes or no, because
// why an account is held is confidential.
func (h *HTTPHandler) CheckAccountHold(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AccountID string `json:"account_id"`
	}
	if !decodeBody(w, r, &req) || !uuidPattern.MatchString(req.AccountID) {
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", "Body must be JSON with the account_id, a UUID.")
		return
	}
	held, err := h.lineProtectionUC.AccountHeld(r.Context(), GetTenantID(r.Context()), req.AccountID)
	if err != nil {
		h.lineProtectionError(w, err)
		return
	}
	h.respondJSON(w, http.StatusOK, map[string]bool{"held": held})
}

// PlaceAlertHold answers POST /v1/line-protections/{id}/alert-holds: withhold
// ordinary SIM-change and port-out alerts on the line (Safe Connections).
func (h *HTTPHandler) PlaceAlertHold(w http.ResponseWriter, r *http.Request) {
	var req struct {
		CaseRef string `json:"case_ref"`
	}
	if !uuidPattern.MatchString(r.PathValue("id")) || !decodeBody(w, r, &req) {
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", "The line protection id must be a UUID and the body JSON (case_ref optional).")
		return
	}
	hold, err := h.lineProtectionUC.PlaceAlertHold(r.Context(), lpUC.PlaceAlertHoldInput{
		TenantID: GetTenantID(r.Context()), ProtectionID: r.PathValue("id"), CaseRef: req.CaseRef, Actor: actorOf(r.Context()),
	})
	if err != nil {
		h.lineProtectionError(w, err)
		return
	}
	h.respondJSON(w, http.StatusCreated, hold)
}

// ListAlertHolds answers GET /v1/line-protections/{id}/alert-holds.
func (h *HTTPHandler) ListAlertHolds(w http.ResponseWriter, r *http.Request) {
	if !uuidPattern.MatchString(r.PathValue("id")) {
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", "The line protection id must be a UUID.")
		return
	}
	list, err := h.lineProtectionUC.ListAlertHolds(r.Context(), GetTenantID(r.Context()), r.PathValue("id"))
	if err != nil {
		h.lineProtectionError(w, err)
		return
	}
	h.respondJSON(w, http.StatusOK, map[string]any{"data": list})
}

// ReleaseAlertHold answers POST /v1/line-alert-holds/{id}/release.
func (h *HTTPHandler) ReleaseAlertHold(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Version int    `json:"version"`
		Note    string `json:"note"`
	}
	if !uuidPattern.MatchString(r.PathValue("id")) || !decodeBody(w, r, &req) || req.Version <= 0 {
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", "Body must be JSON with version and note.")
		return
	}
	hold, err := h.lineProtectionUC.ReleaseAlertHold(r.Context(), lpUC.ReleaseAlertHoldInput{
		TenantID: GetTenantID(r.Context()), HoldID: r.PathValue("id"), Version: req.Version, Note: req.Note, Actor: actorOf(r.Context()),
	})
	if err != nil {
		h.lineProtectionError(w, err)
		return
	}
	h.respondJSON(w, http.StatusOK, hold)
}
