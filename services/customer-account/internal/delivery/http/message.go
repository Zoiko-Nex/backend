package http

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/google/uuid"
	"github.com/zoiko/zoikonex/packages/platform/authz"

	dom "zoikonex/customer-account/internal/domain/message"
	"zoikonex/customer-account/internal/domain/record"
	"zoikonex/customer-account/internal/repository/postgres"
	messageUC "zoikonex/customer-account/internal/usecase/message"
	ticketUC "zoikonex/customer-account/internal/usecase/ticket"
)

// Message permissions. Settings hold the second-person rule, so whoever writes
// or approves wording should not hold manage-settings as well.
const (
	ScopeMessageRead     = "customer:message:read"
	ScopeMessageResend   = "customer:message:resend"
	ScopeMessageWrite    = "customer:message-template:write"
	ScopeMessageApprove  = "customer:message-template:approve"
	ScopeMessageSettings = "customer:message-settings:manage"
	// ScopeMessageSend is for other services only.
	ScopeMessageSend = "platform:message:send"
)

func (h *HTTPHandler) SetMessages(uc *messageUC.Usecase) { h.messages = uc }

func superAdmin(ctx context.Context) bool {
	c := GetClaims(ctx)
	return c != nil && authz.IsPlatformAdmin(c.PlatformTenant, c.Roles)
}

// actForTenant lets a super admin name the tenant they act for in X-Tenant-ID.
// For anyone else the header changes nothing.
func actForTenant(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			tenant := normalizeID(r.Header.Get("X-Tenant-ID"))
			if tenant == "" || tenant == GetTenantID(r.Context()) || !superAdmin(r.Context()) {
				next.ServeHTTP(w, r)
				return
			}
			if uuid.Validate(tenant) != nil {
				respondMiddlewareError(w, r, http.StatusBadRequest, "INVALID_INPUT", "X-Tenant-ID must be a UUID.")
				return
			}
			logger.Warn("super admin acts for a tenant", slog.String("audit_event", "customer.auth.tenant_override"),
				slog.String("subject", GetClaims(r.Context()).Sub), slog.String("tenant_id", tenant),
				slog.String("method", r.Method), slog.String("path", r.URL.Path))
			ctx := context.WithValue(r.Context(), postgres.TenantIDKey, tenant)
			next.ServeHTTP(w, r.WithContext(context.WithValue(ctx, postgres.BrandIDKey, "")))
		})
	}
}

func messageWho(r *http.Request) messageUC.Who {
	w := messageUC.Who{TenantID: GetTenantID(r.Context()), Actor: actorOf(r.Context()), SuperAdmin: superAdmin(r.Context())}
	if c := GetClaims(r.Context()); c != nil {
		w.Email = c.Email
	}
	return w
}

// messageRoute decodes the body into in (nil: no body) and answers fn's result.
// A change needs a signed-in person: it is recorded as someone's.
func messageRoute[T any](h *HTTPHandler, status int, fn func(r *http.Request, in T) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var in T
		if r.Method != http.MethodGet {
			if c := GetClaims(r.Context()); c == nil || c.IdentityType == "Machine" {
				h.respondError(w, http.StatusForbidden, "PERSON_REQUIRED", "Only a signed-in person may do this.")
				return
			}
			if r.ContentLength != 0 && !decodeBody(w, r, &in) {
				h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", "The body is not valid JSON.")
				return
			}
		}
		if id := r.PathValue("id"); id != "" && uuid.Validate(id) != nil {
			h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", "The id must be a UUID.")
			return
		}
		out, err := fn(r, in)
		if err != nil {
			h.messageError(w, err)
			return
		}
		h.respondJSON(w, status, out)
	}
}

// messageBrand is the brand asked for, or the token's own.
func messageBrand(r *http.Request, asked string) (string, error) {
	if asked == "" {
		asked = GetBrandID(r.Context())
	}
	if asked = normalizeID(asked); uuid.Validate(asked) != nil {
		return "", dom.Invalid("brand_id must be a UUID")
	}
	return asked, nil
}

func messageFilter(r *http.Request) (dom.Filter, error) {
	q := r.URL.Query()
	f := dom.Filter{BrandID: normalizeID(q.Get("brand_id")), AccountID: normalizeID(q.Get("account_id")), Kind: q.Get("kind"),
		Status: q.Get("status"), Limit: 50}
	for _, id := range []string{f.BrandID, f.AccountID} {
		if id != "" && uuid.Validate(id) != nil {
			return f, dom.Invalid("brand_id and account_id must be UUIDs")
		}
	}
	for name, into := range map[string]*int{"limit": &f.Limit, "offset": &f.Offset} {
		if v := q.Get(name); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil {
				return f, dom.Invalid("%s must be a number", name)
			}
			*into = n
		}
	}
	if f.Limit < 1 || f.Limit > 200 || f.Offset < 0 {
		return f, dom.Invalid("limit must be 1 to 200 and offset 0 or more")
	}
	return f, nil
}

