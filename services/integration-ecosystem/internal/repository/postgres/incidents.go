package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"zoikonex/integration-ecosystem/internal/domain/outbox"

	domincident "zoikonex/integration-ecosystem/internal/domain/incident"
	domrecon "zoikonex/integration-ecosystem/internal/domain/reconciliation"
)

// Incident is one row of integration.incidents, as an operator reads it.
type Incident struct {
	IncidentID     string     `json:"incident_id"`
	PartnerName    string     `json:"partner_name"`
	Severity       string     `json:"severity"`
	Title          string     `json:"title"`
	Description    string     `json:"description"`
	Status         string     `json:"status"`
	CreatedAt      time.Time  `json:"created_at"`
	Owner          string     `json:"owner,omitempty"`
	ResolutionNote string     `json:"resolution_note,omitempty"`
	ResolvedBy     string     `json:"resolved_by,omitempty"`
	ResolvedAt     *time.Time `json:"resolved_at,omitempty"`
	UpdatedBy      string     `json:"updated_by,omitempty"`
	UpdatedAt      *time.Time `json:"updated_at,omitempty"`
}

const incidentColumns = `
	incident_id::text, partner_name, severity, title, description, status, created_at,
	COALESCE(owner, ''), COALESCE(resolution_note, ''), COALESCE(resolved_by, ''), resolved_at,
	COALESCE(updated_by, ''), updated_at`

func scanIncident(row pgx.Row) (Incident, error) {
	var i Incident
	err := row.Scan(&i.IncidentID, &i.PartnerName, &i.Severity, &i.Title, &i.Description,
		&i.Status, &i.CreatedAt, &i.Owner, &i.ResolutionNote, &i.ResolvedBy, &i.ResolvedAt,
		&i.UpdatedBy, &i.UpdatedAt)
	return i, err
}

// Incident events (P0-4: written through the outbox in the same transaction as
// the incident row). They are what on-call routing consumes: a pager or chat
// integration subscribes to integration.incident.opened.v1 rather than polling
// GET /v1/incidents, and to status_changed.v1 to acknowledge or clear the page.
const (
	eventIncidentOpened        = "IncidentOpened"
	eventIncidentStatusChanged = "IncidentStatusChanged"
)

// IncidentOpenedPayload is the payload of integration.incident.opened.v1.
// Everything in it is written by this service — titles and descriptions carry
// connector ids, counts and operation names, never subscriber data.
type IncidentOpenedPayload struct {
	IncidentID  string    `json:"incident_id"`
	PartnerName string    `json:"partner_name"`
	Severity    string    `json:"severity"`
	Title       string    `json:"title"`
	Description string    `json:"description"`
	OpenedAt    time.Time `json:"opened_at"`
}

// IncidentStatusChangedPayload is the payload of
// integration.incident.status_changed.v1. The resolution note is not carried:
// it is free text written by a person and may name a subscriber; consumers that
// need it read the incident.
type IncidentStatusChangedPayload struct {
	IncidentID string    `json:"incident_id"`
	Severity   string    `json:"severity"`
	Title      string    `json:"title"`
	FromStatus string    `json:"from_status"`
	ToStatus   string    `json:"to_status"`
	ChangedBy  string    `json:"changed_by"`
	ChangedAt  time.Time `json:"changed_at"`
}

// writeIncidentEvent writes one incident event to the outbox inside tx. The
// tenant goes in the context because the outbox envelope reads it from there,
// and the scheduler's context carries none.
func writeIncidentEvent(ctx context.Context, tx pgx.Tx, tenantID, incidentID, eventType string, payload any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("incident event: %w", err)
	}
	ctx = context.WithValue(context.WithValue(ctx, TenantIDKey, tenantID), txKey, tx)
	if err := (&outboxRepository{}).Create(ctx, &outbox.Outbox{
		AggregateType: "Incident", AggregateID: incidentID,
		EventType: eventType, PayloadJSON: string(body),
	}); err != nil {
		return fmt.Errorf("incident event: %w", err)
	}
	return nil
}

// insertIncident opens an incident inside tx and writes its opened event. With
// onlyIfNoneOpen it opens nothing while an incident with the same tenant,
// partner and title is OPEN or INVESTIGATING, and reports false.
func insertIncident(ctx context.Context, tx pgx.Tx, tenantID, partnerName, severity, title, description string, onlyIfNoneOpen bool) (bool, error) {
	guard := ""
	if onlyIfNoneOpen {
		guard = `
		 WHERE NOT EXISTS (
		       SELECT 1 FROM integration.incidents
		        WHERE tenant_id = $1::uuid AND partner_name = $2::text AND title = $4::text
		          AND status IN ('OPEN', 'INVESTIGATING'))`
	}
	var id string
	var openedAt time.Time
	// Every parameter is cast: $2 and $4 appear both in the select list and in
	// the guard, and without a declared type Postgres deduces a different one
	// for each use and refuses the statement (SQLSTATE 42P08).
	err := tx.QueryRow(ctx, `
		INSERT INTO integration.incidents
		    (tenant_id, partner_name, severity, title, description, status)
		SELECT $1::uuid, $2::text, $3::text, $4::text, $5::text, 'OPEN'`+guard+`
		RETURNING incident_id::text, created_at`,
		tenantID, partnerName, severity, title, description).Scan(&id, &openedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("raise incident: %w", err)
	}
	if err := writeIncidentEvent(ctx, tx, tenantID, id, eventIncidentOpened, IncidentOpenedPayload{
		IncidentID: id, PartnerName: partnerName, Severity: severity,
		Title: title, Description: description, OpenedAt: openedAt,
	}); err != nil {
		return false, err
	}
	return true, nil
}

