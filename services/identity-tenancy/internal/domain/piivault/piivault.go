// Package piivault provides the core domain and HTTP interface for the PII Vault.
//
// ZN-ADR-013 (Privacy vs. Immutability) mandates that NO raw PII
// (name, DOB, email, phone, physical address, full passport numbers)
// is stored in domain tables (like customer.parties).
//
// Instead, domain tables store an opaque `pii_token`. The actual PII
// is stored here, encrypted with a subject-specific Data Encryption Key (DEK).
//
// When a privacy erasure request is processed, the subject's DEK is deleted,
// instantly rendering all of their PII unreadable across all regions and backups
// (crypto-shredding), while leaving the financial transaction chains perfectly
// intact and auditable.
package piivault

import (
	"context"
	"errors"
	"time"
)

var (
	ErrMissingTenantID = errors.New("tenant_id is required")
	ErrMissingSubjectID = errors.New("subject_id is required")
	ErrTokenNotFound   = errors.New("pii_token not found or has been shredded")
)

// PIIFields contains the actual sensitive information.
type PIIFields struct {
	FirstName    string `json:"first_name,omitempty"`
	MiddleName   string `json:"middle_name,omitempty"`
	LastName     string `json:"last_name,omitempty"`
	LegalName    string `json:"legal_name,omitempty"`
	DateOfBirth  string `json:"date_of_birth,omitempty"` // YYYY-MM-DD
	Nationality  string `json:"nationality,omitempty"`
	PlaceOfBirth string `json:"place_of_birth,omitempty"`
	Email        string `json:"email,omitempty"`
	Phone        string `json:"phone,omitempty"`
	TaxID        string `json:"tax_id,omitempty"` // Sensitive tax identifier
}

// VaultRecord is the internal storage representation of a PII entry.
type VaultRecord struct {
	PIIToken    string
	TenantID    string
	SubjectID   string // The identity/subject this PII belongs to (for DEK grouping)
	
	// The encrypted payload containing the JSON-serialised PIIFields.
	EncryptedPayload []byte
	
	// The ID of the KMS DEK used to encrypt this payload.
	DEKID string

	CreatedAt time.Time
	UpdatedAt time.Time
}

// Service is the interface for the PII vault operations.
type Service interface {
	// Store encrypts and stores PII, returning an opaque token.
	// SubjectID groups records under a single DEK for one-click erasure.
	Store(ctx context.Context, tenantID, subjectID string, fields PIIFields) (piiToken string, err error)

	// Retrieve fetches and decrypts PII using the token.
	// This MUST write to an audit log.
	// Returns ErrTokenNotFound if the DEK has been deleted (crypto-shredded).
	Retrieve(ctx context.Context, tenantID, piiToken, callerService, reason string) (*PIIFields, error)

	// Update stores a new version of the PII under a NEW token.
	// Domain records must update their pii_token reference.
	// The old token is optionally retained for history, but encrypted under the same DEK.
	Update(ctx context.Context, tenantID, subjectID, oldToken string, fields PIIFields) (newPIIToken string, err error)

	// Shred deletes the DEK for a given SubjectID.
	// This instantly renders all PII for this subject unreadable.
	// This action is IRREVERSIBLE.
	Shred(ctx context.Context, tenantID, subjectID, reason, authzProof string) error
}
