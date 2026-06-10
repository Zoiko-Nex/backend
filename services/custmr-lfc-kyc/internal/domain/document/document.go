package document

import (
	"errors"
	"time"
)

var (
	ErrInvalidDocumentType = errors.New("invalid document type")
	ErrDocumentNotFound    = errors.New("document not found")
)

const (
	StatusPending   = "PENDING"
	StatusUploaded  = "UPLOADED"
	StatusVerified  = "VERIFIED"
	StatusRejected  = "REJECTED"
	StatusExpired   = "EXPIRED"
)

const (
	TypePassport       = "PASSPORT"
	TypeNationalID     = "NATIONAL_ID"
	TypeDrivingLicence = "DRIVING_LICENCE"
	TypeUtilityBill    = "UTILITY_BILL"
	TypeBankStatement  = "BANK_STATEMENT"
	TypeCompanyReg     = "COMPANY_REGISTRATION"
	TypeProofOfAddress = "PROOF_OF_ADDRESS"
	TypeSelfie         = "SELFIE"
)

var validDocumentTypes = map[string]bool{
	TypePassport: true, TypeNationalID: true, TypeDrivingLicence: true,
	TypeUtilityBill: true, TypeBankStatement: true, TypeCompanyReg: true,
	TypeProofOfAddress: true, TypeSelfie: true,
}

type KYCDocument struct {
	DocumentID      string
	CaseID          string
	CustomerID      string
	TenantID        string
	DocumentType    string
	DocumentNumber  string
	IssuingCountry  string
	IssuedAt        *time.Time
	ExpiresAt       *time.Time
	StorageRef      string
	MimeType        string
	FileSizeBytes   int64
	Status          string
	RejectionReason string
	VerifiedAt      *time.Time
	CorrelationID   string
	TraceID         string
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

type DocumentEvent struct {
	DocumentID string    `json:"document_id"`
	CaseID     string    `json:"case_id"`
	CustomerID string    `json:"customer_id"`
	TenantID   string    `json:"tenant_id"`
	EventType  string    `json:"event_type"`
	Reason     string    `json:"reason,omitempty"`
	Timestamp  time.Time `json:"timestamp"`
}

func (d *KYCDocument) Upload(id, caseID, customerID, tenantID, docType, storageRef, mimeType string, sizeBytes int64, correlationID, traceID string) (*DocumentEvent, error) {
	if !validDocumentTypes[docType] {
		return nil, ErrInvalidDocumentType
	}
	d.DocumentID = id
	d.CaseID = caseID
	d.CustomerID = customerID
	d.TenantID = tenantID
	d.DocumentType = docType
	d.StorageRef = storageRef
	d.MimeType = mimeType
	d.FileSizeBytes = sizeBytes
	d.Status = StatusUploaded
	d.CorrelationID = correlationID
	d.TraceID = traceID
	d.CreatedAt = time.Now().UTC()
	d.UpdatedAt = time.Now().UTC()
	return &DocumentEvent{
		DocumentID: d.DocumentID, CaseID: d.CaseID,
		CustomerID: d.CustomerID, TenantID: d.TenantID,
		EventType: "DocumentUploaded", Timestamp: d.CreatedAt,
	}, nil
}

func (d *KYCDocument) Verify() (*DocumentEvent, error) {
	d.Status = StatusVerified
	now := time.Now().UTC()
	d.VerifiedAt = &now
	d.UpdatedAt = now
	return &DocumentEvent{
		DocumentID: d.DocumentID, CaseID: d.CaseID,
		CustomerID: d.CustomerID, TenantID: d.TenantID,
		EventType: "DocumentVerified", Timestamp: d.UpdatedAt,
	}, nil
}

func (d *KYCDocument) Reject(reason string) (*DocumentEvent, error) {
	d.Status = StatusRejected
	d.RejectionReason = reason
	d.UpdatedAt = time.Now().UTC()
	return &DocumentEvent{
		DocumentID: d.DocumentID, CaseID: d.CaseID,
		CustomerID: d.CustomerID, TenantID: d.TenantID,
		EventType: "DocumentRejected", Reason: reason,
		Timestamp: d.UpdatedAt,
	}, nil
}
