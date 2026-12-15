package dto

import "time"

// The wire forms of activations, operations, invocations and result codes
// (ZN-ADR-018): the domain records minus tenant/brand scoping, residency,
// correlation ids, idempotency keys and request URLs, which are platform
// internals. Field names are the domain's, so clients see no other change.

type ApprovalResponse struct {
	ApprovalID       string    `json:"approval_id"`
	ActivationID     string    `json:"activation_id"`
	ApprovalRole     string    `json:"approval_role"`
	ApproverIdentity string    `json:"approver_identity"`
	Decision         string    `json:"decision"`
	Note             string    `json:"note,omitempty"`
	EvidenceRef      string    `json:"evidence_ref,omitempty"`
	DecidedAt        time.Time `json:"decided_at"`
	Override         string    `json:"override_reason,omitempty"`
}

type ActivationResponse struct {
	ActivationID          string             `json:"activation_id"`
	ConnectorID           string             `json:"connector_id"`
	Environment           string             `json:"environment"`
	MakerIdentity         string             `json:"maker_identity"`
	MakerAt               time.Time          `json:"maker_at"`
	AdapterVersion        string             `json:"adapter_version,omitempty"`
	QualificationStatus   string             `json:"qualification_status"`
	QualificationSuite    string             `json:"qualification_suite,omitempty"`
	QualificationDigest   string             `json:"qualification_digest,omitempty"`
	QualificationAt       *time.Time         `json:"qualification_at,omitempty"`
	QualificationOverride string             `json:"qualification_override_reason,omitempty"`
	ApprovalsComplete     bool               `json:"approvals_complete"`
	CheckerIdentity       string             `json:"checker_identity,omitempty"`
	CheckedAt             *time.Time         `json:"checked_at,omitempty"`
	CheckerOverride       string             `json:"checker_override_reason,omitempty"`
	State                 string             `json:"state"`
	RejectReason          string             `json:"reject_reason,omitempty"`
	EvidenceRef           string             `json:"evidence_ref,omitempty"`
	CreatedAt             time.Time          `json:"created_at"`
	UpdatedAt             time.Time          `json:"updated_at"`
	Version               int                `json:"version"`
	Approvals             []ApprovalResponse `json:"approvals,omitempty"`
}

type OperationResponse struct {
	OperationID   string            `json:"operation_id"`
	ConnectorID   string            `json:"connector_id"`
	OperationName string            `json:"operation_name"`
	HTTPMethod    string            `json:"http_method"`
	PathTemplate  string            `json:"path_template"`
	StaticHeaders map[string]string `json:"static_headers,omitempty"`
	TimeoutMs     int               `json:"timeout_ms,omitempty"`
	IsRetryable   bool              `json:"is_retryable"`
	// Always present: null tells the operator the provider has not stated a
	// completion time, which is itself a G6 gap.
	CompletionDeadlineSeconds *int       `json:"completion_deadline_seconds"`
	CertificationStatus       string     `json:"certification_status"`
	CertifiedAt               *time.Time `json:"certified_at,omitempty"`
	CertifiedBy               string     `json:"certified_by,omitempty"`
	Description               string     `json:"description,omitempty"`
	CreatedAt                 time.Time  `json:"created_at"`
	UpdatedAt                 time.Time  `json:"updated_at"`
	Version                   int        `json:"version"`
}

type InvocationResponse struct {
	InvocationID          string    `json:"invocation_id"`
	ConnectorID           string    `json:"connector_id"`
	OperationName         string    `json:"operation_name"`
	ProviderName          string    `json:"provider_name"`
	HTTPMethod            string    `json:"http_method"`
	RequestBytes          int       `json:"request_bytes"`
	ResponseStatus        int       `json:"response_status,omitempty"`
	ResponseBytes         int       `json:"response_bytes"`
	Attempts              int       `json:"attempts"`
	DurationMs            int       `json:"duration_ms"`
	Outcome               string    `json:"outcome"`
	ErrorSummary          string    `json:"error_summary,omitempty"`
	DLQID                 string    `json:"dlq_id,omitempty"`
	CreatedAt             time.Time `json:"created_at"`
	ProviderResultCode    string    `json:"provider_result_code,omitempty"`
	ProviderResultClass   string    `json:"provider_result_class,omitempty"`
	ProviderWarningCodes  []string  `json:"provider_warning_codes,omitempty"`
	ProviderTransactionID string    `json:"provider_transaction_id,omitempty"`
	IsUAT                 bool      `json:"is_uat"`
}

type ResultCodeResponse struct {
	ResultCodeID          string    `json:"result_code_id"`
	ConnectorID           string    `json:"connector_id"`
	Code                  string    `json:"code"`
	MessageMatch          string    `json:"message_match,omitempty"`
	CodeFamily            string    `json:"code_family"`
	Severity              string    `json:"severity"`
	Class                 string    `json:"outcome_class"`
	ProviderResubmittable *bool     `json:"provider_resubmittable,omitempty"`
	RequiresEscalation    bool      `json:"requires_escalation"`
	Message               string    `json:"message"`
	Reason                string    `json:"reason,omitempty"`
	ActionToFix           string    `json:"action_to_fix,omitempty"`
	SourceDocument        string    `json:"source_document"`
	SourceVersion         string    `json:"source_version,omitempty"`
	IsActive              bool      `json:"is_active"`
	Version               int       `json:"version"`
	CreatedAt             time.Time `json:"created_at"`
	CreatedBy             string    `json:"created_by"`
	UpdatedAt             time.Time `json:"updated_at"`
	UpdatedBy             string    `json:"updated_by"`
}
