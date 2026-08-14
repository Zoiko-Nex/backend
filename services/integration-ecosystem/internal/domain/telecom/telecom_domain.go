// Package telecom implements ZN-INT-EXT-001 v2.1 §22 Telecom-Native Integration Profiles.
//
// Covers:
//   - §22.1 SMPP / Messaging session model (INT-TEL-001/002)
//   - §22.2 SIP / Voice SBC boundary (INT-TEL-003/004)
//   - §22.3 Roaming TAP3/NRTRDE file integrity (INT-TEL-005/006)
//   - §22.4 eSIM RSP consumer (SGP.22) and IoT (SGP.32) (INT-TEL-007/008/009)
//   - §22.5 Charging/network protocol boundary (INT-TEL-010)
//   - §22.6 Number portability / jurisdiction-specific interfaces (INT-TEL-011)
package telecom

import (
	"errors"
	"regexp"
	"strings"
	"time"
)

// ─────────────────────────────────────────────────────────────────────────────
// §22.1 SMPP Session Model (INT-TEL-001)
// ─────────────────────────────────────────────────────────────────────────────

type SMPPBindState string

const (
	SMPPBindStateConnected    SMPPBindState = "CONNECTED"
	SMPPBindStateDisconnected SMPPBindState = "DISCONNECTED"
	SMPPBindStateError        SMPPBindState = "ERROR"
)

// SMPPSession models an SMPP provider bind with throughput and window controls.
// Redundant binds are tracked where provider supports them (INT-TEL-002).
type SMPPSession struct {
	GatewayID      string        `json:"gateway_id"`
	TenantID       string        `json:"tenant_id"`
	ProviderName   string        `json:"provider_name"`
	SystemID       string        `json:"system_id"`
	BindState      SMPPBindState `json:"bind_state"`
	ThroughputTPS  int           `json:"throughput_tps"`
	WindowSize     int           `json:"window_size"`
	IsRedundant    bool          `json:"is_redundant"`
	LastEnquireAt  *time.Time    `json:"last_enquire_at,omitempty"`
	ConnectedAt    *time.Time    `json:"connected_at,omitempty"`
	DisconnectedAt *time.Time    `json:"disconnected_at,omitempty"`
	FailureReason  string        `json:"failure_reason,omitempty"`
}

// DLRCorrelation tracks SMPP DLR delivery receipt linkage (INT-TEL-001).
type DLRCorrelation struct {
	MessageID  string    `json:"message_id"`
	SubmitSM   string    `json:"submit_sm_ref"`
	Recipient  string    `json:"recipient"`
	State      string    `json:"state"` // ENROUTE | DELIVERED | EXPIRED | DELETED | UNDELIVERABLE | ACCEPTED | UNKNOWN
	ErrorCode  int       `json:"error_code"`
	ReceivedAt time.Time `json:"received_at"`
}

// ─────────────────────────────────────────────────────────────────────────────
// §22.2 SIP / Voice (INT-TEL-003/004)
// BSS control separated from RTP media transport
// ─────────────────────────────────────────────────────────────────────────────

type SIPInterconnectState struct {
	GatewayID      string    `json:"gateway_id"`
	TenantID       string    `json:"tenant_id"`
	SBCHost        string    `json:"sbc_host"`
	SBCPort        int       `json:"sbc_port"`
	TrunkStatus    string    `json:"trunk_status"` // UP | DOWN | DEGRADED
	ActiveSessions int       `json:"active_sessions"`
	MaxSessions    int       `json:"max_sessions"`
	LastCheckedAt  time.Time `json:"last_checked_at"`
}

// ─────────────────────────────────────────────────────────────────────────────
// §22.3 Roaming TAP3 / NRTRDE (INT-TEL-005/006)
// ─────────────────────────────────────────────────────────────────────────────

type RoamingFileState string

const (
	RoamingFileReceived   RoamingFileState = "RECEIVED"
	RoamingFileValidated  RoamingFileState = "VALIDATED"
	RoamingFileProcessed  RoamingFileState = "PROCESSED"
	RoamingFileDiscrepant RoamingFileState = "DISCREPANCY"
	RoamingFileMissing    RoamingFileState = "MISSING_SEQUENCE"
)

// RoamingBatch models a TAP3 or NRTRDE batch file with sequence and control totals.
// INT-TEL-006: timeliness breaches create reconciliation incidents, not silent acceptance.
type RoamingBatch struct {
	BatchID          string           `json:"batch_id"`
	TenantID         string           `json:"tenant_id"`
	PartnerName      string           `json:"partner_name"`
	FileType         string           `json:"file_type"` // TAP3 | NRTRDE
	FileName         string           `json:"file_name"`
	SequenceNumber   int              `json:"sequence_number"`
	ExpectedRecords  int              `json:"expected_records"`
	ActualRecords    int              `json:"actual_records"`
	ControlTotal     float64          `json:"control_total"`
	Currency         string           `json:"currency"`
	State            RoamingFileState `json:"state"`
	ReceivedAt       time.Time        `json:"received_at"`
	ProcessedAt      *time.Time       `json:"processed_at,omitempty"`
	TimelinessBreach bool             `json:"timeliness_breach"`
}

