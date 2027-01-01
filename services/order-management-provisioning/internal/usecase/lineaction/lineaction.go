// Package lineaction makes changes to lines in service: it records what staff
// asked for, sends it to the carrier once, and changes our own records only when
// the carrier's record of the line shows it (closure item 15).
//
// Who may ask, and on what identity check, is customer-account's decision; this
// service takes requests from it alone. The line's locks are asked for by the
// Integration Ecosystem right before anything is sent.
package lineaction

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/zoiko/zoikonex/packages/platform/evidenceclient"

	activationdom "zoikonex/order-management-provisioning/internal/domain/activation"
	dom "zoikonex/order-management-provisioning/internal/domain/lineaction"
	allocationdom "zoikonex/order-management-provisioning/internal/domain/lineallocation"
	"zoikonex/order-management-provisioning/internal/domain/outbox"
	"zoikonex/order-management-provisioning/internal/domain/provisioning"
	"zoikonex/order-management-provisioning/internal/domain/sim"
	pgstore "zoikonex/order-management-provisioning/internal/repository/postgres"
	"zoikonex/order-management-provisioning/internal/usecase/activation"
	"zoikonex/order-management-provisioning/internal/usecase/lineallocation"
)

// Gateway is the Integration Ecosystem's line change and its status read.
type Gateway interface {
	Configured(tenantID, brandID string) bool
	ChangeLine(ctx context.Context, a *dom.Action) (reference string, err error)
	LineChangeStatus(ctx context.Context, a *dom.Action) (*activation.ProviderStatus, error)
	LineUsage(ctx context.Context, l *dom.Line) (*dom.Usage, error)
	ESIMCode(ctx context.Context, l *dom.Line) (*dom.ESIMCode, error)
}

// SIMStock reserves a SIM of the brand's checked stock, and gives it back.
// The activation repository implements it.
type SIMStock interface {
	ReserveSIM(ctx context.Context, r activationdom.SIMReservation) (*activationdom.ReservedSIM, error)
	ReleaseSIM(ctx context.Context, tenantID, simID string, keepVerified bool, actor string) error
}

// Plans finds what the carrier calls a plan of the brand. The activation
// usecase implements it.
type Plans interface {
	PlanReference(ctx context.Context, tenantID, brandID, productID string) (string, error)
}

// Allocations knows which lines are the group's own.
type Allocations interface {
	Move(ctx context.Context, tenantID, simID, newSIMID, actor string) (*allocationdom.Changed, error)
}

type Deps struct {
	Repo         dom.Repository
	Allocations  Allocations // nil: no line is internal
	SIMs         sim.SIMRepository
	Provisioning provisioning.ProvisioningRepository
	Stock        SIMStock
	Plans        Plans
	Gateway      Gateway
	Evidence     evidenceclient.Client
	Outbox       outbox.OutboxRepository
	Tx           pgstore.TxManager
	Logger       *slog.Logger
	Now          func() time.Time
}

const (
	service = "order-management-provisioning"
	worker  = "line-action-worker"

	firstCheck    = 20 * time.Second
	maxBackoff    = 5 * time.Minute
	deadline      = 30 * time.Minute
	attentionWait = 30 * time.Minute
	lease         = 5 * time.Minute
	shown         = 30
	usageWait     = 8 * time.Second
)

type Usecase struct {
	Deps
	wake chan struct{}
}

func New(d Deps) *Usecase {
	if d.Now == nil {
		d.Now = time.Now
	}
	return &Usecase{Deps: d, wake: make(chan struct{}, 1)}
}

