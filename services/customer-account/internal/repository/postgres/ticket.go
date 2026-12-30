package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/customer-account/internal/domain/ticket"
)

type ticketRepository struct{ pool *pgxpool.Pool }

// NewTicketRepository stores support tickets (migration 000017).
func NewTicketRepository(pool *pgxpool.Pool) ticket.Repository { return &ticketRepository{pool: pool} }

func (r *ticketRepository) q(ctx context.Context) Queryer { return GetQueryer(ctx, r.pool) }

func (r *ticketRepository) Settings(ctx context.Context, tenantID, brandID string) (*ticket.Settings, error) {
	s := ticket.Settings{TenantID: tenantID, BrandID: brandID, Queues: []string{}, Targets: map[string]ticket.Target{}}
	var queues, targets []byte
	err := r.q(ctx).QueryRow(ctx, `SELECT queues, targets, reason, updated_by, evidence_id, version FROM customer.ticket_settings
		WHERE tenant_id = $1::uuid AND brand_id = $2::uuid`, tenantID, brandID).Scan(&queues, &targets, &s.Reason, &s.UpdatedBy, &s.EvidenceID, &s.Version)
	if errors.Is(err, pgx.ErrNoRows) {
		return &s, nil
	}
	if err != nil {
		return nil, fmt.Errorf("ticket settings: %w", err)
	}
	return &s, errors.Join(json.Unmarshal(queues, &s.Queues), json.Unmarshal(targets, &s.Targets))
}

func (r *ticketRepository) SaveSettings(ctx context.Context, s *ticket.Settings) error {
	queues, err := json.Marshal(s.Queues)
	if err != nil {
		return err
	}
	targets, err := json.Marshal(s.Targets)
	if err != nil {
		return err
	}
	// Version 0 may only make the row, any other only change it.
	err = r.q(ctx).QueryRow(ctx, `INSERT INTO customer.ticket_settings AS s (tenant_id, brand_id, queues, targets, reason, evidence_id, updated_by)
		SELECT $1::uuid, $2::uuid, $3, $4, $5, $6, $7
		 WHERE $8 = 0 OR EXISTS (SELECT 1 FROM customer.ticket_settings WHERE tenant_id = $1::uuid AND brand_id = $2::uuid)
		ON CONFLICT (tenant_id, brand_id) DO UPDATE SET queues = $3, targets = $4, reason = $5, evidence_id = $6, updated_by = $7,
			version = s.version + 1, updated_at = NOW() WHERE s.version = $8
		RETURNING version`, s.TenantID, s.BrandID, queues, targets, s.Reason, s.EvidenceID, s.UpdatedBy, s.Version).Scan(&s.Version)
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("%w: it was changed meanwhile, read it again", ticket.ErrConflict)
	}
	return err
}

func (r *ticketRepository) Holder(ctx context.Context, tenantID, customerID string) (*ticket.Holder, error) {
	return found(one(r.q(ctx).QueryRow(ctx, `SELECT c.brand_id::text, c.erased_at IS NOT NULL, COALESCE((SELECT a.account_id::text FROM customer.accounts a
			WHERE a.tenant_id = c.tenant_id AND a.customer_id = c.customer_id AND a.brand_id = c.brand_id AND a.deleted_at IS NULL
			ORDER BY a.account_status = 'CLOSED', a.created_at DESC LIMIT 1), '')
		FROM customer.customers c WHERE c.tenant_id = $1::uuid AND c.customer_id = $2::uuid`, tenantID, customerID),
		func(row pgx.Row) (*ticket.Holder, error) {
			var h ticket.Holder
			return &h, row.Scan(&h.BrandID, &h.Erased, &h.Account)
		}))
}

