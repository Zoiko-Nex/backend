// Package manualtask orchestrates the manual fulfilment work queue (issue #68).
//
// A manual task is created when a MANUAL-routed provisioning record starts. An
// operator (an internal staff member holding orders:fulfil_manual) claims it,
// does the work at the supplier, and completes or fails it. Completion drives
// the provisioning record IN_PROGRESS → ACTIVATED and the order
// PROVISIONING → ACTIVE through their own domain transitions, in one database
// transaction with the task change, the audit row and every outbox event.
//
// Lock order. Every path that touches more than one of these rows takes the
// locks in the same order — order, then task, then provisioning record — so
// two concurrent paths cannot deadlock waiting on each other:
//
//	complete/fail:        order → task → provisioning
//	open (start manual):  order → provisioning → (task insert)
//	order fail/cancel:    order → open tasks
//	provisioning fail:    order → open tasks → provisioning
//	claim/release:        task only
package manualtask

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/zoiko/zoikonex/packages/platform/evidenceclient"

	domain "zoikonex/order-management-provisioning/internal/domain/manualtask"
	"zoikonex/order-management-provisioning/internal/domain/order"
	"zoikonex/order-management-provisioning/internal/domain/outbox"
	"zoikonex/order-management-provisioning/internal/domain/provisioning"
	pgstore "zoikonex/order-management-provisioning/internal/repository/postgres"
	"zoikonex/order-management-provisioning/internal/usecase/fulfilmentgate"
)

// ProducerService is this service's name in the Evidence Ledger.
const ProducerService = "order-management-provisioning"

// EvidenceAggregateType is the aggregate type recorded for completion evidence.
const EvidenceAggregateType = "ManualFulfilmentTask"

// systemActor is recorded when the queue itself acts with no end user (it
// never is for operator actions, which always carry the verified subject).
const systemActor = "manual-fulfilment-usecase"

var (
	// ErrTaskNotFound covers a missing task and one outside the caller's tenant
	// or brand. They are deliberately indistinguishable.
	ErrTaskNotFound = errors.New("manual task not found")
	// ErrEvidenceUnavailable: the Evidence Ledger could not record the
	// completion, so nothing was changed. Retryable.
	ErrEvidenceUnavailable = errors.New("evidence ledger unavailable: the completion was not recorded")
	// ErrProvisioningNotInProgress: the provisioning record is not in a state
	// the task can resolve.
	ErrProvisioningNotInProgress = errors.New("the provisioning record is not IN_PROGRESS")
	// ErrOrderNotProvisioning: the order is not in PROVISIONING, so the task
	// cannot move it.
	ErrOrderNotProvisioning = errors.New("the order is not in PROVISIONING")
	// ErrInconsistentTask: the task's provisioning record or order is missing or
	// not MANUAL-routed. Data the queue did not produce.
	ErrInconsistentTask = errors.New("the task does not match a MANUAL provisioning record and its order")
)

var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

const zeroUUID = "00000000-0000-0000-0000-000000000000"

// Scope is the caller's tenant and brand, both from the verified token. An
// empty BrandID (or the zero UUID, identity-tenancy's tenant-level brand) means
// the caller is not brand-restricted and sees every brand of the tenant.
type Scope struct {
	TenantID string
	BrandID  string
}

func (s Scope) brandRestricted() bool { return s.BrandID != "" && s.BrandID != zeroUUID }

func (s Scope) allows(t *domain.Task) bool {
	if t == nil || !strings.EqualFold(t.TenantID, s.TenantID) {
		return false
	}
	return !s.brandRestricted() || strings.EqualFold(t.BrandID, s.BrandID)
}

// CompleteInput is the operator's report of supplier-side completion.
type CompleteInput struct {
	ProviderReference string
	NetworkIdentity   string
	OperatorNotes     string
}

// TaskDetail is a task with its audit trail.
type TaskDetail struct {
	Task    *domain.Task
	Actions []*domain.Action
}

// Usecase is the operator-facing queue.
type Usecase interface {
	List(ctx context.Context, scope Scope, status, supplierCode string, limit, offset int) ([]*domain.Task, error)
	Get(ctx context.Context, scope Scope, taskID string) (*TaskDetail, error)
	ListByOrder(ctx context.Context, scope Scope, orderID string) ([]*domain.Task, error)
	Claim(ctx context.Context, scope Scope, taskID, operator string) (*domain.Task, error)
	Release(ctx context.Context, scope Scope, taskID, operator, reason string) (*domain.Task, error)
	Complete(ctx context.Context, scope Scope, taskID, operator string, in CompleteInput) (*domain.Task, error)
	Fail(ctx context.Context, scope Scope, taskID, operator, reason, notes string) (*domain.Task, error)
}

