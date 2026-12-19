// Package dto defines the Data Transfer Objects for Domain 18 public API surface.
//
// ARCHITECTURE RULE: Only types in this package may be serialised to JSON and
// returned to API consumers. Internal model types (model.NormalisedRecord, etc.)
// are strictly forbidden from crossing the API boundary. This protects consumers
// from internal schema changes and prevents data leakage.
//
// Field Budget:
//   - normalisedUsageResponse: 8 fields (down from 18+ in the raw model)
//   - suspenseItemResponse:    6 fields
//   - All optional fields use pointer types so omitempty eliminates null noise
package dto

import "time"

// ─────────────────────────────────────────────────────────────────────────────
// Ingest (POST /v1/ingest)
// ─────────────────────────────────────────────────────────────────────────────

// IngestRequest is the validated inbound payload for CDR ingestion.
// Network elements post raw events here; the mediation pipeline normalises them.
type IngestRequest struct {
	// EventID is the idempotency key. Duplicate EventIDs within a 24h window
	// are deduplicated without error — safe for at-least-once delivery from MSC/P-GW.
	EventID string `json:"event_id" validate:"required,uuid4"`

	// NetworkElement identifies the source network function (e.g. "pgw-sg-01").
	NetworkElement string `json:"network_element" validate:"required,max=64"`

	// OccurredAt is the event timestamp from the network element clock.
	// Must be within ±5 minutes of server time to guard against clock drift attacks.
	OccurredAt time.Time `json:"occurred_at" validate:"required"`

	// Events is the CDR batch. Max 500 events per request to bound memory allocation.
	Events []RawEvent `json:"events" validate:"required,min=1,max=500,dive"`
}

// RawEvent is a single CDR entry within an ingest batch.
type RawEvent struct {
	SubscriberID string                 `json:"subscriber_id" validate:"required,max=64"`
	UsageType    string                 `json:"usage_type"    validate:"required,oneof=VOICE DATA SMS MMS ROAMING_DATA"`
	Quantity     float64                `json:"quantity"      validate:"required,gt=0"`
	Unit         string                 `json:"unit"          validate:"required,oneof=SECONDS BYTES COUNT"`
	StartAt      time.Time              `json:"start_at"      validate:"required"`
	EndAt        *time.Time             `json:"end_at"`                                  // Nullable for SMS/instantaneous
	Metadata     map[string]interface{} `json:"metadata,omitempty" validate:"omitempty"` // Pass-through for network-specific fields
}

// IngestResponse is returned after successful CDR batch acceptance.
// It does not confirm mediation — only that the CDRs entered the pipeline.
type IngestResponse struct {
	AcceptedCount  int                   `json:"accepted_count"`
	RejectedCount  int                   `json:"rejected_count"`
	PipelineJobID  string                `json:"pipeline_job_id"`           // For async status polling
	CorrelationID  string                `json:"correlation_id"`            // Matches X-Correlation-ID header
	RejectedEvents []RejectedEventDetail `json:"rejected_events,omitempty"` // Only present if RejectedCount > 0
}

// RejectedEventDetail describes a single CDR that was rejected at the ingest boundary.
type RejectedEventDetail struct {
	SubscriberID string `json:"subscriber_id"`
	Reason       string `json:"reason"`
	Code         string `json:"code"` // Structured code e.g. "INVALID_UNIT", "NEGATIVE_QUANTITY"
}

// ─────────────────────────────────────────────────────────────────────────────
// Normalised Usage (GET /v1/normalised)
// ─────────────────────────────────────────────────────────────────────────────

