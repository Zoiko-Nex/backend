package http

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/zoiko/zoikonex/packages/platform/authz"

	"zoikonex/customer-account/internal/domain/message"
	dom "zoikonex/customer-account/internal/domain/ticket"
	ticketUC "zoikonex/customer-account/internal/usecase/ticket"
)

// Support ticket permissions. Whoever has the last one may also give tickets to
// others, take words out of one, and set the brand's queues and time targets.
const (
	ScopeTicketRead   = "customer:ticket:read"
	ScopeTicketWrite  = "customer:ticket:write"
	ScopeTicketManage = "customer:ticket:manage"
)

func (h *HTTPHandler) SetTickets(uc *ticketUC.Usecase) { h.tickets = uc }

func ticketWho(r *http.Request) ticketUC.Who {
	c := GetClaims(r.Context())
	return ticketUC.Who{TenantID: GetTenantID(r.Context()), Actor: actorOf(r.Context()), Manager: c != nil && authz.Allows(c.Roles, ScopeTicketManage)}
}

func optionalIDs(ids ...*string) error {
	for _, id := range ids {
		if *id = normalizeID(*id); *id != "" && uuid.Validate(*id) != nil {
			return message.Invalid("every id must be a UUID")
		}
	}
	return nil
}

func ticketFilter(r *http.Request) (dom.Filter, error) {
	page, err := messageFilter(r) // brand_id, status, limit and offset are the same
	if err != nil {
		return dom.Filter{}, err
	}
	q := r.URL.Query()
	f := dom.Filter{BrandID: page.BrandID, Status: page.Status, CustomerID: q.Get("customer_id"), Queue: q.Get("queue"), Assignee: q.Get("assignee"),
		Unassigned: q.Get("unassigned") == "true", Late: q.Get("escalated") == "true", Limit: page.Limit, Offset: page.Offset}
	if f.Assignee == "me" {
		f.Assignee = actorOf(r.Context())
	}
	if v := strings.TrimPrefix(strings.ToUpper(strings.TrimSpace(q.Get("ticket_number"))), "T-"); v != "" {
		if f.Number, err = strconv.ParseInt(v, 10, 64); err != nil || f.Number < 1 {
			return f, message.Invalid("ticket_number must look like T-1001")
		}
	}
	return f, optionalIDs(&f.CustomerID)
}

func (h *HTTPHandler) ticketRoutes(handle func(pattern, scope string, next http.Handler)) {
	type none = struct{}
	fresh := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			next.ServeHTTP(w, r)
		})
	}
	handle("GET /v1/trouble-ticket-settings", ScopeTicketRead, messageRoute(h, http.StatusOK, func(r *http.Request, _ none) (any, error) {
		brand, err := messageBrand(r, r.URL.Query().Get("brand_id"))
		if err != nil {
			return nil, err
		}
		return h.tickets.Settings(r.Context(), GetTenantID(r.Context()), brand)
	}))
	handle("POST /v1/trouble-ticket-settings", ScopeTicketManage, messageRoute(h, http.StatusOK, func(r *http.Request, in dom.Settings) (any, error) {
		brand, err := messageBrand(r, in.BrandID)
		if err != nil {
			return nil, err
		}
		if in.Queues == nil || in.Targets == nil {
			return nil, message.Invalid("queues and targets are required; they may be empty")
		}
		in.TenantID, in.BrandID, in.UpdatedBy = GetTenantID(r.Context()), brand, actorOf(r.Context())
		return h.tickets.SaveSettings(r.Context(), in)
	}))
	handle("GET /v1/trouble-tickets", ScopeTicketRead, fresh(messageRoute(h, http.StatusOK, func(r *http.Request, _ none) (any, error) {
		f, err := ticketFilter(r)
		if err != nil {
			return nil, err
		}
		out, err := h.tickets.Tickets(r.Context(), GetTenantID(r.Context()), f)
		return map[string]any{"trouble_tickets": out, "count": len(out)}, err
	})))
	handle("POST /v1/trouble-tickets", ScopeTicketWrite, fresh(messageRoute(h, http.StatusCreated, func(r *http.Request, in ticketUC.Opening) (any, error) {
		if err := optionalIDs(&in.BrandID, &in.CustomerID); err != nil {
			return nil, err
		}
		if in.CustomerID == "" {
			brand, err := messageBrand(r, in.BrandID)
			if err != nil {
				return nil, err
			}
			in.BrandID = brand
		}
		in.RequestKey = r.Header.Get("Idempotency-Key")
		return h.tickets.Open(r.Context(), ticketWho(r), in)
	})))
	handle("GET /v1/trouble-tickets/{id}", ScopeTicketRead, fresh(messageRoute(h, http.StatusOK, func(r *http.Request, _ none) (any, error) {
		return h.tickets.Ticket(r.Context(), ticketWho(r), r.PathValue("id"))
	})))
	handle("PATCH /v1/trouble-tickets/{id}", ScopeTicketWrite, fresh(messageRoute(h, http.StatusOK, func(r *http.Request, in ticketUC.Action) (any, error) {
		if err := optionalIDs(&in.Customer, &in.Order, &in.Line, &in.Entry); err != nil {
			return nil, err
		}
		return h.tickets.Act(r.Context(), ticketWho(r), r.PathValue("id"), in)
	})))
	handle("POST /v1/trouble-tickets/{id}/entries", ScopeTicketWrite, fresh(messageRoute(h, http.StatusCreated, func(r *http.Request, in struct {
		Kind      string `json:"kind"`
		Channel   string `json:"channel"`
		Body      string `json:"body"`
		Protected bool   `json:"protected"`
	}) (any, error) {
		return h.tickets.Write(r.Context(), ticketWho(r), r.PathValue("id"), dom.Entry{Kind: in.Kind, Channel: in.Channel, Body: in.Body,
			Protected: in.Protected, RequestKey: r.Header.Get("Idempotency-Key")})
	})))
}
