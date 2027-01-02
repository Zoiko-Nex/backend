// Package lineaction is a change to a line in service, asked for by staff on
// the customer page: suspend, resume, change SIM, change plan,
// change number or turn off.
package lineaction

import (
	"context"
	"errors"
	"time"
)

const (
	Suspend    = "SUSPEND"
	Resume     = "RESUME"
	ChangeSIM  = "CHANGE_SIM"
	ChangePlan = "CHANGE_PLAN"
	TurnOff    = "TURN_OFF"

	ChangeNumber = "CHANGE_NUMBER"
)

const (
	Requested      = "REQUESTED"       // recorded, not sent yet
	Sent           = "SENT"            // with the carrier
	NeedsAttention = "NEEDS_ATTENTION" // no clear answer in time; still being read
	Done           = "DONE"            // the carrier's record shows it
	Refused        = "REFUSED"         // it did not happen
)

const (
	EventRequested      = "ordering.line_action.requested.v1"
	EventCompleted      = "ordering.line_action.completed.v1"
	EventRefused        = "ordering.line_action.refused.v1"
	EventNeedsAttention = "ordering.line_action.attention_required.v1"
)

var (
	ErrNotFound     = errors.New("not found")
	ErrInvalid      = errors.New("invalid line action")
	ErrConflict     = errors.New("not possible now")
	ErrOpenAction   = errors.New("another change to this line is not finished")
	ErrUnavailable  = errors.New("line changes are not set up for this brand")
	ErrNoUsage      = errors.New("the line is not in service, so the carrier counts nothing on it")
	ErrUsageUnread  = errors.New("the carrier could not say what the line used")
	ErrNoESIM       = errors.New("the line has no eSIM in service")
	ErrCodeUnread   = errors.New("the carrier could not give the eSIM code")
	ErrStaleVersion = errors.New("the line action changed meanwhile")
)

// Action is one change.
type Action struct {
	ID             string     `json:"line_action_id"`
	TenantID       string     `json:"tenant_id"`
	BrandID        string     `json:"brand_id"`
	RequestKey     string     `json:"-"`
	CustomerID     string     `json:"customer_id"`
	SIMID          string     `json:"sim_id"`
	Kind           string     `json:"kind"`
	Reason         string     `json:"reason"`
	MSISDN         string     `json:"msisdn"`
	ICCID          string     `json:"iccid"`
	NewSIMID       string     `json:"new_sim_id,omitempty"`
	NewICCID       string     `json:"new_iccid,omitempty"`
	ProductID      string     `json:"product_id,omitempty"`
	PriceRuleID    string     `json:"price_rule_id,omitempty"`
	PlanName       string     `json:"plan_name,omitempty"`
	PlanReference  string     `json:"-"`
	PostalCode     string     `json:"postal_code,omitempty"`
	NewMSISDN      string     `json:"new_msisdn,omitempty"`
	SubscriptionID string     `json:"subscription_id,omitempty"`
	CheckID        string     `json:"check_id"`
	CheckMethod    string     `json:"check_method"`
	Status         string     `json:"status"`
	ProviderStatus string     `json:"provider_status,omitempty"`
	ProviderRef    string     `json:"provider_reference,omitempty"`
	ConfirmedBy    string     `json:"confirmed_by,omitempty"`
	Note           string     `json:"note,omitempty"`
	Checks         int        `json:"-"`
	NextCheckAt    time.Time  `json:"-"`
	DeadlineAt     time.Time  `json:"-"`
	SentAt         *time.Time `json:"sent_at,omitempty"`
	FinishedAt     *time.Time `json:"finished_at,omitempty"`
	Jurisdiction   string     `json:"jurisdiction_code,omitempty"`
	Region         string     `json:"data_residency_region"`
	Version        int        `json:"version"`
	CorrelationID  string     `json:"correlation_id,omitempty"`
	EvidenceID     string     `json:"evidence_id,omitempty"`
	CreatedBy      string     `json:"requested_by"`
	CreatedAt      time.Time  `json:"requested_at"`
	UpdatedBy      string     `json:"-"`
}

// Finished reports whether the change has its final answer.
func (a *Action) Finished() bool { return a.Status == Done || a.Status == Refused }

// Line is a customer's line as this service holds it.
type Line struct {
	SIMID          string `json:"sim_id"`
	TenantID       string `json:"-"`
	BrandID        string `json:"brand_id"`
	CustomerID     string `json:"-"`
	AccountID      string `json:"-"`
	SubscriberID   string `json:"-"`
	OrderID        string `json:"-"`
	ProvisioningID string `json:"-"`
	MSISDN         string `json:"msisdn"`
	ICCID          string `json:"iccid"`
	SIMType        string `json:"sim_type"`
	Status         string `json:"status"`
	ProductID      string `json:"product_id,omitempty"`
	PlanReference  string `json:"-"`
	Jurisdiction   string `json:"-"`
	Region         string `json:"-"`
	// References are what the line's monthly plan may be filed under in billing:
	// its activation, its number and every SIM it has had.
	References []string `json:"line_references"`
	// OpenAction is the change that is not finished, or "".
	OpenAction string `json:"open_action,omitempty"`
}

// Quantity is an exact decimal amount in the carrier's own unit.
type Quantity struct {
	Amount string `json:"amount"`
	Unit   string `json:"unit"`
}

// Allowance is one allowance of a line as the carrier counts it.
type Allowance struct {
	Category  string     `json:"category"`
	Scope     string     `json:"scope"`
	Limit     Quantity   `json:"limit"`
	Used      Quantity   `json:"used"`
	Remaining Quantity   `json:"remaining"`
	Blocked   bool       `json:"blocked"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	// ProviderReference tells two allowances of one kind apart.
	ProviderReference string `json:"provider_reference,omitempty"`
}

// Usage is what the carrier counted on a line at ReadAt. It is shown to staff,
// never charged from.
type Usage struct {
	ReadAt     time.Time   `json:"read_at"`
	Allowances []Allowance `json:"buckets"`
}

// ESIMCode is the picture a phone scans to install the line's eSIM. It is shown
// once to staff and never kept.
type ESIMCode struct {
	MediaType string `json:"media_type"`
	Image     []byte `json:"image_base64"`
}

type Repository interface {
	// Line reads a customer's line; lock holds its SIM until the transaction ends.
	Line(ctx context.Context, tenantID, customerID, simID string, lock bool) (*Line, error)
	Create(ctx context.Context, a *Action) error
	// ByRequestKey returns nil, nil when the key was not used.
	ByRequestKey(ctx context.Context, tenantID, key string) (*Action, error)
	Get(ctx context.Context, tenantID, id string, lock bool) (*Action, error)
	ListByCustomer(ctx context.Context, tenantID, customerID string, limit int) ([]Action, error)
	Update(ctx context.Context, a *Action) error
	// ClaimDue leases unfinished actions that are due, across tenants.
	ClaimDue(ctx context.Context, now time.Time, lease time.Duration, limit int) ([]Action, error)
	// MoveActivation points the line's activation at its new SIM; SetPlan at its
	// new plan. Lines without one are left as they are.
	MoveActivation(ctx context.Context, tenantID, simID, newSIMID, actor string) error
	SetPlan(ctx context.Context, tenantID, simID, productID, planReference, actor string) error
	// SetNumber writes the line's new number to its activation.
	SetNumber(ctx context.Context, tenantID, simID, msisdn, actor string) error
}