// Request asks for one change.
type Request struct {
	TenantID    string `json:"-"`
	CustomerID  string `json:"-"`
	RequestKey  string `json:"request_key"`
	SIMID       string `json:"sim_id"`
	Kind        string `json:"kind"`
	Reason      string `json:"reason"`
	NewSIMType  string `json:"new_sim_type"`
	NewICCID    string `json:"new_iccid"`
	ProductID   string `json:"product_id"`
	PriceRuleID string `json:"price_rule_id"`
	PlanName    string `json:"plan_name"`
	// PostalCode is the area a new number is picked from.
	PostalCode string `json:"postal_code"`
	// SubscriptionID is the line's monthly plan in billing, if it has one.
	SubscriptionID string `json:"subscription_id"`
	CheckID        string `json:"check_id"`
	CheckMethod    string `json:"check_method"`
	Actor          string `json:"actor"`
	CorrelationID  string `json:"-"`
}

var postalCode = regexp.MustCompile(`^[0-9]{5}$`)

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", dom.ErrInvalid, fmt.Sprintf(format, args...))
}

func (r *Request) validate() error {
	r.Reason, r.NewICCID, r.PostalCode = strings.TrimSpace(r.Reason), strings.TrimSpace(r.NewICCID), strings.TrimSpace(r.PostalCode)
	for name, v := range map[string]string{"sim_id": r.SIMID, "check_id": r.CheckID} {
		if uuid.Validate(v) != nil {
			return invalid("%s must be a UUID", name)
		}
	}
	if r.SubscriptionID != "" && uuid.Validate(r.SubscriptionID) != nil {
		return invalid("subscription_id must be a UUID")
	}
	switch {
	case r.RequestKey == "" || len(r.RequestKey) > 255:
		return invalid("request_key is required, up to 255 letters")
	case r.Actor == "" || r.CheckMethod == "":
		return invalid("actor and check_method are required")
	case r.Reason == "" || len(r.Reason) > 500:
		return invalid("reason is required, up to 500 letters")
	}
	switch r.Kind {
	case dom.Suspend, dom.Resume, dom.TurnOff:
	case dom.ChangeSIM:
		switch {
		case r.NewSIMType != sim.TypePhysical && r.NewSIMType != sim.TypeESIM:
			return invalid("new_sim_type must be PHYSICAL or ESIM")
		case r.NewSIMType == sim.TypePhysical && r.NewICCID == "":
			return invalid("new_iccid is required: it is printed on the SIM card the customer holds")
		}
	case dom.ChangePlan:
		if uuid.Validate(r.ProductID) != nil || uuid.Validate(r.PriceRuleID) != nil {
			return invalid("product_id and price_rule_id must be UUIDs")
		}
	case dom.ChangeNumber:
		if !postalCode.MatchString(r.PostalCode) {
			return invalid("postal_code must be five digits")
		}
	default:
		return invalid("kind must be SUSPEND, RESUME, CHANGE_SIM, CHANGE_PLAN, CHANGE_NUMBER or TURN_OFF")
	}
	if r.Kind != dom.ChangeSIM {
		r.NewICCID = ""
	}
	if r.Kind != dom.ChangeNumber {
		r.PostalCode = ""
	}
	if r.Kind != dom.ChangePlan {
		r.ProductID, r.PriceRuleID, r.PlanName = "", "", ""
	}
	return nil
}

// allowed says which changes a line in each state takes.
func allowed(kind, status string) bool {
	switch kind {
	case dom.Suspend, dom.ChangePlan, dom.ChangeNumber:
		return status == sim.StatusActivated
	case dom.Resume:
		return status == sim.StatusSuspended
	}
	return status == sim.StatusActivated || status == sim.StatusSuspended
}

func (u *Usecase) Line(ctx context.Context, tenantID, customerID, simID string) (*dom.Line, error) {
	return u.Repo.Line(ctx, tenantID, customerID, simID, false)
}