// NormalisedUsageResponse is the Mediation-Lean DTO for a single usage record.
//
// FIELD BUDGET: 8 core fields. This is a deliberate constraint.
// Before adding a field here, justify it against the field classification matrix:
//   - Legal-Mandatory:  Must expose (regulatory/billing)
//   - Business-Required: Expose with explicit consumer justification
//   - Internal-Only:    NEVER expose (TenantID, TraceID, tower IDs, etc.)
//
// Payload target: ~320 bytes per record (down from ~1.2KB raw model JSON).
// At 1,000 records: ~320KB uncompressed → ~12KB after Gzip L5 (vs 1.2MB → 45KB).
type NormalisedUsageResponse struct {
	// ID is the record's own resource identifier. It has to be here: rating a
	// record is POST /v1/usage/normalised/{id}/rate, so without it the rate
	// action is unreachable from the list that shows what needs rating. This is
	// a public resource key, not internal metadata — the anti-leakage rule
	// targets TenantID, TraceID and CorrelationID, which remain absent.
	ID string `json:"id"`

	// SubscriberID identifies the end user. Legal-Mandatory for billing.
	SubscriberID string `json:"subscriber_id"`

	// UsageType is the service category. Legal-Mandatory for itemised billing.
	UsageType string `json:"usage_type"`

	// Quantity is the consumed amount in the specified Unit. Legal-Mandatory.
	Quantity float64 `json:"quantity"`

	// Unit qualifies Quantity (SECONDS | BYTES | COUNT). Legal-Mandatory.
	Unit string `json:"unit"`

	// StartAt is the service start timestamp in RFC3339 UTC. Legal-Mandatory.
	StartAt time.Time `json:"start_at"`

	// EndAt is the service end timestamp. Nil for instantaneous events (SMS).
	// Uses pointer + omitempty to suppress the field entirely when null,
	// saving ~25 bytes per SMS record in high-volume batches.
	EndAt *time.Time `json:"end_at,omitempty"`

	// Status is the mediation lifecycle state. Business-Required for UI display.
	// Values: NORMALISED | RATED | DISPUTED
	Status string `json:"status"`

	// RatedAmountMinorUnits is the billed value in integer minor units (ZN-ADR-011:
	// money is never a float — a JSON float would lose exactness). Paired with
	// RatedCurrencyCode (ISO 4217). Nil until the rating engine processes the record;
	// pointer + omitempty suppresses it on unrated records in mixed-status batches.
	RatedAmountMinorUnits *int64  `json:"rated_amount_minor_units,omitempty"`
	RatedCurrencyCode     *string `json:"rated_currency_code,omitempty"`

	// RoamingPartner is conditionally included only for ROAMING_DATA records.
	// Nil for domestic usage — omitempty suppresses it entirely, saving bytes
	// on the ~95% of records that are domestic.
	RoamingPartner *string `json:"roaming_partner,omitempty"`
}

// NormalisedUsageListResponse is the paginated envelope for GET /v1/normalised.
// Always use an envelope — never return a bare JSON array. Envelopes allow
// adding pagination, metadata, and versioning without breaking consumers.
type NormalisedUsageListResponse struct {
	Data       []NormalisedUsageResponse `json:"data"`
	Pagination PaginationMeta            `json:"pagination"`
	Meta       ResponseMeta              `json:"meta"`
}

// ─────────────────────────────────────────────────────────────────────────────
// Suspense (GET /v1/suspense)
// ─────────────────────────────────────────────────────────────────────────────

// SuspenseItemResponse is the DTO for a quarantined CDR that failed mediation.
// It exposes the minimum needed for operations teams to investigate and remediate.
//
// SECURITY NOTE: OriginalCDR is redacted in this DTO. Raw CDR data may contain
// network-internal identifiers. Full CDR is available on the internal ops API only.
type SuspenseItemResponse struct {
	// ID is the suspense queue record identifier for remediation reference.
	ID string `json:"id"`

	// SubscriberID may be nil if subscriber identity could not be resolved
	// (e.g. the CDR carried an unknown IMSI).
	SubscriberID *string `json:"subscriber_id,omitempty"`

	// SuspenseCode is the structured failure code for programmatic handling.
	// Example codes: UNKNOWN_SUBSCRIBER | INVALID_USAGE_TYPE | DUPLICATE_CDR |
	//                RATING_PLAN_MISSING | QUANTITY_OVERFLOW
	SuspenseCode string `json:"suspense_code"`

	// SuspenseReason is a human-readable description for ops dashboards.
	SuspenseReason string `json:"suspense_reason"`

	// RetryCount tracks automated remediation attempts.
	RetryCount int `json:"retry_count"`

	// SuspendedAt is when the record entered the suspense queue.
	SuspendedAt time.Time `json:"suspended_at"`
}

// SuspenseListResponse is the paginated envelope for GET /v1/suspense.
type SuspenseListResponse struct {
	Data       []SuspenseItemResponse `json:"data"`
	Pagination PaginationMeta         `json:"pagination"`
	Meta       ResponseMeta           `json:"meta"`
}

// ─────────────────────────────────────────────────────────────────────────────
// Shared Envelope Types
// ─────────────────────────────────────────────────────────────────────────────

