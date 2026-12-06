package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/integration-ecosystem/internal/domain/invocation"
	"zoikonex/integration-ecosystem/internal/scheduler"
	recon "zoikonex/integration-ecosystem/internal/usecase/reconciliation"
)

// ─── Platform leg ────────────────────────────────────────────────────────────

// PlatformLegSource supplies what ZoikoNex believes it did, from
// connector_invocations.
type PlatformLegSource struct {
	pool *pgxpool.Pool
}

// NewPlatformLegSource builds the platform leg.
func NewPlatformLegSource(pool *pgxpool.Pool) *PlatformLegSource {
	return &PlatformLegSource{pool: pool}
}

func (s *PlatformLegSource) Leg() recon.Leg { return recon.LegPlatform }

// Available is always true: this leg is this service's own table.
func (s *PlatformLegSource) Available(context.Context) bool { return true }

// unresolvedGrace is how long an ambiguous outcome may sit before it counts as
// unresolved.
//
// A timeout seen thirty seconds ago is probably a call still settling; one seen an
// hour ago is a subscriber whose provider state nobody has established. The
// window exists so a reconciliation running close behind live traffic does not
// report every in-flight retry as a break.
const unresolvedGrace = time.Hour

// Fetch reads the platform leg for a period.
//
// The valuable finding here needs no second leg at all: an invocation whose
// outcome was TIMEOUT or OUTCOME_UNKNOWN and which nothing since has resolved,
// or a call whose idempotency claim was never settled. INT-API-016 says such
// an operation must be settled by querying provider state, and an unresolved one
// is a subscriber whose state is unknown to us. A poll-only integration would
// never surface these if breaks required two legs to agree.
func (s *PlatformLegSource) Fetch(ctx context.Context, profile scheduler.ProfileDef, from, to time.Time) (recon.LegData, error) {
	data := recon.LegData{Records: map[string]recon.Record{}}

	rows, err := s.pool.Query(ctx, `
		SELECT invocation_id, connector_id, operation_name, outcome,
		       COALESCE(idempotency_key, ''), COALESCE(correlation_id, ''), created_at
		  FROM integration.connector_invocations
		 WHERE tenant_id = $1::uuid
		   AND created_at >= $2 AND created_at < $3
		 ORDER BY created_at`,
		profile.TenantID, from, to)
	if err != nil {
		return recon.LegData{}, fmt.Errorf("read invocations: %w", err)
	}
	defer rows.Close()

	// Outcomes seen per idempotency key, to detect a key that produced two
	// different answers.
	outcomesByKey := map[string]map[string]bool{}
	firstIDByKey := map[string]string{}

	for rows.Next() {
		var (
			invocationID, connectorID, operation, outcome string
			idempotencyKey, correlationID                 string
			createdAt                                     time.Time
		)
		if err := rows.Scan(&invocationID, &connectorID, &operation, &outcome,
			&idempotencyKey, &correlationID, &createdAt); err != nil {
			return recon.LegData{}, fmt.Errorf("scan invocation: %w", err)
		}
		data.RecordCount++

		reference := idempotencyKey
		if reference == "" {
			// Without an idempotency key there is nothing a provider record could
			// be matched on, so the row counts toward completeness but cannot
			// participate in a cross-leg comparison. Silently matching on the
			// invocation id would be matching on a value the provider never saw.
			reference = "invocation:" + invocationID
		} else {
			if outcomesByKey[idempotencyKey] == nil {
				outcomesByKey[idempotencyKey] = map[string]bool{}
				firstIDByKey[idempotencyKey] = invocationID
			}
			outcomesByKey[idempotencyKey][outcome] = true
		}

		data.Records[reference] = recon.Record{
			Reference: reference,
			// The ledger pairing matches on this rather than on the idempotency
			// key: a journal entry points at a payment aggregate this domain never
			// sees, but both sides carry the correlation id through the call that
			// caused the entry.
			CorrelationID: correlationID,
			SubjectType:   "ConnectorInvocation",
			OccurredAt:    createdAt,
		}
	}
	if err := rows.Err(); err != nil {
		return recon.LegData{}, err
	}

	unresolved, err := s.unresolved(ctx, profile.TenantID, from, to)
	if err != nil {
		return recon.LegData{}, err
	}
	data.Exceptions = append(data.Exceptions, unresolved...)

	for key, outcomes := range outcomesByKey {
		if len(outcomes) <= 1 {
			continue
		}
		// One idempotency key, two different recorded outcomes. Either the key was
		// reused across different requests — which INT-API-011 forbids — or the
		// same request was executed twice with different results. Both need a
		// human.
		data.Exceptions = append(data.Exceptions, recon.Exception{
			Type:             recon.ExceptionConflictingOutcome,
			Materiality:      "P1",
			SubjectType:      "ConnectorInvocation",
			SubjectReference: firstIDByKey[key],
			Description: fmt.Sprintf(
				"idempotency key produced %d different outcomes; either the key was reused "+
					"across different requests (INT-API-011) or one request executed twice",
				len(outcomes)),
		})
	}

	return data, nil
}