// Usage reads what the carrier counts on the customer's line now.
func (u *Usecase) Usage(ctx context.Context, tenantID, customerID, simID string) (*dom.Usage, error) {
	l, err := u.Line(ctx, tenantID, customerID, simID)
	switch {
	case err != nil:
		return nil, err
	case l.MSISDN == "" || (l.Status != sim.StatusActivated && l.Status != sim.StatusSuspended):
		return nil, dom.ErrNoUsage
	case !u.Gateway.Configured(tenantID, l.BrandID):
		return nil, dom.ErrUnavailable
	}
	// Before the caller gives up, so that it gets an answer.
	ctx, cancel := context.WithTimeout(ctx, usageWait)
	defer cancel()
	return u.Gateway.LineUsage(ctx, l)
}

// CodeRequest asks to show the code of a line's eSIM, on an identity check.
type CodeRequest struct {
	CheckID     string `json:"check_id"`
	CheckMethod string `json:"check_method"`
	Actor       string `json:"actor"`
}

// ESIMCode reads the code of the line's eSIM. Whoever has it can take the line,
// so who saw it is written to the Evidence Ledger before it is given out.
func (u *Usecase) ESIMCode(ctx context.Context, tenantID, customerID, simID string, r CodeRequest) (*dom.ESIMCode, error) {
	if uuid.Validate(r.CheckID) != nil || r.CheckMethod == "" || r.Actor == "" {
		return nil, invalid("check_id, check_method and actor are required")
	}
	l, err := u.Line(ctx, tenantID, customerID, simID)
	switch {
	case err != nil:
		return nil, err
	case l.SIMType != sim.TypeESIM || (l.Status != sim.StatusActivated && l.Status != sim.StatusSuspended):
		return nil, dom.ErrNoESIM
	case !u.Gateway.Configured(tenantID, l.BrandID):
		return nil, dom.ErrUnavailable
	}
	if _, err := evidenceclient.Record(ctx, u.Evidence, &evidenceclient.AppendRequest{TenantID: tenantID, BrandID: l.BrandID,
		AggregateType: "SIM", AggregateID: l.SIMID, ProducerService: service, OccurredAt: u.Now().UTC(), JurisdictionCode: l.Jurisdiction,
		DataResidencyRegion: l.Region, Payload: map[string]any{"what": "esim_code_asked_for", "customer_id": customerID, "sim_id": l.SIMID,
			"check_id": r.CheckID, "check_method": r.CheckMethod, "by": r.Actor}}); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, usageWait)
	defer cancel()
	return u.Gateway.ESIMCode(ctx, l)
}

func (u *Usecase) List(ctx context.Context, tenantID, customerID string) ([]dom.Action, error) {
	return u.Repo.ListByCustomer(ctx, tenantID, customerID, shown)
}

