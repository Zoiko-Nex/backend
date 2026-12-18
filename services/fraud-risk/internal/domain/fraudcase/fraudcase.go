package fraudcase

import (
	"errors"
	"time"
)

// ─── Domain Errors ──────────────────────────────────────────────────────────

var (
	ErrInvalidCaseState     = errors.New("invalid fraud case state transition")
	ErrCaseNotFound         = errors.New("fraud case not found")
	ErrInvalidCaseType      = errors.New("invalid fraud case type")
	ErrInvalidRiskScore     = errors.New("risk score must be between 0 and 100")
	ErrMissingTenantID      = errors.New("tenant ID is required")
	ErrMissingCaseType      = errors.New("case type is required")
	ErrImmutableCaseID      = errors.New("fraud case ID is strictly immutable")
	ErrResolvedCaseReadOnly = errors.New("resolved cases cannot be modified except to close")
	ErrDeletedCase          = errors.New("operation not permitted on a deleted case")
	ErrInvalidReportChannel = errors.New("report_channel must be one of CUSTOMER_REPORT, AGENT, RULE_ENGINE, AI_MODEL, CARRIER, OTHER")
	ErrReportChannelNeeded  = errors.New("report_channel is required for a SIM_SWAP_FRAUD case")
	ErrConfirmationNeeded   = errors.New("fraud_confirmed (true or false) is required to resolve a SIM_SWAP_FRAUD case")
)

// ─── Case Type Constants ────────────────────────────────────────────────────

const (
	CaseTypeUsageAbuse        = "USAGE_ABUSE"
	CaseTypeIdentityFraud     = "IDENTITY_FRAUD"
	CaseTypePaymentFraud      = "PAYMENT_FRAUD"
	CaseTypeRoamingFraud      = "ROAMING_FRAUD"
	CaseTypeInternal          = "INTERNAL"
	CaseTypeAccountTakeover   = "ACCOUNT_TAKEOVER"
	CaseTypeSIMSwapFraud      = "SIM_SWAP_FRAUD"
	CaseTypeSubscriptionFraud = "SUBSCRIPTION_FRAUD"
)

// Report channels: how a case came in (FCC complaint count, D08).
const (
	ReportChannelCustomer   = "CUSTOMER_REPORT"
	ReportChannelAgent      = "AGENT"
	ReportChannelRuleEngine = "RULE_ENGINE"
	ReportChannelAIModel    = "AI_MODEL"
	ReportChannelCarrier    = "CARRIER"
	ReportChannelOther      = "OTHER"
)

var validReportChannels = map[string]bool{
	ReportChannelCustomer: true, ReportChannelAgent: true, ReportChannelRuleEngine: true,
	ReportChannelAIModel: true, ReportChannelCarrier: true, ReportChannelOther: true,
}

// ValidCaseTypes is the set of allowed case type values.
var ValidCaseTypes = map[string]bool{
	CaseTypeUsageAbuse:        true,
	CaseTypeIdentityFraud:     true,
	CaseTypePaymentFraud:      true,
	CaseTypeRoamingFraud:      true,
	CaseTypeInternal:          true,
	CaseTypeAccountTakeover:   true,
	CaseTypeSIMSwapFraud:      true,
	CaseTypeSubscriptionFraud: true,
}

// ─── State Machine Constants ────────────────────────────────────────────────
// Fraud case lifecycle:
//   OPEN → INVESTIGATING → ESCALATED → RESOLVED / FALSE_POSITIVE → CLOSED
//
// Only legal transitions are permitted. Illegal transitions are rejected
// at the domain boundary and logged as evidence (P1-3).

const (
	StatusOpen          = "OPEN"
	StatusInvestigating = "INVESTIGATING"
	StatusEscalated     = "ESCALATED"
	StatusResolved      = "RESOLVED"
	StatusFalsePositive = "FALSE_POSITIVE"
	StatusClosed        = "CLOSED"
)