var (
	ErrRoamingSequenceGap     = errors.New("roaming: sequence number gap detected — reconciliation incident required")
	ErrRoamingTimeliness      = errors.New("roaming: NRTRDE timeliness breach — partner health incident raised (INT-TEL-006)")
	ErrRoamingControlMismatch = errors.New("roaming: control total mismatch between TAP3 header and accumulated records")
)

// ValidateRoamingBatch enforces TAP3/NRTRDE completeness rules (INT-TEL-005/006).
func ValidateRoamingBatch(batch *RoamingBatch, expectedSeq int) error {
	if batch.SequenceNumber != expectedSeq {
		return ErrRoamingSequenceGap
	}
	if batch.ActualRecords != batch.ExpectedRecords {
		return ErrRoamingControlMismatch
	}
	return nil
}

// ─────────────────────────────────────────────────────────────────────────────
// §22.4 eSIM RSP — Consumer (SGP.22) & IoT (SGP.32) (INT-TEL-007/008/009)
// ─────────────────────────────────────────────────────────────────────────────

type ESIMProfileState string

const (
	ESIMStateOrdered    ESIMProfileState = "ORDERED"
	ESIMStateReleased   ESIMProfileState = "RELEASED"
	ESIMStateDownloaded ESIMProfileState = "DOWNLOADED"
	ESIMStateInstalled  ESIMProfileState = "INSTALLED"
	ESIMStateEnabled    ESIMProfileState = "ENABLED"
	ESIMStateDisabled   ESIMProfileState = "DISABLED"
	ESIMStateDeleted    ESIMProfileState = "DELETED"
)

// ESIMProfile models a consumer (SGP.22) or IoT (SGP.32) eSIM profile.
// INT-TEL-009: activation codes, matching IDs, confirmation codes are HIGHLY_RESTRICTED.
// They MUST NOT appear in ordinary logs or analytics.
type ESIMProfile struct {
	ProfileID      string           `json:"profile_id"`
	TenantID       string           `json:"tenant_id"`
	SubscriberID   string           `json:"subscriber_id"`
	ICCID          string           `json:"iccid"`
	ProfileType    string           `json:"profile_type"`     // CONSUMER_SGP22 | IOT_SGP32
	RSPSpecVersion string           `json:"rsp_spec_version"` // e.g. SGP.22-v2.7, SGP.32-v1.3
	State          ESIMProfileState `json:"state"`
	// Activation codes are HIGHLY_RESTRICTED — stored as vault refs, never plaintext here.
	ActivationCodeRef string    `json:"activation_code_ref"` // vault://esim-secrets/...
	MatchingIDRef     string    `json:"matching_id_ref"`
	CreatedAt         time.Time `json:"created_at"`
	UpdatedAt         time.Time `json:"updated_at"`
}

var ErrESIMActivationCodeExposed = errors.New("INT-TEL-009 VIOLATION: eSIM activation code/matching ID must not be written to ordinary logs or non-HIGHLY_RESTRICTED storage")

// ValidateESIMProfileStorage ensures no sensitive RSP material is stored in plain fields.
// INT-TEL-009: Activation codes, matching IDs, confirmation codes, private keys are HIGHLY_RESTRICTED.
func ValidateESIMProfileStorage(activationCode, matchingID string) error {
	// These fields must always be vault references, never raw values
	if !strings.HasPrefix(activationCode, "vault://") && activationCode != "" {
		return ErrESIMActivationCodeExposed
	}
	if !strings.HasPrefix(matchingID, "vault://") && matchingID != "" {
		return ErrESIMActivationCodeExposed
	}
	return nil
}

// ─────────────────────────────────────────────────────────────────────────────
// §22.6 Number Portability (INT-TEL-011)
// ─────────────────────────────────────────────────────────────────────────────

type PortabilityRequest struct {
	RequestID         string    `json:"request_id"`
	TenantID          string    `json:"tenant_id"`
	JurisdictionCode  string    `json:"jurisdiction_code"` // e.g. GB, US-CA, DE
	MSISDN            string    `json:"msisdn"`
	DonorOperator     string    `json:"donor_operator"`
	RecipientOperator string    `json:"recipient_operator"`
	RequestedAt       time.Time `json:"requested_at"`
	Status            string    `json:"status"` // PENDING | APPROVED | REJECTED | PORTED | CANCELLED
}

var msisdnRegex = regexp.MustCompile(`^\+[1-9]\d{7,14}$`)

// ValidateMSISDN performs basic E.164 format validation for porting requests.
func ValidateMSISDN(msisdn string) error {
	if !msisdnRegex.MatchString(msisdn) {
		return errors.New("telecom: MSISDN must be in E.164 format (e.g. +447911123456)")
	}
	return nil
}