// Deps are the collaborators. Evidence may be nil, in which case every
// completion is refused with ErrEvidenceUnavailable rather than recorded
// without evidence.
type Deps struct {
	Tasks        domain.Repository
	Orders       order.OrderRepository
	Provisioning provisioning.ProvisioningRepository
	Outbox       outbox.OutboxRepository
	Tx           pgstore.TxManager
	Evidence     evidenceclient.Client
	Now          func() time.Time
	// Gate is the product routing activation check (issue #70). When set,
	// completing a task of an enrolled brand activates the order only if
	// every product of the order is then fulfilled; otherwise the order stays
	// PROVISIONING and is activated later. Nil, or a brand that is not
	// enrolled: completion activates the order, as before.
	Gate *fulfilmentgate.Gate
}

type usecase struct{ d Deps }

// New builds the queue usecase.
func New(d Deps) Usecase {
	if d.Now == nil {
		d.Now = func() time.Time { return time.Now().UTC() }
	}
	return &usecase{d: d}
}

func (u *usecase) List(ctx context.Context, scope Scope, status, supplierCode string, limit, offset int) ([]*domain.Task, error) {
	if scope.TenantID == "" {
		return nil, domain.ErrMissingTenantID
	}
	if status != "" && !domain.ValidStatus(status) {
		return nil, fmt.Errorf("%w: unknown status %q", domain.ErrInvalidTransition, status)
	}
	if supplierCode != "" && !provisioning.ValidSupplierCode(supplierCode) {
		return nil, domain.ErrInvalidSupplierCode
	}
	f := domain.Filter{TenantID: scope.TenantID, Status: status, SupplierCode: supplierCode, Limit: limit, Offset: offset}
	if scope.brandRestricted() {
		f.BrandID = scope.BrandID
	}
	return u.d.Tasks.List(ctx, f)
}

func (u *usecase) Get(ctx context.Context, scope Scope, taskID string) (*TaskDetail, error) {
	t, err := u.load(ctx, scope, taskID, false)
	if err != nil {
		return nil, err
	}
	actions, err := u.d.Tasks.ListActions(ctx, scope.TenantID, t.TaskID)
	if err != nil {
		return nil, err
	}
	return &TaskDetail{Task: t, Actions: actions}, nil
}

func (u *usecase) ListByOrder(ctx context.Context, scope Scope, orderID string) ([]*domain.Task, error) {
	if scope.TenantID == "" {
		return nil, domain.ErrMissingTenantID
	}
	tasks, err := u.d.Tasks.ListByOrder(ctx, scope.TenantID, orderID)
	if err != nil {
		return nil, err
	}
	out := make([]*domain.Task, 0, len(tasks))
	for _, t := range tasks {
		if scope.allows(t) {
			out = append(out, t)
		}
	}
	return out, nil
}

// load returns the task when it exists inside scope, else ErrTaskNotFound.
func (u *usecase) load(ctx context.Context, scope Scope, taskID string, forUpdate bool) (*domain.Task, error) {
	if scope.TenantID == "" {
		return nil, domain.ErrMissingTenantID
	}
	if !uuidPattern.MatchString(taskID) {
		return nil, ErrTaskNotFound
	}
	var (
		t   *domain.Task
		err error
	)
	if forUpdate {
		t, err = u.d.Tasks.GetByIDForUpdate(ctx, scope.TenantID, taskID)
	} else {
		t, err = u.d.Tasks.GetByID(ctx, scope.TenantID, taskID)
	}
	if err != nil {
		return nil, err
	}
	if !scope.allows(t) {
		return nil, ErrTaskNotFound
	}
	return t, nil
}

func (u *usecase) Claim(ctx context.Context, scope Scope, taskID, operator string) (*domain.Task, error) {
	if strings.TrimSpace(operator) == "" {
		return nil, domain.ErrMissingOperator
	}
	var out *domain.Task
	err := u.d.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		t, err := u.load(ctx, scope, taskID, true)
		if err != nil {
			return err
		}
		ch, err := t.Claim(operator, u.d.Now())
		if err != nil {
			return err
		}
		if err := persist(ctx, u.d.Tasks, u.d.Outbox, t, ch); err != nil {
			return err
		}
		out = t
		return nil
	})
	return out, err
}