// Submit records a change and returns before it is sent. The same request key
// gives the same action.
func (u *Usecase) Submit(ctx context.Context, r Request) (*dom.Action, error) {
	if err := r.validate(); err != nil {
		return nil, err
	}
	var out *dom.Action
	err := u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		if old, err := u.Repo.ByRequestKey(ctx, r.TenantID, r.RequestKey); err != nil || old != nil {
			if old != nil && (old.Kind != r.Kind || old.SIMID != r.SIMID || old.CustomerID != r.CustomerID) {
				return fmt.Errorf("%w: this request key was used for another change", dom.ErrConflict)
			}
			out = old
			return err
		}
		l, err := u.Repo.Line(ctx, r.TenantID, r.CustomerID, r.SIMID, true)
		if err != nil {
			return err
		}
		switch {
		case l.OpenAction != "":
			return dom.ErrOpenAction
		case !allowed(r.Kind, l.Status):
			return fmt.Errorf("%w: the line is %s", dom.ErrConflict, strings.ToLower(l.Status))
		case l.MSISDN == "":
			return fmt.Errorf("%w: the line has no number on record", dom.ErrConflict)
		case !u.Gateway.Configured(l.TenantID, l.BrandID):
			return dom.ErrUnavailable
		}
		now := u.Now().UTC()
		a := &dom.Action{ID: uuid.NewString(), TenantID: l.TenantID, BrandID: l.BrandID, RequestKey: r.RequestKey, CustomerID: l.CustomerID,
			SIMID: l.SIMID, Kind: r.Kind, Reason: r.Reason, MSISDN: l.MSISDN, ICCID: l.ICCID, ProductID: r.ProductID, PriceRuleID: r.PriceRuleID,
			PlanName: r.PlanName, PostalCode: r.PostalCode, SubscriptionID: r.SubscriptionID, CheckID: r.CheckID, CheckMethod: r.CheckMethod, Status: dom.Requested,
			NextCheckAt: now, DeadlineAt: now.Add(deadline), Jurisdiction: l.Jurisdiction, Region: l.Region, CorrelationID: r.CorrelationID,
			CreatedBy: r.Actor, UpdatedBy: r.Actor}
		switch r.Kind {
		case dom.ChangePlan:
			if a.PlanReference, err = u.Plans.PlanReference(ctx, l.TenantID, l.BrandID, r.ProductID); err != nil {
				return err
			}
			if a.PlanReference == l.PlanReference {
				return fmt.Errorf("%w: the line is already on this plan", dom.ErrConflict)
			}
		case dom.ChangeSIM:
			if err := u.reserve(ctx, a, l, r); err != nil {
				return err
			}
		}
		if err := u.prove(ctx, a, "requested"); err != nil {
			return err
		}
		if err := u.Repo.Create(ctx, a); err != nil {
			return err
		}
		out = a
		return u.emit(ctx, "LineAction", a.ID, dom.EventRequested, a)
	})
	if err != nil {
		return nil, err
	}
	select {
	case u.wake <- struct{}{}:
	default:
	}
	return out, nil
}

func (u *Usecase) reserve(ctx context.Context, a *dom.Action, l *dom.Line, r Request) error {
	got, err := u.Stock.ReserveSIM(ctx, activationdom.SIMReservation{TenantID: l.TenantID, BrandID: l.BrandID, SIMType: r.NewSIMType,
		ICCID: r.NewICCID, CustomerID: l.CustomerID, AccountID: l.AccountID, Actor: r.Actor})
	if err != nil {
		return err
	}
	a.NewSIMID, a.NewICCID = got.SIMID, got.ICCID
	return u.simChanged(ctx, a, a.NewSIMID, func(s *sim.SIMRecord) (*sim.SIMEvent, error) {
		return &sim.SIMEvent{SIMID: s.SIMID, TenantID: s.TenantID, BrandID: s.BrandID, ICCID: s.ICCID, SIMType: s.SIMType, Status: s.Status,
			EventType: "sim.record.assigned.v1", DataResidencyRegion: a.Region, JurisdictionCode: s.JurisdictionCode, CausationID: a.ID,
			CorrelationID: a.CorrelationID, Reason: "replaces another SIM", Timestamp: u.Now().UTC()}, nil
	})
}

// Close gives up on a change the carrier never answered clearly, after a person
// has looked at the line there and seen that it did not happen.
func (u *Usecase) Close(ctx context.Context, tenantID, customerID, id, reason, actor string) (*dom.Action, error) {
	if strings.TrimSpace(reason) == "" || actor == "" {
		return nil, invalid("reason and actor are required")
	}
	a, err := u.Repo.Get(ctx, tenantID, id, false)
	if err != nil {
		return nil, err
	}
	if a.CustomerID != customerID {
		return nil, dom.ErrNotFound
	}
	if a.Status != dom.NeedsAttention {
		return nil, fmt.Errorf("%w: only a change without a clear answer can be closed", dom.ErrConflict)
	}
	// Read once more, so a change that did happen is never written off.
	if err := u.Advance(ctx, a); err != nil {
		return nil, err
	}
	if a.Status == dom.NeedsAttention && a.ProviderStatus == "" {
		return nil, fmt.Errorf("%w: the carrier's record of the line cannot be read, so it is not known whether the change happened", dom.ErrConflict)
	}
	if a.Status == dom.NeedsAttention {
		err = u.refuse(ctx, a, actor, "closed by staff: "+reason, false)
	}
	return a, err
}