// allowedTransitions defines the legal state machine transitions.
var allowedTransitions = map[string][]string{
	StatusOpen:          {StatusInvestigating, StatusEscalated, StatusFalsePositive, StatusClosed},
	StatusInvestigating: {StatusEscalated, StatusResolved, StatusFalsePositive},
	StatusEscalated:     {StatusInvestigating, StatusResolved, StatusFalsePositive},
	StatusResolved:      {StatusClosed},
	StatusFalsePositive: {StatusClosed},
	// StatusClosed is terminal — no transitions out.
}

// ─── Risk Level Constants ───────────────────────────────────────────────────

const (
	RiskLevelCritical = "CRITICAL"
	RiskLevelHigh     = "HIGH"
	RiskLevelMedium   = "MEDIUM"
	RiskLevelLow      = "LOW"
	RiskLevelClear    = "CLEAR"
)

// ─── Priority Constants ─────────────────────────────────────────────────────

const (
	PriorityP1 = "P1"
	PriorityP2 = "P2"
	PriorityP3 = "P3"
	PriorityP4 = "P4"
)

// ─── Domain Events ──────────────────────────────────────────────────────────

// CaseEvent represents a domain event produced by fraud case state transitions.
type CaseEvent struct {
	CaseID        string    `json:"case_id"`
	TenantID      string    `json:"tenant_id"`
	EventType     string    `json:"event_type"`
	PreviousState string    `json:"previous_state,omitempty"`
	NewState      string    `json:"new_state"`
	CaseType      string    `json:"case_type"`
	RiskScore     int       `json:"risk_score"`
	RiskLevel     string    `json:"risk_level"`
	CustomerID    string    `json:"customer_id,omitempty"`
	Reason        string    `json:"reason,omitempty"`
	Timestamp     time.Time `json:"timestamp"`
}

// ─── Validation ─────────────────────────────────────────────────────────────

// Validate checks structural invariants of a FraudCase.
func (fc *FraudCase) Validate() error {
	if fc.TenantID == "" {
		return ErrMissingTenantID
	}
	if fc.CaseType == "" {
		return ErrMissingCaseType
	}
	if !ValidCaseTypes[fc.CaseType] {
		return ErrInvalidCaseType
	}
	if fc.RiskScore < 0 || fc.RiskScore > 100 {
		return ErrInvalidRiskScore
	}
	if fc.ReportChannel != "" && !validReportChannels[fc.ReportChannel] {
		return ErrInvalidReportChannel
	}
	if fc.CaseType == CaseTypeSIMSwapFraud && fc.ReportChannel == "" {
		return ErrReportChannelNeeded
	}
	return nil
}

// CalculateRiskLevel derives the risk level from a numeric risk score.
func CalculateRiskLevel(score int) string {
	switch {
	case score >= 90:
		return RiskLevelCritical
	case score >= 70:
		return RiskLevelHigh
	case score >= 40:
		return RiskLevelMedium
	case score >= 15:
		return RiskLevelLow
	default:
		return RiskLevelClear
	}
}

// CalculatePriority derives the priority from risk level and case type.
func CalculatePriority(riskLevel, caseType string) string {
	if riskLevel == RiskLevelCritical {
		return PriorityP1
	}
	if riskLevel == RiskLevelHigh {
		// Payment and identity fraud get elevated priority
		if caseType == CaseTypePaymentFraud || caseType == CaseTypeIdentityFraud || caseType == CaseTypeAccountTakeover {
			return PriorityP1
		}
		return PriorityP2
	}
	if riskLevel == RiskLevelMedium {
		return PriorityP3
	}
	return PriorityP4
}

// canTransition checks whether a state transition is legal.
func canTransition(from, to string) bool {
	targets, ok := allowedTransitions[from]
	if !ok {
		return false
	}
	for _, t := range targets {
		if t == to {
			return true
		}
	}
	return false
}

// ─── State Machine Transitions ──────────────────────────────────────────────

