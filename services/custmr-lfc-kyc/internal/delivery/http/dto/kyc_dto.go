package dto

import "time"

// KYCCaseResponse perfectly isolates internal identifiers and PII boundary logic from the wire.
type KYCCaseResponse struct {
	CaseID            string     `json:"case_id"`
	CustomerID        string     `json:"customer_id"`
	Status            string     `json:"status"`
	VerificationLevel string     `json:"verification_level"`
	RiskScore         int        `json:"risk_score"`
	RiskLevel         string     `json:"risk_level"`
	ProviderName      string     `json:"provider_name,omitempty"`
	RejectionReason   string     `json:"rejection_reason,omitempty"`
	ReviewedBy        string     `json:"reviewed_by,omitempty"`
	ReviewedAt        *time.Time `json:"reviewed_at,omitempty"`
	ExpiresAt         *time.Time `json:"expires_at,omitempty"`
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
}

// KYCDocumentResponse redlines the StorageRef to prevent direct bucket/storage leaks.
type KYCDocumentResponse struct {
	DocumentID      string     `json:"document_id"`
	CaseID          string     `json:"case_id"`
	CustomerID      string     `json:"customer_id"`
	DocumentType    string     `json:"document_type"`
	DocumentNumber  string     `json:"document_number,omitempty"`
	IssuingCountry  string     `json:"issuing_country,omitempty"`
	IssuedAt        *time.Time `json:"issued_at,omitempty"`
	ExpiresAt       *time.Time `json:"expires_at,omitempty"`
	MimeType        string     `json:"mime_type"`
	FileSizeBytes   int64      `json:"file_size_bytes"`
	Status          string     `json:"status"`
	RejectionReason string     `json:"rejection_reason,omitempty"`
	VerifiedAt      *time.Time `json:"verified_at,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
}

// LifecycleEventResponse redlines internal orchestration telemetry.
type LifecycleEventResponse struct {
	EventID    string    `json:"event_id"`
	CustomerID string    `json:"customer_id"`
	EventType  string    `json:"event_type"`
	FromStatus string    `json:"from_status,omitempty"`
	ToStatus   string    `json:"to_status,omitempty"`
	Actor      string    `json:"actor"`
	Reason     string    `json:"reason,omitempty"`
	OccurredAt time.Time `json:"occurred_at"`
}
