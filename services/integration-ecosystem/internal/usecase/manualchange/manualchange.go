// Package manualchange records manual provider-portal changes and reconciles
// them by re-reading the line from the provider (MVNO-C business flows
// section 6).
package manualchange

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"zoikonex/integration-ecosystem/internal/domain/connector"
	"zoikonex/integration-ecosystem/internal/domain/guardrail"
	dom "zoikonex/integration-ecosystem/internal/domain/manualchange"
	"zoikonex/integration-ecosystem/internal/domain/outbox"
	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
	"zoikonex/integration-ecosystem/internal/repository/postgres"
	providergatewayUC "zoikonex/integration-ecosystem/internal/usecase/providergateway"
)

// Events.
const (
	EventRecorded   = "integration.manual_provider_change.recorded.v1"
	EventReconciled = "integration.manual_provider_change.reconciled.v1"
)

// Reader reads a line at the provider (the canonical provider gateway).
type Reader interface {
	GetSubscriber(ctx context.Context, req *pc.SubscriberGetRequest) (*providergatewayUC.Result, error)
}

// Line names the line a change was made on.
type Line struct {
	MSISDN string `json:"msisdn"`
	ICCID  string `json:"iccid"`
}

// RecordInput is one manual change.
type RecordInput struct {
	TenantID, BrandID, ConnectorID string
	Line                           Line
	Operation                      string
	IncidentReference              string
	Reason                         string
	PerformedBy                    string
	PerformedAt                    time.Time
	Actor                          string
}

// Usecase records and reconciles manual changes.
type Usecase struct {
	repo       dom.Repository
	connectors connector.ConnectorRepository
	hasher     *guardrail.Hasher
	reader     Reader
	outbox     outbox.OutboxRepository
	tx         postgres.TxManager
	now        func() time.Time
}

// New builds the usecase.
func New(repo dom.Repository, connectors connector.ConnectorRepository, hasher *guardrail.Hasher, reader Reader,
	ob outbox.OutboxRepository, tx postgres.TxManager) *Usecase {
	return &Usecase{repo: repo, connectors: connectors, hasher: hasher, reader: reader, outbox: ob, tx: tx, now: time.Now}
}

func (u *Usecase) keys(l Line) (*guardrail.SubscriberKey, *guardrail.SubscriberKey, error) {
	if u.hasher == nil {
		return nil, nil, guardrail.ErrNoHasher
	}
	var m, i *guardrail.SubscriberKey
	if strings.TrimSpace(l.MSISDN) != "" {
		k, err := u.hasher.Key(guardrail.SubscriberRef{Type: guardrail.IdentifierMSISDN, Value: l.MSISDN})
		if err != nil {
			return nil, nil, err
		}
		m = &k
	}
	if strings.TrimSpace(l.ICCID) != "" {
		k, err := u.hasher.Key(guardrail.SubscriberRef{Type: guardrail.IdentifierICCID, Value: l.ICCID})
		if err != nil {
			return nil, nil, err
		}
		i = &k
	}
	return m, i, nil
}

// Record stores a manual change. From then on automated writes to the line
// are refused until it is reconciled.
func (u *Usecase) Record(ctx context.Context, in RecordInput) (*dom.Change, error) {
	conn, err := u.connectors.GetByID(ctx, in.ConnectorID)
	if err != nil {
		return nil, err
	}
	if conn == nil {
		return nil, dom.ErrNotConnector
	}
	m, i, err := u.keys(in.Line)
	if err != nil {
		return nil, err
	}
	c := &dom.Change{TenantID: conn.TenantID, BrandID: conn.BrandID, ConnectorID: conn.ConnectorID, MSISDN: m, ICCID: i,
		Operation: in.Operation, IncidentReference: in.IncidentReference, Reason: in.Reason, PerformedBy: in.PerformedBy,
		PerformedAt: in.PerformedAt.UTC(), CreatedBy: in.Actor}
	if err := c.Validate(u.now()); err != nil {
		return nil, err
	}
	if m != nil {
		c.MSISDNLast4 = m.Last4
	}
	if i != nil {
		c.ICCIDLast4 = i.Last4
	}
	err = u.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		if err := u.repo.Create(ctx, c); err != nil {
			return err
		}
		return u.event(ctx, c, EventRecorded)
	})
	if err != nil {
		return nil, err
	}
	return c, nil
}

// Reconcile re-reads the line from the provider and closes the change. The
// line must be given again (it is kept only as a hash) and must match.
func (u *Usecase) Reconcile(ctx context.Context, tenantID, changeID string, line Line, actor string) (*dom.Change, error) {
	c, err := u.repo.Get(ctx, tenantID, changeID)
	if err != nil {
		return nil, err
	}
	if c == nil {
		return nil, dom.ErrNotFound
	}
	if c.Status != dom.StatusOpen {
		return nil, dom.ErrNotOpen
	}
	m, i, err := u.keys(line)
	if err != nil {
		return nil, err
	}
	if (m == nil && i == nil) || !c.Matches(m, i) {
		return nil, dom.ErrLineMismatch
	}
	res, err := u.reader.GetSubscriber(ctx, &pc.SubscriberGetRequest{Subscriber: pc.SubscriberRef{MSISDN: line.MSISDN, ICCID: line.ICCID}})
	if err != nil {
		return nil, err
	}
	sub, ok := res.Response.(*pc.SubscriberGetResponse)
	if !ok || sub == nil || sub.State == "" || sub.State == pc.ServiceUnknown {
		return nil, dom.ErrStateUnknown
	}
	now := u.now().UTC()
	c.ReconciledAt, c.ReconciledBy, c.CarrierState = &now, actor, string(sub.State)
	c.CarrierPlanReference, c.ReconcileInvocationID = sub.PlanReference, res.InvocationID
	err = u.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		if err := u.repo.Reconcile(ctx, c); err != nil {
			return err
		}
		c.Status = dom.StatusReconciled
		return u.event(ctx, c, EventReconciled)
	})
	if err != nil {
		return nil, err
	}
	return c, nil
}

// List returns the tenant's manual changes, newest first.
func (u *Usecase) List(ctx context.Context, tenantID, status string, limit int) ([]dom.Change, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	return u.repo.List(ctx, tenantID, strings.ToUpper(strings.TrimSpace(status)), limit)
}

func (u *Usecase) event(ctx context.Context, c *dom.Change, eventType string) error {
	payload, err := json.Marshal(map[string]any{"change_id": c.ChangeID, "tenant_id": c.TenantID, "connector_id": c.ConnectorID,
		"msisdn_last4": c.MSISDNLast4, "iccid_last4": c.ICCIDLast4, "operation": c.Operation,
		"incident_reference": c.IncidentReference, "status": c.Status, "carrier_state": c.CarrierState})
	if err != nil {
		return err
	}
	return u.outbox.Create(ctx, &outbox.Outbox{AggregateType: "ManualProviderChange", AggregateID: c.ChangeID,
		EventType: eventType, PayloadJSON: string(payload), Status: "PENDING"})
}