// Open initialises a new fraud case in the OPEN state.
func (fc *FraudCase) Open(id, tenantID, brandID, caseType, description string, riskScore int, customerID, subscriberID, accountID, reportChannel string) (*CaseEvent, error) {
	fc.ID = id
	fc.ReportChannel = reportChannel
	fc.TenantID = tenantID
	fc.BrandID = brandID
	fc.CaseType = caseType
	fc.Description = description
	fc.RiskScore = riskScore
	fc.RiskLevel = CalculateRiskLevel(riskScore)
	fc.Priority = CalculatePriority(fc.RiskLevel, caseType)
	fc.Status = StatusOpen
	fc.CustomerID = customerID
	fc.SubscriberID = subscriberID
	fc.AccountID = accountID
	fc.Version = 1
	fc.DetectedAt = time.Now().UTC()
	fc.CreatedAt = time.Now().UTC()
	fc.UpdatedAt = time.Now().UTC()

	if err := fc.Validate(); err != nil {
		return nil, err
	}

	return &CaseEvent{
		CaseID:     fc.ID,
		TenantID:   fc.TenantID,
		EventType:  "CaseOpened",
		NewState:   StatusOpen,
		CaseType:   fc.CaseType,
		RiskScore:  fc.RiskScore,
		RiskLevel:  fc.RiskLevel,
		CustomerID: fc.CustomerID,
		Timestamp:  fc.CreatedAt,
	}, nil
}

// Investigate transitions the case to INVESTIGATING.
func (fc *FraudCase) Investigate(assignedTo, updatedBy string) (*CaseEvent, error) {
	if fc.DeletedAt != nil {
		return nil, ErrDeletedCase
	}
	if !canTransition(fc.Status, StatusInvestigating) {
		return nil, ErrInvalidCaseState
	}

	previousState := fc.Status
	fc.Status = StatusInvestigating
	fc.AssignedTo = assignedTo
	fc.UpdatedBy = updatedBy
	fc.UpdatedAt = time.Now().UTC()

	return &CaseEvent{
		CaseID:        fc.ID,
		TenantID:      fc.TenantID,
		EventType:     "CaseInvestigating",
		PreviousState: previousState,
		NewState:      StatusInvestigating,
		CaseType:      fc.CaseType,
		RiskScore:     fc.RiskScore,
		RiskLevel:     fc.RiskLevel,
		Timestamp:     fc.UpdatedAt,
	}, nil
}

// Escalate transitions the case to ESCALATED.
func (fc *FraudCase) Escalate(reason, updatedBy string) (*CaseEvent, error) {
	if fc.DeletedAt != nil {
		return nil, ErrDeletedCase
	}
	if !canTransition(fc.Status, StatusEscalated) {
		return nil, ErrInvalidCaseState
	}

	previousState := fc.Status
	fc.Status = StatusEscalated
	fc.UpdatedBy = updatedBy
	fc.UpdatedAt = time.Now().UTC()

	return &CaseEvent{
		CaseID:        fc.ID,
		TenantID:      fc.TenantID,
		EventType:     "CaseEscalated",
		PreviousState: previousState,
		NewState:      StatusEscalated,
		CaseType:      fc.CaseType,
		RiskScore:     fc.RiskScore,
		RiskLevel:     fc.RiskLevel,
		CustomerID:    fc.CustomerID,
		Reason:        reason,
		Timestamp:     fc.UpdatedAt,
	}, nil
}

// Resolve transitions the case to RESOLVED.
func (fc *FraudCase) Resolve(resolutionNotes, recommendedAction, updatedBy string, fraudConfirmed *bool) (*CaseEvent, error) {
	if fc.DeletedAt != nil {
		return nil, ErrDeletedCase
	}
	if !canTransition(fc.Status, StatusResolved) {
		return nil, ErrInvalidCaseState
	}
	if fc.CaseType == CaseTypeSIMSwapFraud && fraudConfirmed == nil {
		return nil, ErrConfirmationNeeded
	}
	if fraudConfirmed != nil {
		v := *fraudConfirmed
		fc.FraudConfirmed = &v
	}

	previousState := fc.Status
	fc.Status = StatusResolved
	fc.ResolutionNotes = resolutionNotes
	fc.RecommendedAction = recommendedAction // AI recommendation — NOT a direct action
	fc.UpdatedBy = updatedBy
	now := time.Now().UTC()
	fc.UpdatedAt = now
	fc.ResolvedAt = &now

	return &CaseEvent{
		CaseID:        fc.ID,
		TenantID:      fc.TenantID,
		EventType:     "CaseResolved",
		PreviousState: previousState,
		NewState:      StatusResolved,
		CaseType:      fc.CaseType,
		RiskScore:     fc.RiskScore,
		RiskLevel:     fc.RiskLevel,
		CustomerID:    fc.CustomerID,
		Reason:        resolutionNotes,
		Timestamp:     fc.UpdatedAt,
	}, nil
}