func (u *usecase) Release(ctx context.Context, scope Scope, taskID, operator, reason string) (*domain.Task, error) {
	if strings.TrimSpace(operator) == "" {
		return nil, domain.ErrMissingOperator
	}
	var out *domain.Task
	err := u.d.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		t, err := u.load(ctx, scope, taskID, true)
		if err != nil {
			return err
		}
		ch, err := t.Release(operator, strings.TrimSpace(reason), u.d.Now())
		if err != nil {
			return err
		}
		if err := persist(ctx, u.d.Tasks, u.d.Outbox, t, ch); err != nil {
			return err
		}
		out = t
		return nil
	})
	return out, err
}

// resolution holds the three rows a complete/fail locks, already verified.
type resolution struct {
	task *domain.Task
	prov *provisioning.ProvisioningRecord
	ord  *order.Order
}

// lockForResolution takes the locks in the documented order (order → task →
// provisioning) and verifies the rows are in a state the task can resolve.
func (u *usecase) lockForResolution(ctx context.Context, scope Scope, taskID, operator string) (*resolution, error) {
	// Unlocked read to learn the order id; everything is re-checked under lock.
	peek, err := u.load(ctx, scope, taskID, false)
	if err != nil {
		return nil, err
	}
	o, err := u.d.Orders.GetByIDForUpdate(ctx, scope.TenantID, peek.OrderID)
	if err != nil {
		return nil, err
	}
	t, err := u.load(ctx, scope, taskID, true)
	if err != nil {
		return nil, err
	}
	if err := t.CheckCanResolve(operator); err != nil {
		return nil, err
	}
	p, err := u.d.Provisioning.GetByIDForUpdate(ctx, scope.TenantID, t.ProvisioningID)
	if err != nil {
		return nil, err
	}
	if o == nil || p == nil || !p.IsManual() || p.OrderID != t.OrderID || o.OrderID != t.OrderID {
		return nil, ErrInconsistentTask
	}
	if p.Status != provisioning.StatusInProgress {
		return nil, fmt.Errorf("%w (it is %s)", ErrProvisioningNotInProgress, p.Status)
	}
	if o.Status != order.StatusProvisioning {
		return nil, fmt.Errorf("%w (it is %s)", ErrOrderNotProvisioning, o.Status)
	}
	return &resolution{task: t, prov: p, ord: o}, nil
}