// PaginationMeta carries offset-based pagination state.
// Offset pagination is appropriate for Domain 18 because billing report consumers
// need deterministic page boundaries (cursor-based pages shift when new records arrive).
type PaginationMeta struct {
	Offset  int  `json:"offset"`
	Limit   int  `json:"limit"`
	Total   int  `json:"total"`    // Total records matching the filter
	HasMore bool `json:"has_more"` // True if more pages exist beyond this one
}

// ResponseMeta carries service-level metadata for observability and debugging.
// Kept intentionally small — only what consumers need. No internal trace IDs here.
type ResponseMeta struct {
	// RequestID is a consumer-visible correlation token. Clients should log this
	// and include it in support requests. It is NOT the internal TraceID.
	RequestID string `json:"request_id"`

	// ServiceVersion allows consumers to detect when the API has been upgraded.
	ServiceVersion string `json:"service_version"`

	// RecordCount is the number of items in Data for this page (convenience field).
	RecordCount int `json:"record_count"`
}

// ─────────────────────────────────────────────────────────────────────────────
// Error Response
// ─────────────────────────────────────────────────────────────────────────────

// ErrorResponse is the canonical error envelope for all 4xx and 5xx responses.
// All error responses must use this shape — never return raw error strings.
type ErrorResponse struct {
	Code     string        `json:"code"`              // Machine-readable: "VALIDATION_ERROR"
	Message  string        `json:"message"`           // Human-readable summary
	Details  []ErrorDetail `json:"details,omitempty"` // Field-level errors for 400s
	TraceRef string        `json:"trace_ref"`         // Opaque ref for internal log correlation
}

// ErrorDetail describes a single field-level validation failure.
type ErrorDetail struct {
	Field   string `json:"field"`
	Message string `json:"message"`
	Code    string `json:"code"` // e.g. "REQUIRED", "MAX_LENGTH", "INVALID_FORMAT"
}

// ─────────────────────────────────────────────────────────────────────────────
// Rated Usage (GET /v1/usage/rated)
// ─────────────────────────────────────────────────────────────────────────────

// RatedUsageResponse is the external view of a rated CDR.
//
// Same anti-leakage rule as NormalisedUsageResponse: TenantID, BrandID,
// RawRecordID, CorrelationID and RatedBy are internal audit identifiers and are
// absent from the wire by construction, not by omitempty. Money stays in
// integer minor units (ZN-ADR-011) — a JSON float would lose exactness.
type RatedUsageResponse struct {
	ID           string `json:"id"`
	NormalisedID string `json:"normalised_id"`
	UsageType    string `json:"usage_type"`

	IsBillable        bool   `json:"is_billable"`
	NonBillableReason string `json:"non_billable_reason,omitempty"`

	ProductID        string `json:"product_id,omitempty"`
	CatalogVersionID string `json:"catalog_version_id,omitempty"`
	ChargeCode       string `json:"charge_code,omitempty"`

	AllowanceID       string  `json:"allowance_id,omitempty"`
	AllowanceConsumed float64 `json:"allowance_consumed,omitempty"`
	AllowanceUnit     string  `json:"allowance_unit,omitempty"`

	RatePerUnit            int64   `json:"rate_per_unit"`
	QuantityRated          float64 `json:"quantity_rated"`
	ChargeAmountMinorUnits int64   `json:"charge_amount_minor_units"`
	CurrencyCode           string  `json:"currency_code"`

	TaxCategory         string `json:"tax_category,omitempty"`
	TaxRateBps          int    `json:"tax_rate_bps"`
	TaxAmountMinorUnits int64  `json:"tax_amount_minor_units"`

	PartnerCostMinorUnits int64  `json:"partner_cost_minor_units,omitempty"`
	PartnerCurrencyCode   string `json:"partner_currency_code,omitempty"`
	PartnerID             string `json:"partner_id,omitempty"`

	JurisdictionCode string    `json:"jurisdiction_code,omitempty"`
	EvidenceID       string    `json:"evidence_id,omitempty"`
	RatedAt          time.Time `json:"rated_at"`
	Version          int       `json:"version"`
}

// RatedUsageListResponse is the paginated envelope for GET /v1/usage/rated.
type RatedUsageListResponse struct {
	Data       []RatedUsageResponse `json:"data"`
	Pagination PaginationMeta       `json:"pagination"`
	Meta       ResponseMeta         `json:"meta"`
}
