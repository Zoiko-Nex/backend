package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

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
// outcome was TIMEOUT and which nothing since has resolved. INT-API-016 says such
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

		// TIMEOUT is the INT-API-016 case: transmitted, acceptance unknown.
		if outcome == "TIMEOUT" && time.Since(createdAt) > unresolvedGrace {
			data.Exceptions = append(data.Exceptions, recon.Exception{
				Type: recon.ExceptionUnresolvedOutcome,
				// P1: until this is settled, nobody knows whether a provisioning
				// effect happened. That is worse than a known break.
				Materiality:       "P1",
				SubjectType:       "ConnectorInvocation",
				SubjectReference:  invocationID,
				ProviderReference: idempotencyKey,
				Description: fmt.Sprintf(
					"%s timed out at %s and has not been resolved; provider state must be "+
						"queried before retrying or compensating (INT-API-016)",
					operation, createdAt.UTC().Format(time.RFC3339)),
			})
		}
	}
	if err := rows.Err(); err != nil {
		return recon.LegData{}, err
	}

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