// ─── The worker ──────────────────────────────────────────────────────────────

// Run takes unfinished changes forward until ctx ends.
func (u *Usecase) Run(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		if _, err := u.ProcessDue(ctx, 20); err != nil && ctx.Err() == nil {
			u.Logger.Error("line actions", slog.String("error", err.Error()))
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-u.wake:
		}
	}
}

func (u *Usecase) ProcessDue(ctx context.Context, limit int) (int, error) {
	due, err := u.Repo.ClaimDue(ctx, u.Now().UTC(), lease, limit)
	if err != nil {
		return 0, err
	}
	for i := range due {
		if err := u.Advance(ctx, &due[i]); err != nil {
			u.Logger.Error("line action", slog.String("line_action_id", due[i].ID), slog.String("error", err.Error()))
		}
	}
	return len(due), nil
}

// Advance asks what became of the change and acts on it. It is sent only when
// the gateway says nothing has left under this action's key.
func (u *Usecase) Advance(ctx context.Context, a *dom.Action) error {
	ctx = context.WithValue(context.WithValue(ctx, pgstore.TenantIDKey, a.TenantID), pgstore.BrandIDKey, a.BrandID)
	st, err := u.Gateway.LineChangeStatus(ctx, a)
	if err != nil {
		return u.later(ctx, a, nil, "the carrier's record could not be read")
	}
	if st.Status != activationdom.ProviderNotSent {
		return u.apply(ctx, a, st)
	}
	switch {
	case a.SentAt != nil:
		// It was sent, and now there is no record of it. Never sent again.
		return u.attention(ctx, a, st, "the record of this change at the carrier is gone; check the line there")
	case u.Now().After(a.DeadlineAt):
		return u.refuse(ctx, a, worker, "it could not be sent to the carrier in time: "+a.Note, true)
	}
	reference, err := u.Gateway.ChangeLine(ctx, a)
	if err == nil {
		return u.apply(ctx, a, &activation.ProviderStatus{Status: activationdom.ProviderPending, ProviderTransactionID: reference})
	}
	if st, serr := u.Gateway.LineChangeStatus(ctx, a); serr != nil {
		return u.later(ctx, a, nil, "the change may have been sent; the carrier's record could not be read")
	} else if st.Status != activationdom.ProviderNotSent {
		return u.apply(ctx, a, st)
	}
	why := err.Error()
	var refusal *activation.GatewayError
	if errors.As(err, &refusal) && refusal.Message != "" {
		why = refusal.Message
	}
	switch activation.GatewayCode(err) {
	case activation.GatewayDeclined, activation.GatewayInvalidRequest, activation.GatewayUnsupported:
		return u.refuse(ctx, a, worker, why, true)
	}
	return u.later(ctx, a, nil, why)
}

func (u *Usecase) apply(ctx context.Context, a *dom.Action, st *activation.ProviderStatus) error {
	switch st.Status {
	case activationdom.ProviderConfirmed:
		if err := u.done(ctx, a, st); err != nil {
			return errors.Join(err, u.later(ctx, a, st, "the carrier made the change, but our record could not be updated yet"))
		}
		return nil
	case activationdom.ProviderRejected:
		return u.refuse(ctx, a, worker, strings.TrimSpace("the carrier refused it "+st.ProviderResultCode), false)
	}
	return u.later(ctx, a, st, st.Detail)
}