func (r *ticketRepository) Add(ctx context.Context, t *ticket.Ticket) (bool, error) {
	// One at a time per tenant, so that numbers follow each other.
	if _, err := r.q(ctx).Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('customer.tickets:' || $1, 0))`, t.TenantID); err != nil {
		return false, fmt.Errorf("ticket number: %w", err)
	}
	err := r.q(ctx).QueryRow(ctx, `INSERT INTO customer.tickets (ticket_id, tenant_id, brand_id, ticket_no, request_key, customer_id, channel, category,
			priority, queue, subject, status, answer_due_at, solve_due_at, evidence_id, correlation_id, created_by, created_at, updated_at)
		VALUES ($1::uuid, $2::uuid, $3::uuid, (SELECT COALESCE(MAX(ticket_no), 1000) + 1 FROM customer.tickets WHERE tenant_id = $2::uuid),
			$4, $5::uuid, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $17)
		ON CONFLICT (tenant_id, request_key) DO NOTHING RETURNING ticket_no`,
		t.ID, t.TenantID, t.BrandID, t.RequestKey, nullStr(t.CustomerID), t.Channel, t.Category, t.Priority, t.Queue, t.Subject, t.Status,
		t.AnswerDue, t.SolveDue, t.EvidenceID, nullStr(GetCorrelationID(ctx)), t.CreatedBy, t.CreatedAt).Scan(&t.Number)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	t.Display = ticket.NumberText(t.Number)
	return err == nil, err
}

// An answer is what staff told the customer, or an email that did not fail.
const ticketSelect = `SELECT t.ticket_id::text, t.tenant_id::text, t.brand_id::text, t.ticket_no, t.request_key, COALESCE(t.customer_id::text, ''),
		COALESCE(p.masked_name, ''), COALESCE(t.order_id::text, ''), COALESCE(t.line_id::text, ''), t.line_label, t.channel, t.category, t.priority,
		t.queue, t.subject, t.status, t.assignee, a.at, t.answer_due_at, t.solve_due_at, t.answer_late, t.solve_late, t.waiting_since,
		t.escalated_at, t.solved_at, t.closed_at, t.evidence_id, t.version, t.created_by, t.created_at, t.updated_at
	FROM customer.tickets t
	LEFT JOIN customer.customers c ON c.customer_id = t.customer_id AND c.tenant_id = t.tenant_id
	LEFT JOIN customer.parties p ON p.party_id = c.party_id AND p.tenant_id = t.tenant_id
	LEFT JOIN LATERAL (SELECT MIN(e.created_at) AS at FROM customer.ticket_entries e LEFT JOIN customer.messages m ON m.message_id = e.message_id
		WHERE e.ticket_id = t.ticket_id AND (e.kind = 'ANSWER' OR e.kind = 'REPLY' AND m.status NOT IN ('FAILED','NOT_SENT'))) a ON TRUE
	WHERE `

func scanTicket(row pgx.Row) (*ticket.Ticket, error) {
	var t ticket.Ticket
	if err := row.Scan(&t.ID, &t.TenantID, &t.BrandID, &t.Number, &t.RequestKey, &t.CustomerID, &t.Customer, &t.OrderID, &t.LineID, &t.Line,
		&t.Channel, &t.Category, &t.Priority, &t.Queue, &t.Subject, &t.Status, &t.Assignee, &t.AnsweredAt, &t.AnswerDue, &t.SolveDue,
		&t.AnswerLate, &t.SolveLate, &t.WaitingSince, &t.EscalatedAt, &t.SolvedAt, &t.ClosedAt, &t.EvidenceID, &t.Version, &t.CreatedBy,
		&t.CreatedAt, &t.UpdatedAt); err != nil {
		return nil, err
	}
	t.Display = ticket.NumberText(t.Number)
	return &t, nil
}

func (r *ticketRepository) ByKey(ctx context.Context, tenantID, key string) (*ticket.Ticket, error) {
	return found(one(r.q(ctx).QueryRow(ctx, ticketSelect+`t.tenant_id = $1::uuid AND t.request_key = $2`, tenantID, key), scanTicket))
}

func (r *ticketRepository) Ticket(ctx context.Context, tenantID, id string, lock bool) (*ticket.Ticket, error) {
	query := ticketSelect + `t.tenant_id = $1::uuid AND t.ticket_id = $2::uuid`
	if lock {
		query += ` FOR UPDATE OF t`
	}
	return found(one(r.q(ctx).QueryRow(ctx, query, tenantID, id), scanTicket))
}

func (r *ticketRepository) Tickets(ctx context.Context, tenantID string, f ticket.Filter) ([]ticket.Ticket, error) {
	rows, err := r.q(ctx).Query(ctx, ticketSelect+`t.tenant_id = $1::uuid
		AND ($2 = '' OR t.brand_id::text = $2) AND ($3 = '' OR t.customer_id::text = $3)
		AND ($4 = '' OR t.status = $4 OR $4 = '`+ticket.OpenOnly+`' AND t.status NOT IN ('SOLVED','CLOSED'))
		AND ($5 = '' OR t.queue = $5) AND ($6 = '' OR t.assignee = $6) AND (NOT $7 OR t.assignee = '')
		AND ($8 = 0 OR t.ticket_no = $8) AND (NOT $9 OR t.escalated_at IS NOT NULL)
		ORDER BY t.status IN ('SOLVED','CLOSED'), CASE WHEN t.status NOT IN ('SOLVED','CLOSED') THEN t.escalated_at IS NULL END,
			CASE WHEN t.status NOT IN ('SOLVED','CLOSED') THEN array_position(ARRAY['URGENT','HIGH','NORMAL','LOW'], t.priority::text) END,
			t.created_at DESC, t.ticket_no DESC LIMIT $10 OFFSET $11`,
		tenantID, f.BrandID, f.CustomerID, f.Status, f.Queue, f.Assignee, f.Unassigned, f.Number, f.Late, f.Limit, f.Offset)
	return many(rows, err, scanTicket)
}

func (r *ticketRepository) Save(ctx context.Context, t *ticket.Ticket) error {
	err := r.q(ctx).QueryRow(ctx, `UPDATE customer.tickets SET customer_id = $3::uuid, order_id = $4::uuid, line_id = $5::uuid, line_label = $6,
			category = $7, priority = $8, queue = $9, status = $10, assignee = $11, answer_due_at = $12, solve_due_at = $13, answer_late = $14,
			solve_late = $15, waiting_since = $16, escalated_at = $17, solved_at = $18, closed_at = $19, evidence_id = $20,
			version = version + 1, updated_at = NOW()
		WHERE tenant_id = $1::uuid AND ticket_id = $2::uuid RETURNING version, updated_at`,
		t.TenantID, t.ID, nullStr(t.CustomerID), nullStr(t.OrderID), nullStr(t.LineID), t.Line, t.Category, t.Priority, t.Queue, t.Status,
		t.Assignee, t.AnswerDue, t.SolveDue, t.AnswerLate, t.SolveLate, t.WaitingSince, t.EscalatedAt, t.SolvedAt, t.ClosedAt, t.EvidenceID).
		Scan(&t.Version, &t.UpdatedAt)
	if err != nil {
		return fmt.Errorf("save ticket: %w", err)
	}
	return nil
}

func (r *ticketRepository) NextLate(ctx context.Context, now time.Time) (*ticket.Ticket, error) {
	return one(r.q(ctx).QueryRow(ctx, ticketSelect+`t.status NOT IN ('SOLVED','CLOSED')
		AND LEAST(t.answer_due_at, t.solve_due_at) < $1
		AND (NOT t.answer_late AND t.answer_due_at < $1 AND a.at IS NULL OR NOT t.solve_late AND t.solve_due_at < $1 AND t.waiting_since IS NULL)
		ORDER BY LEAST(t.answer_due_at, t.solve_due_at) LIMIT 1 FOR UPDATE OF t SKIP LOCKED`, now), scanTicket)
}

func (r *ticketRepository) AddEntry(ctx context.Context, e *ticket.Entry) error {
	_, err := r.q(ctx).Exec(ctx, `INSERT INTO customer.ticket_entries (entry_id, tenant_id, ticket_id, request_key, kind, channel, change, body,
			protected, message_id, correlation_id, created_by, created_at)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5, $6, $7, $8, $9, $10::uuid, $11, $12, $13)`, e.ID, e.TenantID, e.TicketID, nullStr(e.RequestKey), e.Kind,
		e.Channel, e.Change, e.Body, e.Protected, nullStr(e.MessageID), nullStr(GetCorrelationID(ctx)), e.CreatedBy, e.CreatedAt)
	if err != nil {
		return fmt.Errorf("ticket entry: %w", err)
	}
	return nil
}

const entrySelect = `SELECT e.entry_id::text, e.ticket_id::text, e.tenant_id::text, COALESCE(e.request_key, ''), e.kind, e.channel, e.change, e.body,
		e.protected, COALESCE(e.message_id::text, ''), COALESCE(m.status, ''), COALESCE(m.reason, ''), COALESCE(e.removed_by, ''), e.removed_at,
		e.created_by, e.created_at
	FROM customer.ticket_entries e LEFT JOIN customer.messages m ON m.message_id = e.message_id WHERE `

func scanEntry(row pgx.Row) (*ticket.Entry, error) {
	var e ticket.Entry
	return &e, row.Scan(&e.ID, &e.TicketID, &e.TenantID, &e.RequestKey, &e.Kind, &e.Channel, &e.Change, &e.Body, &e.Protected, &e.MessageID,
		&e.MessageStatus, &e.MessageReason, &e.RemovedBy, &e.RemovedAt, &e.CreatedBy, &e.CreatedAt)
}

func (r *ticketRepository) EntryByKey(ctx context.Context, ticketID, key string) (*ticket.Entry, error) {
	return one(r.q(ctx).QueryRow(ctx, entrySelect+`e.ticket_id = $1::uuid AND e.request_key = $2`, ticketID, key), scanEntry)
}

func (r *ticketRepository) Entries(ctx context.Context, tenantID, ticketID string) ([]ticket.Entry, error) {
	rows, err := r.q(ctx).Query(ctx, entrySelect+`e.tenant_id = $1::uuid AND e.ticket_id = $2::uuid ORDER BY e.entry_no`, tenantID, ticketID)
	return many(rows, err, scanEntry)
}

func (r *ticketRepository) RemoveWords(ctx context.Context, tenantID, ticketID, entryID, actor string) error {
	tag, err := r.q(ctx).Exec(ctx, `UPDATE customer.ticket_entries SET body = $4, removed_by = $5, removed_at = NOW()
		WHERE tenant_id = $1::uuid AND ticket_id = $2::uuid AND entry_id = $3::uuid AND removed_at IS NULL AND body <> '' AND kind <> 'REPLY'`,
		tenantID, ticketID, entryID, ticket.Removed, actor)
	if err != nil {
		return fmt.Errorf("remove words: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return fmt.Errorf("%w: this entry has no words that can be taken out", ticket.ErrConflict)
	}
	return nil
}