// Complete records the operator's completion and activates the provisioning
// record and the order, atomically.
//
// Evidence. The Evidence Ledger is a separate service; its append cannot be
// part of this PostgreSQL transaction and this code does not pretend it is.
// The append is made while the rows are locked and BEFORE anything is written,
// under a deterministic event_id derived from the evidence payload. Outcomes:
//
//   - Ledger fails: nothing has been written; the transaction rolls back and the
//     operator gets a retryable ErrEvidenceUnavailable.
//   - Ledger succeeds, local commit then fails (or the response is lost): a
//     retry builds the same payload, so the same event_id, and the ledger
//     returns the record it already holds (idempotent append, evidence-ledger
//     migration 000003). No second evidence record is created.
//   - The evidence_id returned is stored on the task, the provisioning record
//     and the order in the same transaction as their transitions. A completed
//     task always has one (chk_manual_task_completed).
//
// The one residue: if the local commit fails and the operator never retries,
// the ledger keeps a record of an attempted completion that did not take
// effect. The ledger is append-only by design, so that record stays; it carries
// the task id, and the task itself shows it was never completed.
func (u *usecase) Complete(ctx context.Context, scope Scope, taskID, operator string, in CompleteInput) (*domain.Task, error) {
	if strings.TrimSpace(operator) == "" {
		return nil, domain.ErrMissingOperator
	}
	if u.d.Evidence == nil {
		return nil, ErrEvidenceUnavailable
	}
	var out *domain.Task
	err := u.d.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		r, err := u.lockForResolution(ctx, scope, taskID, operator)
		if err != nil {
			return err
		}
		t, p, o := r.task, r.prov, r.ord
		ci := domain.CompletionInput{
			ProviderReference:       strings.TrimSpace(in.ProviderReference),
			NetworkIdentity:         strings.TrimSpace(in.NetworkIdentity),
			ExistingNetworkIdentity: p.NetworkIdentity,
			OperatorNotes:           in.OperatorNotes,
		}
		if err := domain.ValidateCompletion(ci); err != nil {
			return err
		}

		payload := completionEvidencePayload(t, operator, ci.ProviderReference)
		eventID, err := deterministicEventID(payload)
		if err != nil {
			return err
		}
		now := u.d.Now()
		resp, err := u.d.Evidence.Append(ctx, &evidenceclient.AppendRequest{
			AggregateType:       EvidenceAggregateType,
			AggregateID:         t.TaskID,
			ProducerService:     ProducerService,
			EventID:             eventID,
			OccurredAt:          now,
			JurisdictionCode:    t.JurisdictionCode,
			Payload:             payload,
			CorrelationID:       uuidOrEmpty(t.CorrelationID),
			CausationID:         uuidOrEmpty(t.TaskID),
			TenantID:            t.TenantID,
			BrandID:             t.BrandID,
			DataResidencyRegion: t.DataResidencyRegion,
		})
		if err != nil {
			return fmt.Errorf("%w: %v", ErrEvidenceUnavailable, err)
		}
		if resp == nil || strings.TrimSpace(resp.EvidenceID) == "" {
			return fmt.Errorf("%w: the ledger returned no evidence_id", ErrEvidenceUnavailable)
		}

		ch, err := t.Complete(operator, ci, resp.EvidenceID, eventID, now)
		if err != nil {
			return err
		}
		if err := persist(ctx, u.d.Tasks, u.d.Outbox, t, ch); err != nil {
			return err
		}

		pe, err := p.Activate(t.ProviderReference, ci.NetworkIdentity, t.TaskID, resp.EvidenceID, operator)
		if err != nil {
			return err
		}
		if err := u.d.Provisioning.Update(ctx, p); err != nil {
			return err
		}
		if err := writeOutbox(ctx, u.d.Outbox, "ProvisioningRecord", p.ProvisioningID, pe.EventType, pe); err != nil {
			return err
		}

		if u.d.Gate != nil {
			// Checked after the task and record are written, inside this
			// transaction, so this product counts as fulfilled.
			switch err := u.d.Gate.CheckActivation(ctx, o); {
			case errors.Is(err, fulfilmentgate.ErrFulfilmentIncomplete):
				out = t // other products are outstanding: the order waits
				return nil
			case err != nil:
				return err
			}
		}
		oe, err := o.Activate(t.TaskID, resp.EvidenceID, operator)
		if err != nil {
			return err
		}
		if err := u.d.Orders.Update(ctx, o); err != nil {
			return err
		}
		if err := writeOutbox(ctx, u.d.Outbox, "Order", o.OrderID, oe.EventType, oe); err != nil {
			return err
		}
		out = t
		return nil
	})
	return out, err
}

// Fail records that the supplier could not do the work, and fails the
// provisioning record and the order through their compensating transitions.
func (u *usecase) Fail(ctx context.Context, scope Scope, taskID, operator, reason, notes string) (*domain.Task, error) {
	if strings.TrimSpace(operator) == "" {
		return nil, domain.ErrMissingOperator
	}
	if err := domain.ValidateFailure(reason, notes); err != nil {
		return nil, err
	}
	reason = strings.TrimSpace(reason)
	var out *domain.Task
	err := u.d.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		r, err := u.lockForResolution(ctx, scope, taskID, operator)
		if err != nil {
			return err
		}
		t, p, o := r.task, r.prov, r.ord
		ch, err := t.Fail(operator, reason, notes, u.d.Now())
		if err != nil {
			return err
		}
		if err := persist(ctx, u.d.Tasks, u.d.Outbox, t, ch); err != nil {
			return err
		}
		failure := "manual fulfilment failed: " + reason
		pe, err := p.Fail(failure, t.TaskID, operator)
		if err != nil {
			return err
		}
		if err := u.d.Provisioning.Update(ctx, p); err != nil {
			return err
		}
		if err := writeOutbox(ctx, u.d.Outbox, "ProvisioningRecord", p.ProvisioningID, pe.EventType, pe); err != nil {
			return err
		}
		oe, err := o.Fail(failure, t.TaskID, operator)
		if err != nil {
			return err
		}
		if err := u.d.Orders.Update(ctx, o); err != nil {
			return err
		}
		if err := writeOutbox(ctx, u.d.Outbox, "Order", o.OrderID, oe.EventType, oe); err != nil {
			return err
		}
		out = t
		return nil
	})
	return out, err
}

// ─── Shared with the order and provisioning usecases ─────────────────────────

// Store is what the order and provisioning usecases need to open and cancel
// tasks inside their own transactions.
type Store struct {
	Tasks  domain.Repository
	Outbox outbox.OutboxRepository
}