// later keeps waiting; past the deadline a person is asked to look, once.
func (u *Usecase) later(ctx context.Context, a *dom.Action, st *activation.ProviderStatus, note string) error {
	return u.move(ctx, a, worker, func(_ context.Context, a *dom.Action) (string, error) {
		now := u.Now().UTC()
		a.Checks++
		a.Note, a.ProviderStatus = activation.Truncate(note, 500), ""
		if st != nil {
			a.ProviderStatus = st.Status
			if st.ProviderTransactionID != "" {
				a.ProviderRef = st.ProviderTransactionID
			}
			if a.SentAt == nil && st.Status != activationdom.ProviderInProgress {
				a.SentAt = &now
			}
			if a.Status == dom.Requested {
				a.Status = dom.Sent
			}
		}
		a.NextCheckAt = now.Add(activation.Backoff(firstCheck, maxBackoff, a.Checks))
		// A change never sent is refused at the deadline instead: see Advance.
		if a.Status == dom.Requested || !now.After(a.DeadlineAt) {
			return "", nil
		}
		return u.needsAttention(a, now), nil
	})
}

func (u *Usecase) attention(ctx context.Context, a *dom.Action, st *activation.ProviderStatus, note string) error {
	return u.move(ctx, a, worker, func(_ context.Context, a *dom.Action) (string, error) {
		a.Checks++
		a.Note, a.ProviderStatus = note, st.Status
		return u.needsAttention(a, u.Now().UTC()), nil
	})
}

func (u *Usecase) needsAttention(a *dom.Action, now time.Time) string {
	a.NextCheckAt = now.Add(attentionWait)
	if a.Status == dom.NeedsAttention {
		return ""
	}
	a.Status = dom.NeedsAttention
	u.Logger.Error("a line change has no clear answer from the carrier; check it by hand", slog.String("severity", "P1"),
		slog.String("alert", "LINE_ACTION_UNCLEAR"), slog.String("line_action_id", a.ID), slog.String("tenant_id", a.TenantID))
	return dom.EventNeedsAttention
}

// refuse ends a change that did not happen. A SIM kept for it goes back to
// stock; once anything was sent it must be checked again before it is used.
func (u *Usecase) refuse(ctx context.Context, a *dom.Action, actor, note string, nothingSent bool) error {
	return u.move(ctx, a, actor, func(ctx context.Context, a *dom.Action) (string, error) {
		if a.NewSIMID != "" {
			if err := u.Stock.ReleaseSIM(ctx, a.TenantID, a.NewSIMID, nothingSent, actor); err != nil {
				return "", err
			}
			if err := u.simChanged(ctx, a, a.NewSIMID, func(s *sim.SIMRecord) (*sim.SIMEvent, error) {
				return &sim.SIMEvent{SIMID: s.SIMID, TenantID: s.TenantID, BrandID: s.BrandID, ICCID: s.ICCID, SIMType: s.SIMType, Status: s.Status,
					EventType: "sim.record.released.v1", DataResidencyRegion: a.Region, JurisdictionCode: s.JurisdictionCode, CausationID: a.ID,
					CorrelationID: a.CorrelationID, Reason: "the SIM change did not happen", Timestamp: u.Now().UTC()}, nil
			}); err != nil {
				return "", err
			}
		}
		now := u.Now().UTC()
		a.Status, a.Note, a.FinishedAt = dom.Refused, activation.Truncate(note, 500), &now
		return dom.EventRefused, u.prove(ctx, a, "refused")
	})
}