func (h *HTTPHandler) messageRoutes(handle func(pattern, scope string, next http.Handler)) {
	type none = struct{}
	type brandOnly struct {
		BrandID string `json:"brand_id"`
		Code    string `json:"code"`
	}
	type because struct {
		Reason string `json:"reason"`
	}
	handle("GET /v1/message-kinds", ScopeMessageRead, messageRoute(h, http.StatusOK,
		func(*http.Request, none) (any, error) { return map[string]any{"message_kinds": dom.Kinds}, nil }))

	handle("GET /v1/message-settings", ScopeMessageRead, messageRoute(h, http.StatusOK, func(r *http.Request, _ none) (any, error) {
		brand, err := messageBrand(r, r.URL.Query().Get("brand_id"))
		if err != nil {
			return nil, err
		}
		return h.messages.Settings(r.Context(), GetTenantID(r.Context()), brand)
	}))
	handle("POST /v1/message-settings", ScopeMessageSettings, messageRoute(h, http.StatusOK, func(r *http.Request, in struct {
		BrandID       string `json:"brand_id"`
		SenderName    string `json:"sender_name"`
		ReplyAddress  string `json:"reply_address"`
		SendFromReply bool   `json:"send_from_reply_address"`
		Locale        string `json:"locale"`
		SecondPerson  *bool  `json:"second_person_required"`
		Reason        string `json:"reason"`
		Version       int    `json:"version"`
	}) (any, error) {
		brand, err := messageBrand(r, in.BrandID)
		if err != nil {
			return nil, err
		}
		if in.SecondPerson == nil {
			return nil, dom.Invalid("second_person_required must be true or false")
		}
		return h.messages.SaveSettings(r.Context(), dom.Settings{TenantID: GetTenantID(r.Context()), BrandID: brand, SenderName: in.SenderName,
			ReplyAddress: in.ReplyAddress, SendFromReply: in.SendFromReply, Locale: in.Locale, SecondPerson: *in.SecondPerson,
			Reason: in.Reason, Version: in.Version, UpdatedBy: actorOf(r.Context())})
	}))
	handle("POST /v1/message-settings/send-code", ScopeMessageSettings, messageRoute(h, http.StatusOK, func(r *http.Request, in brandOnly) (any, error) {
		brand, err := messageBrand(r, in.BrandID)
		if err != nil {
			return nil, err
		}
		return map[string]string{"status": "SENT"}, h.messages.SendCode(r.Context(), GetTenantID(r.Context()), brand)
	}))
	handle("POST /v1/message-settings/confirm", ScopeMessageSettings, messageRoute(h, http.StatusOK, func(r *http.Request, in brandOnly) (any, error) {
		brand, err := messageBrand(r, in.BrandID)
		if err != nil {
			return nil, err
		}
		return h.messages.Verify(r.Context(), messageWho(r), brand, in.Code)
	}))

	handle("GET /v1/message-templates", ScopeMessageRead, messageRoute(h, http.StatusOK, func(r *http.Request, _ none) (any, error) {
		f, err := messageFilter(r)
		if err != nil {
			return nil, err
		}
		out, err := h.messages.Templates(r.Context(), GetTenantID(r.Context()), f)
		return map[string]any{"message_templates": out, "count": len(out)}, err
	}))
	handle("POST /v1/message-templates", ScopeMessageWrite, messageRoute(h, http.StatusCreated, func(r *http.Request, in struct {
		BrandID string `json:"brand_id"`
		Kind    string `json:"kind"`
		Locale  string `json:"locale"`
		Subject string `json:"subject"`
		Body    string `json:"body"`
	}) (any, error) {
		brand, err := messageBrand(r, in.BrandID)
		if err != nil {
			return nil, err
		}
		return h.messages.AddTemplate(r.Context(), dom.Template{TenantID: GetTenantID(r.Context()), BrandID: brand, Kind: in.Kind,
			Locale: in.Locale, Subject: in.Subject, Body: in.Body, CreatedBy: actorOf(r.Context())})
	}))
	handle("GET /v1/message-templates/{id}", ScopeMessageRead, messageRoute(h, http.StatusOK, func(r *http.Request, _ none) (any, error) {
		t, x, err := h.messages.Preview(r.Context(), GetTenantID(r.Context()), r.PathValue("id"))
		return struct {
			*dom.Template
			Preview *dom.Text `json:"preview"`
		}{t, x}, err
	}))
	handle("POST /v1/message-templates/{id}/test", ScopeMessageWrite, messageRoute(h, http.StatusOK, func(r *http.Request, _ none) (any, error) {
		return h.messages.Test(r.Context(), messageWho(r), r.PathValue("id"))
	}))
	for action, do := range map[string]func(context.Context, messageUC.Who, string, string) (*dom.Template, error){
		"approve": h.messages.Approve, "reject": h.messages.Reject, "withdraw": h.messages.Withdraw} {
		handle("POST /v1/message-templates/{id}/"+action, ScopeMessageApprove, messageRoute(h, http.StatusOK, func(r *http.Request, in because) (any, error) {
			return do(r.Context(), messageWho(r), r.PathValue("id"), in.Reason)
		}))
	}

	handle("GET /v1/messages", ScopeMessageRead, messageRoute(h, http.StatusOK, func(r *http.Request, _ none) (any, error) {
		f, err := messageFilter(r)
		if err != nil {
			return nil, err
		}
		out, err := h.messages.Messages(r.Context(), GetTenantID(r.Context()), f)
		return map[string]any{"messages": out, "count": len(out)}, err
	}))
	handle("GET /v1/messages/{id}", ScopeMessageRead, messageRoute(h, http.StatusOK, func(r *http.Request, _ none) (any, error) {
		return h.messages.Message(r.Context(), GetTenantID(r.Context()), r.PathValue("id"))
	}))
	handle("POST /v1/messages/{id}/resend", ScopeMessageResend, messageRoute(h, http.StatusOK, func(r *http.Request, in because) (any, error) {
		return h.messages.Resend(r.Context(), messageWho(r), r.PathValue("id"), in.Reason)
	}))
}