// ListIncidents returns the tenant's incidents, most severe and newest first.
// An empty status returns every status.
func (r *ExtRepository) ListIncidents(ctx context.Context, tenantID, status string, limit int) ([]Incident, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT `+incidentColumns+`
		  FROM integration.incidents
		 WHERE tenant_id = $1::uuid
		   AND ($2::text = '' OR status = $2::text)
		 ORDER BY severity, created_at DESC
		 LIMIT $3`,
		tenantID, strings.ToUpper(status), limit)
	if err != nil {
		return nil, fmt.Errorf("list incidents: %w", err)
	}
	defer rows.Close()
	out := make([]Incident, 0)
	for rows.Next() {
		i, err := scanIncident(rows)
		if err != nil {
			return nil, fmt.Errorf("scan incident: %w", err)
		}
		out = append(out, i)
	}
	return out, rows.Err()
}

// ReconException is one reconciliation break, with its age and workflow state.
type ReconException struct {
	ExceptionID       string     `json:"exception_id"`
	RunID             string     `json:"run_id"`
	ProfileID         string     `json:"profile_id"`
	ExceptionType     string     `json:"exception_type"`
	Materiality       string     `json:"materiality"`
	SubjectType       string     `json:"subject_type,omitempty"`
	SubjectReference  string     `json:"subject_reference,omitempty"`
	ProviderReference string     `json:"provider_reference,omitempty"`
	VarianceMinor     *int64     `json:"variance_minor_units,omitempty"`
	CurrencyCode      string     `json:"currency_code,omitempty"`
	Description       string     `json:"description"`
	Status            string     `json:"status"`
	Owner             string     `json:"owner,omitempty"`
	ResolutionNote    string     `json:"resolution_note,omitempty"`
	ResolvedBy        string     `json:"resolved_by,omitempty"`
	ResolvedAt        *time.Time `json:"resolved_at,omitempty"`
	FirstDetectedAt   time.Time  `json:"first_detected_at"`
	LastSeenAt        time.Time  `json:"last_seen_at"`
	OccurrenceCount   int        `json:"occurrence_count"`
}

const reconExceptionColumns = `
	exception_id::text, run_id::text, profile_id::text, exception_type, materiality,
	COALESCE(subject_type, ''), COALESCE(subject_reference, ''), COALESCE(provider_reference, ''),
	variance_minor_units, COALESCE(currency_code, ''), description, status,
	COALESCE(owner, ''), COALESCE(resolution_note, ''), COALESCE(resolved_by, ''), resolved_at,
	first_detected_at, last_seen_at, occurrence_count`

func scanReconException(row pgx.Row) (ReconException, error) {
	var e ReconException
	err := row.Scan(&e.ExceptionID, &e.RunID, &e.ProfileID, &e.ExceptionType, &e.Materiality,
		&e.SubjectType, &e.SubjectReference, &e.ProviderReference,
		&e.VarianceMinor, &e.CurrencyCode, &e.Description, &e.Status,
		&e.Owner, &e.ResolutionNote, &e.ResolvedBy, &e.ResolvedAt,
		&e.FirstDetectedAt, &e.LastSeenAt, &e.OccurrenceCount)
	return e, err
}

// ListReconciliationExceptions returns the tenant's breaks, most material and
// oldest first — the order they should be worked in. Empty filters match all.
func (r *ExtRepository) ListReconciliationExceptions(ctx context.Context, tenantID, status, materiality string, limit int) ([]ReconException, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT `+reconExceptionColumns+`
		  FROM integration.reconciliation_exceptions
		 WHERE tenant_id = $1::uuid
		   AND ($2::text = '' OR status = $2::text)
		   AND ($3::text = '' OR materiality = $3::text)
		 ORDER BY materiality, first_detected_at
		 LIMIT $4`,
		tenantID, strings.ToUpper(status), strings.ToUpper(materiality), limit)
	if err != nil {
		return nil, fmt.Errorf("list reconciliation exceptions: %w", err)
	}
	defer rows.Close()
	out := make([]ReconException, 0)
	for rows.Next() {
		e, err := scanReconException(rows)
		if err != nil {
			return nil, fmt.Errorf("scan reconciliation exception: %w", err)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// ErrExceptionNotFound — no exception with that id for this tenant.
var ErrExceptionNotFound = errors.New("reconciliation exception not found")

// ErrExceptionChanged — the exception's status changed between read and update.
var ErrExceptionChanged = errors.New("reconciliation exception changed concurrently; read it again")

// TransitionReconciliationException moves an exception through its workflow.
// Taking it for investigation records the actor as owner; resolving records who,
// when and the note (the table's ck_exception_resolution_attributable demands
// all three). The UPDATE is conditional on the status that was validated.
func (r *ExtRepository) TransitionReconciliationException(ctx context.Context, tenantID, exceptionID, to, actor, note string) (ReconException, error) {
	var from string
	err := r.pool.QueryRow(ctx, `
		SELECT status FROM integration.reconciliation_exceptions
		 WHERE tenant_id = $1::uuid AND exception_id = $2::uuid`,
		tenantID, exceptionID).Scan(&from)
	if errors.Is(err, pgx.ErrNoRows) {
		return ReconException{}, ErrExceptionNotFound
	}
	if err != nil {
		return ReconException{}, fmt.Errorf("read reconciliation exception: %w", err)
	}
	if err := domrecon.CheckExceptionTransition(from, to, note); err != nil {
		return ReconException{}, err
	}

	var query string
	switch to {
	case domrecon.ExceptionInvestigating:
		query = `
		UPDATE integration.reconciliation_exceptions
		   SET status = 'INVESTIGATING', owner = $4
		 WHERE tenant_id = $1::uuid AND exception_id = $2::uuid AND status = $3
		RETURNING ` + reconExceptionColumns
	default: // RESOLVED, the only other transition CheckExceptionTransition allows
		query = `
		UPDATE integration.reconciliation_exceptions
		   SET status = 'RESOLVED', owner = COALESCE(owner, $4),
		       resolved_by = $4, resolved_at = NOW(), resolution_note = $5
		 WHERE tenant_id = $1::uuid AND exception_id = $2::uuid AND status = $3
		RETURNING ` + reconExceptionColumns
	}
	args := []any{tenantID, exceptionID, from, actor}
	if to == domrecon.ExceptionResolved {
		args = append(args, strings.TrimSpace(note))
	}
	e, err := scanReconException(r.pool.QueryRow(ctx, query, args...))
	if errors.Is(err, pgx.ErrNoRows) {
		return ReconException{}, ErrExceptionChanged
	}
	if err != nil {
		return ReconException{}, fmt.Errorf("update reconciliation exception: %w", err)
	}
	return e, nil
}

// ErrIncidentNotFound — no incident with that id for this tenant.
var ErrIncidentNotFound = errors.New("incident not found")

// ErrIncidentChanged — the incident's status changed between read and update.
var ErrIncidentChanged = errors.New("incident changed concurrently; read it again")

// TransitionIncident moves an incident through its workflow, attributing the
// change. The UPDATE is conditional on the status that was validated.
func (r *ExtRepository) TransitionIncident(ctx context.Context, tenantID, incidentID, to, actor, note string) (Incident, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return Incident{}, fmt.Errorf("update incident: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var from string
	err = tx.QueryRow(ctx, `
		SELECT status FROM integration.incidents
		 WHERE tenant_id = $1::uuid AND incident_id = $2::uuid`,
		tenantID, incidentID).Scan(&from)
	if errors.Is(err, pgx.ErrNoRows) {
		return Incident{}, ErrIncidentNotFound
	}
	if err != nil {
		return Incident{}, fmt.Errorf("read incident: %w", err)
	}
	to = strings.ToUpper(strings.TrimSpace(to))
	if err := domincident.CheckTransition(from, to, note); err != nil {
		return Incident{}, err
	}

	// Each branch sets exactly the columns its transition owns; CLOSED never
	// rewrites the resolution. The note ($6) is bound only where it is used: an
	// unreferenced parameter has no type and Postgres refuses the statement.
	args := []any{tenantID, incidentID, from, actor, to}
	var set string
	switch to {
	case domincident.StatusInvestigating:
		set = `owner = $4`
	case domincident.StatusResolved:
		set = `owner = COALESCE(owner, $4), resolved_by = $4, resolved_at = NOW(), resolution_note = $6`
		args = append(args, strings.TrimSpace(note))
	default: // CLOSED
		set = `owner = COALESCE(owner, $4)`
	}
	i, err := scanIncident(tx.QueryRow(ctx, `
		UPDATE integration.incidents
		   SET status = $5, `+set+`, updated_by = $4, updated_at = NOW()
		 WHERE tenant_id = $1::uuid AND incident_id = $2::uuid AND status = $3
		RETURNING `+incidentColumns, args...))
	if errors.Is(err, pgx.ErrNoRows) {
		return Incident{}, ErrIncidentChanged
	}
	if err != nil {
		return Incident{}, fmt.Errorf("update incident: %w", err)
	}
	changedAt := time.Now().UTC()
	if i.UpdatedAt != nil {
		changedAt = *i.UpdatedAt
	}
	if err := writeIncidentEvent(ctx, tx, tenantID, i.IncidentID, eventIncidentStatusChanged, IncidentStatusChangedPayload{
		IncidentID: i.IncidentID, Severity: i.Severity, Title: i.Title,
		FromStatus: from, ToStatus: i.Status, ChangedBy: actor, ChangedAt: changedAt,
	}); err != nil {
		return Incident{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Incident{}, fmt.Errorf("update incident: commit: %w", err)
	}
	return i, nil
}