// done changes our records to what the carrier's record shows, in one
// transaction with the event billing follows.
func (u *Usecase) done(ctx context.Context, a *dom.Action, st *activation.ProviderStatus) error {
	return u.move(ctx, a, worker, func(ctx context.Context, a *dom.Action) (string, error) {
		l, err := u.Repo.Line(ctx, a.TenantID, a.CustomerID, a.SIMID, true)
		if err != nil {
			return "", err
		}
		now := u.Now().UTC()
		if a.SentAt == nil {
			a.SentAt = &now
		}
		a.Status, a.Note, a.FinishedAt, a.ProviderStatus, a.ConfirmedBy = dom.Done, "", &now, st.Status, st.ConfirmedBy
		if st.ProviderTransactionID != "" {
			a.ProviderRef = st.ProviderTransactionID
		}
		if a.Kind == dom.ChangeNumber {
			if st.MSISDN == "" {
				return "", errors.New("the carrier's record does not show the new number")
			}
			a.NewMSISDN = st.MSISDN
		}
		if err := u.prove(ctx, a, "done"); err != nil {
			return "", err
		}
		switch a.Kind {
		case dom.ChangePlan:
			err = u.Repo.SetPlan(ctx, a.TenantID, a.SIMID, a.ProductID, a.PlanReference, a.CreatedBy)
		case dom.ChangeSIM:
			err = u.replace(ctx, a, l)
		case dom.ChangeNumber:
			if err = u.simChanged(ctx, a, a.SIMID, func(s *sim.SIMRecord) (*sim.SIMEvent, error) {
				return s.ChangeNumber(a.NewMSISDN, a.ID, a.EvidenceID, a.CreatedBy)
			}); err == nil {
				err = u.Repo.SetNumber(ctx, a.TenantID, a.SIMID, a.NewMSISDN, a.CreatedBy)
			}
		default:
			err = u.setState(ctx, a, l)
		}
		return dom.EventCompleted, err
	})
}

func (u *Usecase) setState(ctx context.Context, a *dom.Action, l *dom.Line) error {
	to := map[string]string{dom.Suspend: sim.StatusSuspended, dom.Resume: sim.StatusActivated, dom.TurnOff: sim.StatusTerminated}[a.Kind]
	if l.Status != to {
		if err := u.simChanged(ctx, a, a.SIMID, func(s *sim.SIMRecord) (*sim.SIMEvent, error) {
			switch a.Kind {
			case dom.Suspend:
				return s.Suspend(a.Reason, a.ID, a.CreatedBy)
			case dom.Resume:
				return s.Reactivate(a.ID, a.CreatedBy)
			}
			return s.Terminate(a.Reason, a.ID, a.EvidenceID, a.CreatedBy)
		}); err != nil {
			return err
		}
	}
	if l.ProvisioningID == "" {
		return nil
	}
	p, err := u.Provisioning.GetByIDForUpdate(ctx, a.TenantID, l.ProvisioningID)
	if err != nil || p == nil {
		return err
	}
	var e *provisioning.ProvisioningEvent
	switch {
	case a.Kind == dom.Suspend && p.Status == provisioning.StatusActivated:
		e, err = p.Suspend(a.Reason, a.ID, a.CreatedBy)
	case a.Kind == dom.Resume && p.Status == provisioning.StatusSuspended:
		e, err = p.Reactivate(a.ID, a.CreatedBy)
	case a.Kind == dom.TurnOff && (p.Status == provisioning.StatusActivated || p.Status == provisioning.StatusSuspended):
		e, err = p.Deactivate(a.Reason, a.ID, a.EvidenceID, a.CreatedBy)
	default:
		return nil
	}
	if err != nil {
		return err
	}
	if err := u.Provisioning.Update(ctx, p); err != nil {
		return err
	}
	return u.emit(ctx, "ProvisioningRecord", p.ProvisioningID, e.EventType, e)
}

// replace moves the line from its old SIM to the new one, which takes over its
// number, order and activation. A suspended line stays suspended.
func (u *Usecase) replace(ctx context.Context, a *dom.Action, l *dom.Line) error {
	if err := u.simChanged(ctx, a, a.SIMID, func(s *sim.SIMRecord) (*sim.SIMEvent, error) {
		return s.Replace(a.Reason, a.ID, a.EvidenceID, a.CreatedBy)
	}); err != nil {
		return err
	}
	if err := u.simChanged(ctx, a, a.NewSIMID, func(s *sim.SIMRecord) (*sim.SIMEvent, error) {
		s.ProvisioningID, s.OrderID, s.AssignedSubscriberID = l.ProvisioningID, l.OrderID, l.SubscriberID
		return s.Activate(l.MSISDN, a.ID, a.EvidenceID, a.CreatedBy)
	}); err != nil {
		return err
	}
	if l.Status == sim.StatusSuspended {
		if err := u.simChanged(ctx, a, a.NewSIMID, func(s *sim.SIMRecord) (*sim.SIMEvent, error) {
			return s.Suspend("the line was suspended before its SIM was changed", a.ID, a.CreatedBy)
		}); err != nil {
			return err
		}
	}
	if err := u.Repo.MoveActivation(ctx, a.TenantID, a.SIMID, a.NewSIMID, a.CreatedBy); err != nil || u.Allocations == nil {
		return err
	}
	// An internal line stays internal on its new SIM.
	moved, err := u.Allocations.Move(ctx, a.TenantID, a.SIMID, a.NewSIMID, a.CreatedBy)
	if err != nil || moved == nil {
		return err
	}
	return lineallocation.Announce(ctx, u.Outbox, a.TenantID, a.BrandID, a.CreatedBy, *moved)
}