// RequestMessage answers POST /v1/message-requests: another service asks for a
// message to the customer of an account. It answers the status only, never who
// the message goes to.
func (h *HTTPHandler) RequestMessage(w http.ResponseWriter, r *http.Request) {
	var in struct {
		BrandID   string    `json:"brand_id"`
		AccountID string    `json:"account_id"`
		Kind      string    `json:"kind"`
		Reference string    `json:"reference"`
		Facts     dom.Facts `json:"facts"`
	}
	if !decodeBody(w, r, &in) || uuid.Validate(in.BrandID) != nil || uuid.Validate(in.AccountID) != nil {
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", "Body must be JSON with brand_id and account_id as UUIDs, kind, reference and facts.")
		return
	}
	m, err := h.messages.Request(r.Context(), dom.Message{TenantID: GetTenantID(r.Context()), BrandID: in.BrandID, AccountID: in.AccountID,
		Kind: in.Kind, Reference: in.Reference, Facts: in.Facts, RequestedBy: actorOf(r.Context())})
	if err != nil {
		h.messageError(w, err)
		return
	}
	h.respondJSON(w, http.StatusOK, map[string]any{"message_id": m.ID, "status": m.Status, "reason": m.Reason, "accepted_at": m.AcceptedAt})
}

func (h *HTTPHandler) messageError(w http.ResponseWriter, err error) {
	for _, m := range []struct {
		err    error
		status int
		code   string
	}{
		{ticketUC.ErrManager, http.StatusForbidden, "FORBIDDEN"},
		{record.ErrNotOpen, http.StatusConflict, "CHECK_ENDED"},
		{record.ErrLineService, http.StatusServiceUnavailable, "LINES_UNAVAILABLE"},
		{dom.ErrInvalid, http.StatusBadRequest, "INVALID_INPUT"},
		{dom.ErrNotFound, http.StatusNotFound, "NOT_FOUND"},
		{dom.ErrSecondPerson, http.StatusForbidden, "SECOND_PERSON_REQUIRED"},
		{dom.ErrNotReady, http.StatusConflict, "SENDER_NOT_READY"},
		{dom.ErrConflict, http.StatusConflict, "CONFLICT"},
		{dom.ErrTooSoon, http.StatusTooManyRequests, "TOO_SOON"},
		{dom.ErrWrongCode, http.StatusUnprocessableEntity, "WRONG_CODE"},
		{messageUC.ErrEvidenceUnavailable, http.StatusServiceUnavailable, "EVIDENCE_UNAVAILABLE"},
		{messageUC.ErrMailNotSent, http.StatusServiceUnavailable, "EMAIL_NOT_SENT"},
	} {
		if errors.Is(err, m.err) {
			if m.status == http.StatusServiceUnavailable {
				h.logger.Error("messages and tickets", "error", err.Error())
			}
			h.respondError(w, m.status, m.code, err.Error())
			return
		}
	}
	h.logger.Error("message request failed", "error", err.Error())
	h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "The request could not be completed.")
}
