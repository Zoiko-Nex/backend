// Package manualchange records changes made directly in a provider's portal
// (MVNO-C business flows section 6). They are allowed only as an approved
// incident or operational exception; until ZoikoNex has re-read the line from
// the provider and reconciled, automated writes to it are refused.
package manualchange

import (
	"context"
	"errors"
	"strings"
	"time"

	"zoikonex/integration-ecosystem/internal/domain/guardrail"
)

// Statuses.
const (
	StatusOpen       = "OPEN"
	StatusReconciled = "RECONCILED"
)

var operations = map[string]bool{"SUSPEND": true, "RESTORE": true, "DEACTIVATE": true, "REACTIVATE": true,
	"PLAN_CHANGE": true, "SIM_CHANGE": true, "MSISDN_CHANGE": true, "FEATURE_CHANGE": true, "PORT": true, "OTHER": true}

var (
	ErrInvalid      = errors.New("a manual change needs the line (msisdn or iccid), operation, incident_reference, reason, performed_by and performed_at")
	ErrBadOperation = errors.New("operation must be SUSPEND, RESTORE, DEACTIVATE, REACTIVATE, PLAN_CHANGE, SIM_CHANGE, MSISDN_CHANGE, FEATURE_CHANGE, PORT or OTHER")
	ErrNotFound     = errors.New("manual change not found")
	ErrNotOpen      = errors.New("the manual change is already reconciled")
	ErrLineMismatch = errors.New("the line given does not match the recorded manual change")
	ErrNotConnector = errors.New("connector not found")
	ErrOpenOnLine   = errors.New("a manual portal change on this line is not reconciled yet; automated writes wait until it is")
	ErrStateUnknown = errors.New("the provider did not say the line's state; reconcile again later")
	ErrFutureChange = errors.New("performed_at cannot be in the future")
)

// Change is one recorded manual portal change.
type Change struct {
	ChangeID              string                   `json:"change_id"`
	TenantID              string                   `json:"-"`
	BrandID               string                   `json:"brand_id,omitempty"`
	ConnectorID           string                   `json:"connector_id"`
	MSISDN                *guardrail.SubscriberKey `json:"-"`
	ICCID                 *guardrail.SubscriberKey `json:"-"`
	MSISDNLast4           string                   `json:"msisdn_last4,omitempty"`
	ICCIDLast4            string                   `json:"iccid_last4,omitempty"`
	Operation             string                   `json:"operation"`
	IncidentReference     string                   `json:"incident_reference"`
	Reason                string                   `json:"reason"`
	PerformedBy           string                   `json:"performed_by"`
	PerformedAt           time.Time                `json:"performed_at"`
	Status                string                   `json:"status"`
	ReconciledAt          *time.Time               `json:"reconciled_at,omitempty"`
	ReconciledBy          string                   `json:"reconciled_by,omitempty"`
	CarrierState          string                   `json:"carrier_state,omitempty"`
	CarrierPlanReference  string                   `json:"carrier_plan_reference,omitempty"`
	ReconcileInvocationID string                   `json:"reconcile_invocation_id,omitempty"`
	Version               int                      `json:"version"`
	CreatedAt             time.Time                `json:"created_at"`
	CreatedBy             string                   `json:"created_by"`
}

// Validate checks a change before it is recorded.
func (c *Change) Validate(now time.Time) error {
	c.Operation = strings.ToUpper(strings.TrimSpace(c.Operation))
	c.IncidentReference, c.Reason, c.PerformedBy = strings.TrimSpace(c.IncidentReference), strings.TrimSpace(c.Reason), strings.TrimSpace(c.PerformedBy)
	if (c.MSISDN == nil && c.ICCID == nil) || c.IncidentReference == "" || c.Reason == "" || c.PerformedBy == "" || c.PerformedAt.IsZero() {
		return ErrInvalid
	}
	if !operations[c.Operation] {
		return ErrBadOperation
	}
	if c.PerformedAt.After(now.Add(5 * time.Minute)) {
		return ErrFutureChange
	}
	return nil
}

// Matches reports whether the given line keys are the recorded line: every
// identifier recorded must be given and equal.
func (c *Change) Matches(msisdn, iccid *guardrail.SubscriberKey) bool {
	same := func(rec, got *guardrail.SubscriberKey) bool {
		return rec == nil || (got != nil && got.HMAC == rec.HMAC)
	}
	return same(c.MSISDN, msisdn) && same(c.ICCID, iccid)
}

// Repository stores manual changes. Every method is tenant-scoped.
type Repository interface {
	Create(ctx context.Context, c *Change) error
	Get(ctx context.Context, tenantID, changeID string) (*Change, error)
	List(ctx context.Context, tenantID, status string, limit int) ([]Change, error)
	// Reconcile closes an OPEN change; ErrNotOpen when it is not open.
	Reconcile(ctx context.Context, c *Change) error
	// OpenOnLine reports whether an OPEN change on the connector names any of
	// these keys.
	OpenOnLine(ctx context.Context, connectorID string, keys []guardrail.SubscriberKey) (bool, error)
}