// ─── Helpers ─────────────────────────────────────────────────────────────────

// move changes an action under its lock and writes the event with it. If it
// moved on meanwhile nothing is done; a then holds what is stored.
func (u *Usecase) move(ctx context.Context, a *dom.Action, actor string, change func(context.Context, *dom.Action) (string, error)) error {
	return u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		cur, err := u.Repo.Get(ctx, a.TenantID, a.ID, true)
		if err != nil {
			return err
		}
		if cur.Finished() || cur.Version != a.Version {
			*a = *cur
			return nil
		}
		cur.UpdatedBy = actor
		event, err := change(ctx, cur)
		if err != nil {
			return err
		}
		if err := u.Repo.Update(ctx, cur); err != nil {
			return err
		}
		if event != "" {
			if err := u.emit(ctx, "LineAction", cur.ID, event, cur); err != nil {
				return err
			}
		}
		*a = *cur
		return nil
	})
}

func (u *Usecase) simChanged(ctx context.Context, a *dom.Action, simID string, change func(*sim.SIMRecord) (*sim.SIMEvent, error)) error {
	s, err := u.SIMs.GetByID(ctx, a.TenantID, simID)
	if err != nil {
		return err
	}
	if s == nil {
		return dom.ErrNotFound
	}
	s.DataResidencyRegion, s.CorrelationID = a.Region, a.CorrelationID
	e, err := change(s)
	if err != nil {
		return err
	}
	if err := u.SIMs.Update(ctx, s); err != nil {
		return err
	}
	return u.emit(ctx, "SIM", s.SIMID, e.EventType, e)
}

// prove writes the change to the Evidence Ledger; without it nothing goes on
// (ZN-ADR-012).
func (u *Usecase) prove(ctx context.Context, a *dom.Action, what string) (err error) {
	a.EvidenceID, err = evidenceclient.Record(ctx, u.Evidence, &evidenceclient.AppendRequest{TenantID: a.TenantID, BrandID: a.BrandID,
		AggregateType: "LineAction", AggregateID: a.ID, ProducerService: service, OccurredAt: u.Now().UTC(), JurisdictionCode: a.Jurisdiction,
		DataResidencyRegion: a.Region, Payload: map[string]any{"what": what, "kind": a.Kind, "reason": a.Reason, "customer_id": a.CustomerID,
			"sim_id": a.SIMID, "new_sim_id": a.NewSIMID, "product_id": a.ProductID, "new_number": a.NewMSISDN != "", "price_rule_id": a.PriceRuleID, "requested_by": a.CreatedBy,
			"check_id": a.CheckID, "check_method": a.CheckMethod, "provider_reference": a.ProviderRef, "confirmed_by": a.ConfirmedBy,
			"note": a.Note, "by": a.UpdatedBy}})
	return err
}

func (u *Usecase) emit(ctx context.Context, aggregate, id, event string, payload any) error {
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return u.Outbox.Create(ctx, &outbox.Outbox{AggregateType: aggregate, AggregateID: id, EventType: event, PayloadJSON: string(b), Status: "PENDING"})
}