// MarkFalsePositive transitions the case to FALSE_POSITIVE.
func (fc *FraudCase) MarkFalsePositive(reason, updatedBy string) (*CaseEvent, error) {
	if fc.DeletedAt != nil {
		return nil, ErrDeletedCase
	}
	if !canTransition(fc.Status, StatusFalsePositive) {
		return nil, ErrInvalidCaseState
	}

	previousState := fc.Status
	fc.Status = StatusFalsePositive
	fc.ResolutionNotes = reason
	notFraud := false
	fc.FraudConfirmed = &notFraud
	fc.UpdatedBy = updatedBy
	now := time.Now().UTC()
	fc.UpdatedAt = now
	fc.ResolvedAt = &now

	return &CaseEvent{
		CaseID:        fc.ID,
		TenantID:      fc.TenantID,
		EventType:     "CaseMarkedFalsePositive",
		PreviousState: previousState,
		NewState:      StatusFalsePositive,
		CaseType:      fc.CaseType,
		RiskScore:     fc.RiskScore,
		RiskLevel:     fc.RiskLevel,
		CustomerID:    fc.CustomerID,
		Reason:        reason,
		Timestamp:     fc.UpdatedAt,
	}, nil
}

// Close transitions the case to CLOSED (terminal state).
func (fc *FraudCase) Close(updatedBy string) (*CaseEvent, error) {
	if fc.DeletedAt != nil {
		return nil, ErrDeletedCase
	}
	if !canTransition(fc.Status, StatusClosed) {
		return nil, ErrInvalidCaseState
	}

	previousState := fc.Status
	fc.Status = StatusClosed
	fc.UpdatedBy = updatedBy
	fc.UpdatedAt = time.Now().UTC()

	return &CaseEvent{
		CaseID:        fc.ID,
		TenantID:      fc.TenantID,
		EventType:     "CaseClosed",
		PreviousState: previousState,
		NewState:      StatusClosed,
		CaseType:      fc.CaseType,
		RiskScore:     fc.RiskScore,
		RiskLevel:     fc.RiskLevel,
		CustomerID:    fc.CustomerID,
		Timestamp:     fc.UpdatedAt,
	}, nil
}

// UpdateRiskScore updates the risk score and recalculates level and priority.
func (fc *FraudCase) UpdateRiskScore(score int, updatedBy string) (*CaseEvent, error) {
	if fc.DeletedAt != nil {
		return nil, ErrDeletedCase
	}
	if fc.Status == StatusClosed {
		return nil, ErrInvalidCaseState
	}
	if fc.Status == StatusResolved || fc.Status == StatusFalsePositive {
		return nil, ErrResolvedCaseReadOnly
	}
	if score < 0 || score > 100 {
		return nil, ErrInvalidRiskScore
	}

	fc.RiskScore = score
	fc.RiskLevel = CalculateRiskLevel(score)
	fc.Priority = CalculatePriority(fc.RiskLevel, fc.CaseType)
	fc.UpdatedBy = updatedBy
	fc.UpdatedAt = time.Now().UTC()

	return &CaseEvent{
		CaseID:    fc.ID,
		TenantID:  fc.TenantID,
		EventType: "CaseRiskScoreUpdated",
		NewState:  fc.Status,
		CaseType:  fc.CaseType,
		RiskScore: fc.RiskScore,
		RiskLevel: fc.RiskLevel,
		Timestamp: fc.UpdatedAt,
	}, nil
}
