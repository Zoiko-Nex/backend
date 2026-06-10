package kyc

import (
	"errors"
	"time"
)

var (
	ErrInvalidTransition = errors.New("invalid KYC state transition")
	ErrMissingCustomerID = errors.New("customer ID is required")
	ErrMissingTenantID   = errors.New("tenant ID is required")
	ErrCaseNotFound      = errors.New("KYC case not found")
)

const (
	StatusDraft      = "DRAFT"
	StatusSubmitted  = "SUBMITTED"
	StatusInReview   = "IN_REVIEW"
	StatusApproved   = "APPROVED"
	StatusRejected   = "REJECTED"
	StatusExpired    = "EXPIRED"
)

const (
	RiskLow      = "LOW"
	RiskMedium   = "MEDIUM"
	RiskHigh     = "HIGH"
	RiskBlocked  = "BLOCKED"
)

const (
	VerificationBasic    = "BASIC"
	VerificationEnhanced = "ENHANCED"
	VerificationPEP      = "PEP_SANCTIONS"
)

type KYCCase struct {
	CaseID              string
	CustomerID          string
	TenantID            string
	BrandID             string
	Status              string
	VerificationLevel   string
	RiskScore           int
	RiskLevel           string
	ProviderCaseRef     string
	ProviderName        string
	RejectionReason     string
	ComplianceNotes     string
	ReviewedBy          string
	ReviewedAt          *time.Time
	ExpiresAt           *time.Time
	CorrelationID       string
	TraceID             string
	CreatedAt           time.Time
	UpdatedAt           time.Time
}

type KYCEvent struct {
	CaseID        string    `json:"case_id"`
	CustomerID    string    `json:"customer_id"`
	TenantID      string    `json:"tenant_id"`
	BrandID       string    `json:"brand_id"`
	EventType     string    `json:"event_type"`
	Reason        string    `json:"reason,omitempty"`
	RiskLevel     string    `json:"risk_level,omitempty"`
	Timestamp     time.Time `json:"timestamp"`
}

func (k *KYCCase) Validate() error {
	if k.TenantID == "" {
		return ErrMissingTenantID
	}
	if k.CustomerID == "" {
		return ErrMissingCustomerID
	}
	return nil
}

func (k *KYCCase) Open(id, customerID, tenantID, brandID, verificationLevel, correlationID, traceID string) (*KYCEvent, error) {
	k.CaseID = id
	k.CustomerID = customerID
	k.TenantID = tenantID
	k.BrandID = brandID
	k.Status = StatusDraft
	k.VerificationLevel = verificationLevel
	k.RiskLevel = RiskMedium
	k.RiskScore = 50
	k.CorrelationID = correlationID
	k.TraceID = traceID
	k.CreatedAt = time.Now().UTC()
	k.UpdatedAt = time.Now().UTC()

	if err := k.Validate(); err != nil {
		return nil, err
	}
	return &KYCEvent{
		CaseID: k.CaseID, CustomerID: k.CustomerID,
		TenantID: k.TenantID, BrandID: k.BrandID,
		EventType: "KYCCaseOpened", Timestamp: k.CreatedAt,
	}, nil
}

func (k *KYCCase) Submit(providerCaseRef, providerName string) (*KYCEvent, error) {
	if k.Status != StatusDraft {
		return nil, ErrInvalidTransition
	}
	k.Status = StatusSubmitted
	k.ProviderCaseRef = providerCaseRef
	k.ProviderName = providerName
	k.UpdatedAt = time.Now().UTC()
	return &KYCEvent{
		CaseID: k.CaseID, CustomerID: k.CustomerID,
		TenantID: k.TenantID, BrandID: k.BrandID,
		EventType: "KYCCaseSubmitted", Timestamp: k.UpdatedAt,
	}, nil
}

func (k *KYCCase) StartReview() (*KYCEvent, error) {
	if k.Status != StatusSubmitted {
		return nil, ErrInvalidTransition
	}
	k.Status = StatusInReview
	k.UpdatedAt = time.Now().UTC()
	return &KYCEvent{
		CaseID: k.CaseID, CustomerID: k.CustomerID,
		TenantID: k.TenantID, BrandID: k.BrandID,
		EventType: "KYCReviewStarted", Timestamp: k.UpdatedAt,
	}, nil
}

func (k *KYCCase) Approve(reviewedBy string, riskScore int, riskLevel string, expiresAt *time.Time) (*KYCEvent, error) {
	if k.Status != StatusInReview && k.Status != StatusSubmitted {
		return nil, ErrInvalidTransition
	}
	k.Status = StatusApproved
	k.ReviewedBy = reviewedBy
	k.RiskScore = riskScore
	k.RiskLevel = riskLevel
	k.ExpiresAt = expiresAt
	now := time.Now().UTC()
	k.ReviewedAt = &now
	k.UpdatedAt = now
	return &KYCEvent{
		CaseID: k.CaseID, CustomerID: k.CustomerID,
		TenantID: k.TenantID, BrandID: k.BrandID,
		EventType: "KYCApproved", RiskLevel: k.RiskLevel,
		Timestamp: k.UpdatedAt,
	}, nil
}

func (k *KYCCase) Reject(reviewedBy, reason string) (*KYCEvent, error) {
	if k.Status != StatusInReview && k.Status != StatusSubmitted {
		return nil, ErrInvalidTransition
	}
	k.Status = StatusRejected
	k.ReviewedBy = reviewedBy
	k.RejectionReason = reason
	now := time.Now().UTC()
	k.ReviewedAt = &now
	k.UpdatedAt = now
	return &KYCEvent{
		CaseID: k.CaseID, CustomerID: k.CustomerID,
		TenantID: k.TenantID, BrandID: k.BrandID,
		EventType: "KYCRejected", Reason: reason,
		Timestamp: k.UpdatedAt,
	}, nil
}

func (k *KYCCase) Expire() (*KYCEvent, error) {
	if k.Status != StatusApproved {
		return nil, ErrInvalidTransition
	}
	k.Status = StatusExpired
	k.UpdatedAt = time.Now().UTC()
	return &KYCEvent{
		CaseID: k.CaseID, CustomerID: k.CustomerID,
		TenantID: k.TenantID, BrandID: k.BrandID,
		EventType: "KYCExpired", Timestamp: k.UpdatedAt,
	}, nil
}
