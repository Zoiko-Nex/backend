package lifecycle

import "time"

const (
	EventCustomerCreated    = "CUSTOMER_CREATED"
	EventKYCSubmitted       = "KYC_SUBMITTED"
	EventKYCApproved        = "KYC_APPROVED"
	EventKYCRejected        = "KYC_REJECTED"
	EventCustomerActivated  = "CUSTOMER_ACTIVATED"
	EventCustomerSuspended  = "CUSTOMER_SUSPENDED"
	EventCustomerReinstated = "CUSTOMER_REINSTATED"
	EventCustomerTerminated = "CUSTOMER_TERMINATED"
	EventRiskUpdated        = "RISK_UPDATED"
	EventComplianceFlag     = "COMPLIANCE_FLAG"
)

type LifecycleEvent struct {
	EventID       string    `json:"event_id"`
	CustomerID    string    `json:"customer_id"`
	TenantID      string    `json:"tenant_id"`
	BrandID       string    `json:"brand_id"`
	EventType     string    `json:"event_type"`
	FromStatus    string    `json:"from_status"`
	ToStatus      string    `json:"to_status"`
	Actor         string    `json:"actor"`
	Reason        string    `json:"reason,omitempty"`
	Metadata      string    `json:"metadata,omitempty"`
	CorrelationID string    `json:"correlation_id"`
	TraceID       string    `json:"trace_id"`
	OccurredAt    time.Time `json:"occurred_at"`
}