// unresolvedInvocation reports whether a recorded call left a provider effect
// nobody has established.
//
// TIMEOUT is the INT-API-016 case: transmitted, acceptance unknown.
// OUTCOME_UNKNOWN is the same thing said by an interpreter: a provider that
// answers in the body (Nexus) records an uncertain write as OUTCOME_UNKNOWN,
// never TIMEOUT, so checking TIMEOUT alone missed every one of them. A final
// callback settles either; a non-final one (a port on hold) does not.
func unresolvedInvocation(outcome string, completionFinal bool) bool {
	if completionFinal {
		return false
	}
	return outcome == invocation.OutcomeTimeout || outcome == invocation.OutcomeOutcomeUnknown
}

// agedWindow is the slice of history whose ambiguous outcomes this run judges:
// the run's own period, moved back by the grace window.
//
// Judging rows in [from, to) that are older than the grace window skipped every
// row created in the last grace window of a period — too young in this run, and
// outside the next run's period. Moving the window back means each row is judged
// once, by the first run in which it is old enough.
func agedWindow(from, to time.Time) (time.Time, time.Time) {
	return from.Add(-unresolvedGrace), to.Add(-unresolvedGrace)
}

// unresolved finds the provider effects in this run's aged window that nobody
// has established: ledger rows left ambiguous, and claims never settled.
func (s *PlatformLegSource) unresolved(ctx context.Context, tenantID string, from, to time.Time) ([]recon.Exception, error) {
	agedFrom, agedTo := agedWindow(from, to)
	var out []recon.Exception

	rows, err := s.pool.Query(ctx, `
		SELECT invocation_id::text, operation_name, outcome,
		       COALESCE(idempotency_key, ''), created_at, completion_final
		  FROM integration.connector_invocations
		 WHERE tenant_id = $1::uuid
		   AND created_at >= $2 AND created_at < $3
		   AND outcome IN ('TIMEOUT', 'OUTCOME_UNKNOWN')
		 ORDER BY created_at`,
		tenantID, agedFrom, agedTo)
	if err != nil {
		return nil, fmt.Errorf("read unresolved invocations: %w", err)
	}
	for rows.Next() {
		var invocationID, operation, outcome, key string
		var createdAt time.Time
		var final bool
		if err := rows.Scan(&invocationID, &operation, &outcome, &key, &createdAt, &final); err != nil {
			rows.Close()
			return nil, fmt.Errorf("scan unresolved invocation: %w", err)
		}
		if unresolvedInvocation(outcome, final) {
			out = append(out, unresolvedInvocationException(invocationID, operation, outcome, key, createdAt))
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	stuck, err := s.overduePending(ctx, tenantID, from, to)
	if err != nil {
		return nil, err
	}
	out = append(out, stuck...)

	// A claim still IN_FLIGHT past the grace window was never settled. The
	// gateway claims a key before dispatch and settles it after, in one process,
	// so either that process stopped between the two (crash, OOM kill, node
	// loss) — possibly after the request reached the provider and before any
	// ledger row was written — or settling the claim failed. Either way every
	// retry with the key is answered "in progress" indefinitely and, in the
	// first case, nothing else records the call.
	//
	// The claim is reported, never released: releasing it would let a retry send
	// the write again, and Nexus does not deduplicate (INT-API-016).
	claims, err := s.pool.Query(ctx, `
		SELECT connector_id::text, idempotency_key, created_at
		  FROM integration.invocation_idempotency_keys
		 WHERE tenant_id = $1::uuid
		   AND state = 'IN_FLIGHT'
		   AND created_at >= $2 AND created_at < $3
		 ORDER BY created_at`,
		tenantID, agedFrom, agedTo)
	if err != nil {
		return nil, fmt.Errorf("read unsettled idempotency claims: %w", err)
	}
	defer claims.Close()
	for claims.Next() {
		var connectorID, key string
		var createdAt time.Time
		if err := claims.Scan(&connectorID, &key, &createdAt); err != nil {
			return nil, fmt.Errorf("scan idempotency claim: %w", err)
		}
		out = append(out, unsettledClaimException(connectorID, key, createdAt))
	}
	return out, claims.Err()
}

// overduePending finds writes the provider accepted for later completion
// ("100 INPROGRESS") whose completing callback has not arrived within the
// operation's completion deadline.
//
// Nothing else notices them. The gateway answered PENDING, the caller was told
// the outcome would follow, and if the callback never comes — lost, refused at
// the source allowlist, or never sent — the row stays PENDING for ever. A hold
// (a port awaiting resolution) is completion_final = FALSE and still counts:
// it has not finished either.
//
// The deadline is the operation's own (connector_operations), set from the
// provider's stated completion time. An operation without one is skipped, not
// given a default: activations finish in seconds and ports in days, so any
// single default either floods on-call or hides the lost activation. The
// readiness report lists the operations that have none.
//
// Each row is judged by the run whose period contains its due time (created_at
// plus the deadline) — the same once-per-row rule as agedWindow, with a
// per-operation window instead of the fixed grace. A later run reporting the
// same row again (after a deadline change) updates the same exception, since
// the subject reference is the invocation id.
func (s *PlatformLegSource) overduePending(ctx context.Context, tenantID string, from, to time.Time) ([]recon.Exception, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT i.invocation_id::text, i.operation_name, COALESCE(i.idempotency_key, ''),
		       i.created_at, o.completion_deadline_seconds,
		       COALESCE(i.completed_outcome, '')
		  FROM integration.connector_invocations i
		  JOIN integration.connector_operations o
		    ON o.connector_id = i.connector_id
		   AND o.operation_name = i.operation_name
		   AND o.tenant_id = i.tenant_id
		 WHERE i.tenant_id = $1::uuid
		   AND i.outcome = 'PENDING'
		   AND i.completion_final = FALSE
		   AND o.completion_deadline_seconds IS NOT NULL
		   AND i.created_at + make_interval(secs => o.completion_deadline_seconds) >= $2
		   AND i.created_at + make_interval(secs => o.completion_deadline_seconds) <  $3
		 ORDER BY i.created_at`,
		tenantID, from, to)
	if err != nil {
		return nil, fmt.Errorf("read overdue pending invocations: %w", err)
	}
	defer rows.Close()

	var out []recon.Exception
	for rows.Next() {
		var invocationID, operation, key, held string
		var createdAt time.Time
		var deadline int
		if err := rows.Scan(&invocationID, &operation, &key, &createdAt, &deadline, &held); err != nil {
			return nil, fmt.Errorf("scan overdue pending invocation: %w", err)
		}
		out = append(out, overduePendingException(invocationID, operation, key, createdAt,
			time.Duration(deadline)*time.Second, held != ""))
	}
	return out, rows.Err()
}

// overduePendingException describes one write whose completion never came.
// held reports that a non-final notification did arrive — a hold, which the
// receiver records as a refusal awaiting resolution with completion_final false.
func overduePendingException(invocationID, operation, key string, createdAt time.Time, deadline time.Duration, held bool) recon.Exception {
	state := "no completing callback has been received"
	if held {
		state = "the provider reported it held and has not completed it since"
	}
	return recon.Exception{
		Type: recon.ExceptionUnresolvedOutcome,
		// P1, as for OUTCOME_UNKNOWN: the provider accepted the write and nobody
		// knows whether it was applied. For an activation that is a customer
		// without service, or a line live and unbilled (INT-TEL-006).
		Materiality:       "P1",
		SubjectType:       "ConnectorInvocation",
		SubjectReference:  invocationID,
		ProviderReference: key,
		Description: fmt.Sprintf(
			"%s was accepted for later completion at %s and is past its %s completion deadline: %s. "+
				"Check the callback endpoint (allowlist refusals) and query provider state; do not "+
				"re-send the write (INT-API-016)",
			operation, createdAt.UTC().Format(time.RFC3339), deadline, state),
	}
}

// unresolvedInvocationException describes one ambiguous ledger row.
func unresolvedInvocationException(invocationID, operation, outcome, key string, createdAt time.Time) recon.Exception {
	return recon.Exception{
		Type: recon.ExceptionUnresolvedOutcome,
		// P1: until this is settled, nobody knows whether a provisioning
		// effect happened. That is worse than a known break.
		Materiality:       "P1",
		SubjectType:       "ConnectorInvocation",
		SubjectReference:  invocationID,
		ProviderReference: key,
		Description: fmt.Sprintf(
			"%s ended %s at %s and has not been resolved; provider state must be "+
				"queried before retrying or compensating (INT-API-016)",
			operation, outcome, createdAt.UTC().Format(time.RFC3339)),
	}
}

// unsettledClaimException describes one stuck claim. The subject reference is
// stable across runs, so a later run updates the same exception rather than
// opening another.
func unsettledClaimException(connectorID, key string, claimedAt time.Time) recon.Exception {
	return recon.Exception{
		Type:              recon.ExceptionUnresolvedOutcome,
		Materiality:       "P1",
		SubjectType:       "IdempotencyClaim",
		SubjectReference:  "claim:" + connectorID + ":" + key,
		ProviderReference: key,
		Description: fmt.Sprintf(
			"a call on connector %s claimed at %s was never settled: the process stopped while "+
				"it was in flight (it may have reached the provider with no ledger record) or "+
				"settling the claim failed; query provider state before releasing the claim or "+
				"retrying (INT-API-016)",
			connectorID, claimedAt.UTC().Format(time.RFC3339)),
	}
}

// ─── Provider leg ────────────────────────────────────────────────────────────

// ProviderLegSource supplies the provider's own account, from
// inbound_webhook_events.
type ProviderLegSource struct {
	pool *pgxpool.Pool
}

// NewProviderLegSource builds the provider leg.
func NewProviderLegSource(pool *pgxpool.Pool) *ProviderLegSource {
	return &ProviderLegSource{pool: pool}
}

func (s *ProviderLegSource) Leg() recon.Leg { return recon.LegProvider }

// Available reports whether this deployment actually receives provider events.
//
// It is a query rather than a constant because a poll-only provider produces no
// inbound events, and an empty table is then correct rather than a coverage gap
// caused by misconfiguration. Reporting the leg as available and empty would make
// every platform record a PLATFORM_ONLY break — hundreds of false exceptions,
// which is worse than admitting the leg is not there.
func (s *ProviderLegSource) Available(ctx context.Context) bool {
	var exists bool
	err := s.pool.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM integration.inbound_webhook_events LIMIT 1)`).Scan(&exists)
	return err == nil && exists
}

// Fetch reads the provider leg for a period.
func (s *ProviderLegSource) Fetch(ctx context.Context, profile scheduler.ProfileDef, from, to time.Time) (recon.LegData, error) {
	data := recon.LegData{Records: map[string]recon.Record{}}

	rows, err := s.pool.Query(ctx, `
		SELECT inbound_event_id, provider_event_id, provider_event_type, received_at
		  FROM integration.inbound_webhook_events
		 WHERE tenant_id = $1::uuid
		   AND received_at >= $2 AND received_at < $3
		 ORDER BY received_at`,
		profile.TenantID, from, to)
	if err != nil {
		return recon.LegData{}, fmt.Errorf("read inbound events: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var inboundID, providerEventID, eventType string
		var receivedAt time.Time
		if err := rows.Scan(&inboundID, &providerEventID, &eventType, &receivedAt); err != nil {
			return recon.LegData{}, fmt.Errorf("scan inbound event: %w", err)
		}
		data.RecordCount++
		data.Records[providerEventID] = recon.Record{
			Reference:         providerEventID,
			SubjectType:       "InboundWebhookEvent",
			ProviderReference: providerEventID,
			OccurredAt:        receivedAt,
		}
	}
	return data, rows.Err()
}

// ─── Exception store ─────────────────────────────────────────────────────────

// ExceptionRepository persists reconciliation breaks (INT-REC-003).
type ExceptionRepository struct {
	pool *pgxpool.Pool
}

// NewExceptionRepository builds the store.
func NewExceptionRepository(pool *pgxpool.Pool) *ExceptionRepository {
	return &ExceptionRepository{pool: pool}
}

// RecordException upserts a break.
//
// The same break found by a later run updates the existing row rather than
// creating a second. occurrence_count and last_seen_at are what turn a list of
// breaks into an aging report: a break seen once may be timing, a break seen
// twenty times is a defect, and two hundred rows for one problem is neither.
func (r *ExceptionRepository) RecordException(ctx context.Context, runID, profileID, tenantID string, e recon.Exception) error {
	materiality := e.Materiality
	if materiality == "" {
		materiality = "P3"
	}

	_, err := r.pool.Exec(ctx, `
		INSERT INTO integration.reconciliation_exceptions
		    (run_id, tenant_id, profile_id, exception_type, materiality,
		     subject_type, subject_reference, provider_reference,
		     variance_minor_units, currency_code, description, status)
		VALUES (NULLIF($1,'')::uuid, $2::uuid, $3::uuid, $4, $5,
		        NULLIF($6,''), NULLIF($7,''), NULLIF($8,''),
		        $9, NULLIF($10,''), $11, 'OPEN')
		ON CONFLICT (profile_id, exception_type, COALESCE(subject_reference, ''))
		    WHERE status IN ('OPEN','INVESTIGATING')
		DO UPDATE SET
		    last_seen_at = NOW(),
		    occurrence_count = integration.reconciliation_exceptions.occurrence_count + 1,
		    -- Materiality can escalate on repetition but never de-escalate: a break
		    -- that was P1 once does not become P3 because a later run described it
		    -- less urgently.
		    --
		    -- LEAST works here because P1 < P2 < P3 < P4 sorts the same lexically as
		    -- it does by severity, so the smaller string is the more severe. That is
		    -- a coincidence of the naming, not a property to rely on elsewhere.
		    materiality = LEAST(integration.reconciliation_exceptions.materiality, EXCLUDED.materiality)`,
		runID, tenantID, profileID, string(e.Type), materiality,
		e.SubjectType, e.SubjectReference, e.ProviderReference,
		e.VarianceMinorUnits, e.CurrencyCode, truncate(e.Description, 1000))
	if err != nil {
		return fmt.Errorf("record reconciliation exception: %w", err)
	}
	return nil
}

var (
	_ recon.LegSource      = (*PlatformLegSource)(nil)
	_ recon.LegSource      = (*ProviderLegSource)(nil)
	_ recon.ExceptionStore = (*ExceptionRepository)(nil)
)