// OpenTask creates the task for a MANUAL provisioning record that has just
// started, with its audit row and created event. It must run inside the
// caller's transaction, after the order row is locked.
func (s Store) OpenTask(ctx context.Context, p *provisioning.ProvisioningRecord, o *order.Order, actor string, now time.Time) (*domain.Task, error) {
	residency := p.DataResidencyRegion
	if residency == "" {
		residency = o.DataResidencyRegion
	}
	t, ch, err := domain.Open(
		"", p.TenantID, p.BrandID, p.OrderID, p.ProvisioningID, p.SupplierCode, domain.TypeMobileActivation,
		o.CountryCode, p.JurisdictionCode, residency,
		p.CorrelationID, p.ProvisioningID, p.TraceID, systemActor, actor, now,
	)
	if err != nil {
		return nil, err
	}
	if err := s.Tasks.Create(ctx, t); err != nil {
		return nil, err
	}
	// The id is assigned by the database; carry it into the event and audit row.
	ch.Event.TaskID, ch.Action.TaskID = t.TaskID, t.TaskID
	if err := s.Tasks.AppendAction(ctx, ch.Action); err != nil {
		return nil, err
	}
	return t, writeOutbox(ctx, s.Outbox, "ManualFulfilmentTask", t.TaskID, ch.Event.EventType, ch.Event)
}

// CancelOpen cancels each open task (already locked by the caller) because
// the order or provisioning record it serves was failed or cancelled through
// another route.
func (s Store) CancelOpen(ctx context.Context, tasks []*domain.Task, actor, reason string, now time.Time) error {
	for _, t := range tasks {
		if !domain.IsOpenStatus(t.Status) {
			continue
		}
		ch, err := t.Cancel(actor, reason, now)
		if err != nil {
			return err
		}
		if err := persist(ctx, s.Tasks, s.Outbox, t, ch); err != nil {
			return err
		}
	}
	return nil
}

func persist(ctx context.Context, tasks domain.Repository, ob outbox.OutboxRepository, t *domain.Task, ch *domain.Change) error {
	if err := tasks.Update(ctx, t); err != nil {
		return err
	}
	if err := tasks.AppendAction(ctx, ch.Action); err != nil {
		return err
	}
	return writeOutbox(ctx, ob, "ManualFulfilmentTask", t.TaskID, ch.Event.EventType, ch.Event)
}

func writeOutbox(ctx context.Context, ob outbox.OutboxRepository, aggregateType, aggregateID, eventType string, event any) error {
	payload, err := json.Marshal(event)
	if err != nil {
		return err
	}
	return ob.Create(ctx, &outbox.Outbox{
		AggregateType: aggregateType, AggregateID: aggregateID,
		EventType: eventType, PayloadJSON: string(payload), Status: "PENDING",
	})
}

// completionEvidencePayload is the fact being evidenced. It is deterministic
// for a given task and report (no timestamps), so a retry produces the same
// payload and therefore the same event_id. It carries no operator notes and no
// network identity: notes are free text that could contain personal data, and
// the evidence ledger is append-only (CLAUDE.md P0-7). The provider reference
// is the supplier's own reference for the work, which ties the record to the
// line at the supplier without copying subscriber data.
func completionEvidencePayload(t *domain.Task, operator, providerReference string) map[string]any {
	return map[string]any{
		"fact":               "ordering.manual_task.completed",
		"task_id":            t.TaskID,
		"tenant_id":          t.TenantID,
		"brand_id":           t.BrandID,
		"order_id":           t.OrderID,
		"provisioning_id":    t.ProvisioningID,
		"supplier_code":      t.SupplierCode,
		"task_type":          t.TaskType,
		"operator":           operator,
		"provider_reference": providerReference,
		"task_version":       t.Version,
		"outcome":            "COMPLETED",
	}
}

// deterministicEventID derives a UUID (version 5 layout) from the SHA-256 of
// the canonical payload. Same payload → same id; any change → a new id.
func deterministicEventID(payload map[string]any) (string, error) {
	b, err := json.Marshal(payload) // map keys are marshalled in sorted order
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(append([]byte("zoikonex:ordering:manual-task-evidence:"), b...))
	u := sum[:16]
	u[6] = (u[6] & 0x0f) | 0x50
	u[8] = (u[8] & 0x3f) | 0x80
	h := hex.EncodeToString(u)
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32], nil
}

func uuidOrEmpty(s string) string {
	if uuidPattern.MatchString(s) {
		return s
	}
	return ""
}
