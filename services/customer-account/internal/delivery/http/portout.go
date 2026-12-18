package http

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	dom "zoikonex/customer-account/internal/domain/portout"
	"zoikonex/customer-account/internal/repository/postgres"
	portoutUC "zoikonex/customer-account/internal/usecase/portout"
)

// ScopePortOutValidate is the only scope that may ask for a port-out decision.
// It is granted to integration-ecosystem's platform service account, which
// relays the MVNO-C host's validation request.
const ScopePortOutValidate = "platform:port-out:validate"

var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// RequirePlatformService admits only a machine identity of the platform tenant
// holding exactly scope, and takes the tenant the request is for from
// X-Tenant-ID. Admin roles do not satisfy it: deciding a port-out is not a
// person's call through this route.
func RequirePlatformService(scope string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			c := GetClaims(r.Context())
			if c == nil || !c.PlatformTenant || c.IdentityType != "Machine" || !hasExactRole(c.Roles, scope) {
				respondMiddlewareError(w, r, http.StatusForbidden, "FORBIDDEN", "Requires a platform service identity with scope "+scope+".")
				return
			}
			tenant := normalizeID(strings.TrimSpace(r.Header.Get("X-Tenant-ID")))
			if !uuidPattern.MatchString(tenant) {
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

func hasExactRole(roles []string, want string) bool {
	for _, r := range roles {
		if r == want {
			return true
		}
	}
	return false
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

// ValidatePortOut answers POST /v1/port-out-validations. The response carries
// the code to give the host; it never echoes the PIN or account number.
func (h *HTTPHandler) ValidatePortOut(w http.ResponseWriter, r *http.Request) {
	var req portOutValidationRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil {
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", "Body must be a JSON port-out validation request.")
		return
	}
	if req.ConnectorID != "" && !uuidPattern.MatchString(req.ConnectorID) {
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", "connector_id must be a UUID.")
		return
	}
	d, err := h.portOutUC.Validate(r.Context(), dom.Request{
		TenantID: GetTenantID(r.Context()), ConnectorID: req.ConnectorID, MSISDN: req.MSISDN,
		AccountNumber: req.AccountNumber, PIN: req.PIN, ZIP: req.ZIP, Name: req.Name,
	})
	if err != nil {
		h.portOutError(w, err)
		return
	}
	h.respondJSON(w, http.StatusOK, map[string]any{"code": d.Code, "reason": d.Reason, "review_status": d.Review})
}

// ListOpenPortOutValidations answers GET /v1/port-out-validations?review_status=OPEN:
// the agent queue of held requests.
func (h *HTTPHandler) ListOpenPortOutValidations(w http.ResponseWriter, r *http.Request) {
	if s := r.URL.Query().Get("review_status"); s != "" && s != dom.ReviewOpen {
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", "Only review_status=OPEN can be listed.")
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("page_size"))
	list, err := h.portOutUC.ListOpenValidations(r.Context(), GetTenantID(r.Context()), limit)
	if err != nil {
		h.portOutError(w, err)
		return
	}
	out := make([]map[string]any, 0, len(list))
	for i := range list {
		out = append(out, validationResponse(&list[i]))
	}
	h.respondJSON(w, http.StatusOK, map[string]any{"data": out})
}

// ResolvePortOutValidation answers POST /v1/port-out-validations/{id}/resolve.
func (h *HTTPHandler) ResolvePortOutValidation(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Note string `json:"note"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&body); err != nil {
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", "Body must be JSON with a note.")
		return
	}
	v, err := h.portOutUC.ResolveValidation(r.Context(), GetTenantID(r.Context()), r.PathValue("id"), body.Note, actorOf(r.Context()))
	if err != nil {
		h.portOutError(w, err)
		return
	}
	h.respondJSON(w, http.StatusOK, validationResponse(v))
}

type createProtectionRequest struct {
	MSISDN     string `json:"msisdn"`
	PIN        string `json:"pin"`
	Locked     bool   `json:"port_out_locked"`
	LockReason string `json:"lock_reason"`
}

// CreatePortOutProtection answers POST /v1/accounts/{id}/port-out-protections.
func (h *HTTPHandler) CreatePortOutProtection(w http.ResponseWriter, r *http.Request) {
	var req createProtectionRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil {
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", "Body must be JSON.")
		return
	}
	p, err := h.portOutUC.CreateProtection(r.Context(), portoutUC.CreateProtectionInput{
		TenantID: GetTenantID(r.Context()), AccountID: r.PathValue("id"), MSISDN: req.MSISDN,
		PIN: req.PIN, Locked: req.Locked, LockReason: req.LockReason, Actor: actorOf(r.Context()),
	})
	if err != nil {
		h.portOutError(w, err)
		return
	}
	h.respondJSON(w, http.StatusCreated, protectionResponse(p))
}

// ListPortOutProtections answers GET /v1/accounts/{id}/port-out-protections.
func (h *HTTPHandler) ListPortOutProtections(w http.ResponseWriter, r *http.Request) {
	list, err := h.portOutUC.ListProtections(r.Context(), GetTenantID(r.Context()), r.PathValue("id"))
	if err != nil {
		h.portOutError(w, err)
		return
	}
	out := make([]map[string]any, 0, len(list))
	for i := range list {
		out = append(out, protectionResponse(&list[i]))
	}
	h.respondJSON(w, http.StatusOK, map[string]any{"data": out})
}

// GetPortOutProtection answers GET /v1/port-out-protections/{id}.
func (h *HTTPHandler) GetPortOutProtection(w http.ResponseWriter, r *http.Request) {
	p, err := h.portOutUC.GetProtection(r.Context(), GetTenantID(r.Context()), r.PathValue("id"))
	if err != nil {
		h.portOutError(w, err)
		return
	}
	h.respondJSON(w, http.StatusOK, protectionResponse(p))
}

type changeProtectionRequest struct {
	Version    int     `json:"version"`
	PIN        *string `json:"pin"`
	Locked     *bool   `json:"port_out_locked"`
	LockReason string  `json:"lock_reason"`
}

// ChangePortOutProtection answers PATCH /v1/port-out-protections/{id}.
func (h *HTTPHandler) ChangePortOutProtection(w http.ResponseWriter, r *http.Request) {
	var req changeProtectionRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil || req.Version <= 0 {
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", "Body must be JSON with the version you read.")
		return
	}
	p, err := h.portOutUC.ChangeProtection(r.Context(), portoutUC.ChangeProtectionInput{
		TenantID: GetTenantID(r.Context()), ProtectionID: r.PathValue("id"), Version: req.Version,
		PIN: req.PIN, Locked: req.Locked, LockReason: req.LockReason, Actor: actorOf(r.Context()),
	})
	if err != nil {
		h.portOutError(w, err)
		return
	}
	h.respondJSON(w, http.StatusOK, protectionResponse(p))
}

func (h *HTTPHandler) portOutError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, dom.ErrInvalidMSISDN), errors.Is(err, dom.ErrInvalidPIN),
		errors.Is(err, dom.ErrInvalidReason), errors.Is(err, dom.ErrNoteRequired):
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", err.Error())
	case errors.Is(err, dom.ErrNotFound), errors.Is(err, dom.ErrAccountNotFound):
		h.respondError(w, http.StatusNotFound, "NOT_FOUND", err.Error())
	case errors.Is(err, dom.ErrLineTaken), errors.Is(err, dom.ErrNotOpen), errors.Is(err, dom.ErrVersionConflict):
		h.respondError(w, http.StatusConflict, "CONFLICT", err.Error())
	default:
		h.logger.Error("port-out request failed", "error", err.Error())
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "The port-out request could not be completed.")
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
		"port_out_locked": p.Locked, "lock_changed_at": timeOrNil(p.LockChangedAt),
		"lock_changed_by": p.LockChangedBy, "lock_reason": p.LockReason,
		"status": p.Status, "version": p.Version,
		"created_at": p.CreatedAt.UTC().Format(time.RFC3339), "updated_at": p.UpdatedAt.UTC().Format(time.RFC3339),
	}
}

func validationResponse(v *dom.Validation) map[string]any {
	return map[string]any{
		"validation_id": v.ValidationID, "protection_id": v.ProtectionID, "brand_id": v.BrandID,
		"msisdn": v.MSISDN, "connector_id": v.ConnectorID, "answered_code": v.AnsweredCode,
		"reason": v.Reason, "review_status": v.ReviewStatus, "resolved_at": timeOrNil(v.ResolvedAt),
		"resolved_by": v.ResolvedBy, "resolution_note": v.ResolutionNote,
		"created_at": v.CreatedAt.UTC().Format(time.RFC3339),
	}
}
