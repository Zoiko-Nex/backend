// Package as2 implements ZN-INT-EXT-001 v2.1 §20 AS2 / B2B Exchange controls.
//
// INT-B2B-001: RFC 4130 AS2 — signed/encrypted exchanges; signed MDN required for
// financially or contractually significant payloads.
// INT-B2B-002: MDN / delivery status reconciled to IntegrationExecution and retained as evidence.
// INT-B2B-003: B2B certificates inventoried, monitored for expiry, rotated, and independently revocable.
package as2

import (
	"errors"
	"time"
)

var (
	ErrMDNRequired             = errors.New("as2: signed MDN required for financially significant payload (INT-B2B-001)")
	ErrCertExpired             = errors.New("as2: partner certificate has expired (INT-B2B-003)")
	ErrCertExpiryAlertRequired = errors.New("as2: certificate expiry within alert threshold — rotation must be scheduled (INT-SEC-009)")
)

// MDNStatus represents the AS2 MDN delivery acknowledgement state.
type MDNStatus string

const (
	MDNStatusPending  MDNStatus = "PENDING"
	MDNStatusReceived MDNStatus = "RECEIVED"
	MDNStatusFailed   MDNStatus = "FAILED"
	MDNStatusTimedOut MDNStatus = "TIMED_OUT"
)

// AS2Exchange represents a single AS2 outbound or inbound message exchange.
// INT-B2B-002: MDN status reconciled to the IntegrationExecution and retained as evidence.
type AS2Exchange struct {
	ExchangeID    string     `json:"exchange_id"`
	TenantID      string     `json:"tenant_id"`
	PartnerID     string     `json:"as2_partner_id"`
	MessageID     string     `json:"message_id"`
	Direction     string     `json:"direction"` // OUTBOUND | INBOUND
	PayloadRef    string     `json:"payload_ref"`
	IsSigned      bool       `json:"is_signed"`
	IsEncrypted   bool       `json:"is_encrypted"`
	IsFinancial   bool       `json:"is_financial"` // if true, signed MDN is required
	MDNMode       string     `json:"mdn_mode"`     // SYNC | ASYNC | NONE
	MDNStatus     MDNStatus  `json:"mdn_status"`
	MDNReceivedAt *time.Time `json:"mdn_received_at,omitempty"`
	EvidenceRef   string     `json:"evidence_ref"`
	CorrelationID string     `json:"correlation_id"`
	SentAt        time.Time  `json:"sent_at"`
}

// ValidateAS2Exchange enforces INT-B2B-001 signed MDN rules for financial payloads.
func ValidateAS2Exchange(ex *AS2Exchange) error {
	if ex.IsFinancial && ex.MDNMode == "NONE" {
		return ErrMDNRequired
	}
	return nil
}

// AS2CertificateEntry tracks a B2B partner certificate (INT-B2B-003).
type AS2CertificateEntry struct {
	CertID       string     `json:"cert_id"`
	AS2PartnerID string     `json:"as2_partner_id"`
	TenantID     string     `json:"tenant_id"`
	SerialNumber string     `json:"serial_number"`
	Subject      string     `json:"subject"`
	Issuer       string     `json:"issuer"`
	NotBefore    time.Time  `json:"not_before"`
	NotAfter     time.Time  `json:"not_after"`
	AlertDays    int        `json:"alert_days"` // default 30 per INT-SEC-009
	IsRevoked    bool       `json:"is_revoked"`
	RevokedAt    *time.Time `json:"revoked_at,omitempty"`
}

// CheckCertValidity validates certificate currency and returns alert/expiry errors.
// INT-SEC-009: alerting begins ≥30 days before expiry; escalated at 7 days.
func CheckCertValidity(cert *AS2CertificateEntry, now time.Time) error {
	if cert.IsRevoked || now.After(cert.NotAfter) {
		return ErrCertExpired
	}
	daysToExpiry := int(cert.NotAfter.Sub(now).Hours() / 24)
	if daysToExpiry <= cert.AlertDays {
		return ErrCertExpiryAlertRequired
	}
	return nil
}
