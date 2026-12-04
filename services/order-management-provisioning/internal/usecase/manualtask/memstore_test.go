package manualtask_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"

	"github.com/zoiko/zoikonex/packages/platform/evidenceclient"

	domain "zoikonex/order-management-provisioning/internal/domain/manualtask"
	"zoikonex/order-management-provisioning/internal/domain/order"
	"zoikonex/order-management-provisioning/internal/domain/outbox"
	"zoikonex/order-management-provisioning/internal/domain/provisioning"
)

// memDB is an in-memory stand-in for the ordering schema. Its transaction
// manager snapshots every table before running fn and restores the snapshot if
// fn fails, so tests can assert that a failed operation leaves no partial
// writes, exactly as a rolled-back PostgreSQL transaction would. Updates apply
// the same optimistic lock as the real repositories (stored version must be
// new version - 1).
type memDB struct {
	mu      sync.Mutex
	orders  map[string]order.Order
	provs   map[string]provisioning.ProvisioningRecord
	tasks   map[string]domain.Task
	actions []domain.Action
	outbox  []outbox.Outbox
	seq     int

	// failOrderUpdate makes the next order Update fail (after everything
	// before it in the transaction has been written).
	failOrderUpdate error
}

func newMemDB() *memDB {
	return &memDB{
		orders: map[string]order.Order{},
		provs:  map[string]provisioning.ProvisioningRecord{},
		tasks:  map[string]domain.Task{},
	}
}

type snapshot struct {
	orders  map[string]order.Order
	provs   map[string]provisioning.ProvisioningRecord
	tasks   map[string]domain.Task
	actions []domain.Action
	outbox  []outbox.Outbox
}

func (db *memDB) snap() snapshot {
	s := snapshot{
		orders: map[string]order.Order{}, provs: map[string]provisioning.ProvisioningRecord{},
		tasks:   map[string]domain.Task{},
		actions: append([]domain.Action(nil), db.actions...),
		outbox:  append([]outbox.Outbox(nil), db.outbox...),
	}
	for k, v := range db.orders {
		s.orders[k] = v
	}
	for k, v := range db.provs {
		s.provs[k] = v
	}
	for k, v := range db.tasks {
		s.tasks[k] = v
	}
	return s
}

func (db *memDB) restore(s snapshot) {
	db.orders, db.provs, db.tasks, db.actions, db.outbox = s.orders, s.provs, s.tasks, s.actions, s.outbox
}

// ─── TxManager ───────────────────────────────────────────────────────────────

type memTx struct{ db *memDB }

func (m memTx) WithinTransaction(ctx context.Context, fn func(ctx context.Context) error) error {
	m.db.mu.Lock()
	s := m.db.snap()
	m.db.mu.Unlock()
	if err := fn(ctx); err != nil {
		m.db.mu.Lock()
		m.db.restore(s)
		m.db.mu.Unlock()
		return err
	}
	return nil
}

// ─── Orders ──────────────────────────────────────────────────────────────────

type memOrders struct{ db *memDB }

func (r memOrders) Create(_ context.Context, o *order.Order) error {
	r.db.mu.Lock()
	defer r.db.mu.Unlock()
	r.db.orders[o.OrderID] = *o
	return nil
}
func (r memOrders) GetByID(_ context.Context, tenantID, id string) (*order.Order, error) {
	r.db.mu.Lock()
	defer r.db.mu.Unlock()
	o, ok := r.db.orders[id]
	if !ok || o.TenantID != tenantID {
		return nil, nil
	}
	return &o, nil
}
func (r memOrders) GetByIDForUpdate(ctx context.Context, tenantID, id string) (*order.Order, error) {
	return r.GetByID(ctx, tenantID, id)
}
func (r memOrders) Update(_ context.Context, o *order.Order) error {
	r.db.mu.Lock()
	defer r.db.mu.Unlock()
	if err := r.db.failOrderUpdate; err != nil {
		r.db.failOrderUpdate = nil
		return err
	}
	cur, ok := r.db.orders[o.OrderID]
	if !ok || cur.TenantID != o.TenantID {
		return errors.New("order not found")
	}
	if cur.Version != o.Version-1 {
		return order.ErrVersionConflict
	}
	r.db.orders[o.OrderID] = *o
	return nil
}
func (r memOrders) ListByAccount(context.Context, string, string, int, int) ([]*order.Order, error) {
	return nil, nil
}
func (r memOrders) ListByCustomer(context.Context, string, string, int, int) ([]*order.Order, error) {
	return nil, nil
}
func (r memOrders) ListByTenant(context.Context, string, string, int, int) ([]*order.Order, error) {
	return nil, nil
}

// ─── Provisioning ────────────────────────────────────────────────────────────

type memProvs struct{ db *memDB }

func (r memProvs) Create(_ context.Context, p *provisioning.ProvisioningRecord) error {
	r.db.mu.Lock()
	defer r.db.mu.Unlock()
	if p.ProvisioningID == "" {
		r.db.seq++
		p.ProvisioningID = fmt.Sprintf("00000000-0000-4000-8000-%012d", r.db.seq)
	}
	r.db.provs[p.ProvisioningID] = *p
	return nil
}
func (r memProvs) GetByID(_ context.Context, tenantID, id string) (*provisioning.ProvisioningRecord, error) {
	r.db.mu.Lock()
	defer r.db.mu.Unlock()
	p, ok := r.db.provs[id]
	if !ok || p.TenantID != tenantID {
		return nil, nil
	}
	return &p, nil
}
func (r memProvs) GetByIDForUpdate(ctx context.Context, tenantID, id string) (*provisioning.ProvisioningRecord, error) {
	return r.GetByID(ctx, tenantID, id)
}
func (r memProvs) GetByOrderID(context.Context, string, string) (*provisioning.ProvisioningRecord, error) {
	return nil, nil
}
func (r memProvs) Update(_ context.Context, p *provisioning.ProvisioningRecord) error {
	r.db.mu.Lock()
	defer r.db.mu.Unlock()
	cur, ok := r.db.provs[p.ProvisioningID]
	if !ok || cur.TenantID != p.TenantID {
		return errors.New("provisioning not found")
	}
	if cur.Version != p.Version-1 {
		return provisioning.ErrVersionConflict
	}
	if cur.FulfilmentRoute != p.FulfilmentRoute || cur.SupplierCode != p.SupplierCode {
		return errors.New("route is immutable")
	}
	r.db.provs[p.ProvisioningID] = *p
	return nil
}
func (r memProvs) ListByCustomer(context.Context, string, string, int, int) ([]*provisioning.ProvisioningRecord, error) {
	return nil, nil
}

// ─── Tasks ───────────────────────────────────────────────────────────────────

type memTasks struct{ db *memDB }

func (r memTasks) Create(_ context.Context, t *domain.Task) error {
	r.db.mu.Lock()
	defer r.db.mu.Unlock()
	for _, x := range r.db.tasks {
		if x.ProvisioningID == t.ProvisioningID && domain.IsOpenStatus(x.Status) {
			return domain.ErrOpenTaskExists
		}
	}
	if t.TaskID == "" {
		r.db.seq++
		t.TaskID = fmt.Sprintf("0000000a-0000-4000-8000-%012d", r.db.seq)
	}
	r.db.tasks[t.TaskID] = *t
	return nil
}
func (r memTasks) GetByID(_ context.Context, tenantID, id string) (*domain.Task, error) {
	r.db.mu.Lock()
	defer r.db.mu.Unlock()
	t, ok := r.db.tasks[id]
	if !ok || t.TenantID != tenantID {
		return nil, nil
	}
	return &t, nil
}
func (r memTasks) GetByIDForUpdate(ctx context.Context, tenantID, id string) (*domain.Task, error) {
	return r.GetByID(ctx, tenantID, id)
}
func (r memTasks) filter(keep func(domain.Task) bool) []*domain.Task {
	r.db.mu.Lock()
	defer r.db.mu.Unlock()
	var out []*domain.Task
	for _, t := range r.db.tasks {
		if keep(t) {
			c := t
			out = append(out, &c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].TaskID < out[j].TaskID })
	return out
}
func (r memTasks) ListOpenByOrderForUpdate(_ context.Context, tenantID, orderID string) ([]*domain.Task, error) {
	return r.filter(func(t domain.Task) bool {
		return t.TenantID == tenantID && t.OrderID == orderID && domain.IsOpenStatus(t.Status)
	}), nil
}
func (r memTasks) ListOpenByProvisioningForUpdate(_ context.Context, tenantID, provID string) ([]*domain.Task, error) {
	return r.filter(func(t domain.Task) bool {
		return t.TenantID == tenantID && t.ProvisioningID == provID && domain.IsOpenStatus(t.Status)
	}), nil
}
func (r memTasks) ListByOrder(_ context.Context, tenantID, orderID string) ([]*domain.Task, error) {
	return r.filter(func(t domain.Task) bool { return t.TenantID == tenantID && t.OrderID == orderID }), nil
}
func (r memTasks) List(_ context.Context, f domain.Filter) ([]*domain.Task, error) {
	return r.filter(func(t domain.Task) bool {
		return t.TenantID == f.TenantID && (f.BrandID == "" || t.BrandID == f.BrandID) &&
			(f.Status == "" || t.Status == f.Status) && (f.SupplierCode == "" || t.SupplierCode == f.SupplierCode)
	}), nil
}
func (r memTasks) Update(_ context.Context, t *domain.Task) error {
	r.db.mu.Lock()
	defer r.db.mu.Unlock()
	cur, ok := r.db.tasks[t.TaskID]
	if !ok || cur.TenantID != t.TenantID || cur.Version != t.Version-1 {
		return domain.ErrVersionConflict
	}
	r.db.tasks[t.TaskID] = *t
	return nil
}
func (r memTasks) AppendAction(_ context.Context, a *domain.Action) error {
	r.db.mu.Lock()
	defer r.db.mu.Unlock()
	r.db.actions = append(r.db.actions, *a)
	return nil
}
func (r memTasks) ListActions(_ context.Context, tenantID, taskID string) ([]*domain.Action, error) {
	r.db.mu.Lock()
	defer r.db.mu.Unlock()
	var out []*domain.Action
	for _, a := range r.db.actions {
		if a.TenantID == tenantID && a.TaskID == taskID {
			c := a
			out = append(out, &c)
		}
	}
	return out, nil
}

// ─── Outbox ──────────────────────────────────────────────────────────────────

type memOutbox struct{ db *memDB }

func (r memOutbox) Create(_ context.Context, m *outbox.Outbox) error {
	r.db.mu.Lock()
	defer r.db.mu.Unlock()
	r.db.outbox = append(r.db.outbox, *m)
	return nil
}
func (r memOutbox) GetPending(context.Context, int) ([]outbox.Outbox, error) { return nil, nil }
func (r memOutbox) MarkProcessed(context.Context, string) error              { return nil }

func (db *memDB) eventTypes() []string {
	db.mu.Lock()
	defer db.mu.Unlock()
	out := make([]string, 0, len(db.outbox))
	for _, m := range db.outbox {
		out = append(out, m.EventType)
	}
	return out
}

// ─── Evidence Ledger ─────────────────────────────────────────────────────────

// fakeLedger behaves like the Evidence Ledger after migration 000003: an
// append under an event_id already recorded returns the existing evidence_id.
type fakeLedger struct {
	mu        sync.Mutex
	calls     []*evidenceclient.AppendRequest
	byEventID map[string]string
	records   int
	failNext  error
}

func newFakeLedger() *fakeLedger { return &fakeLedger{byEventID: map[string]string{}} }

func (l *fakeLedger) Append(_ context.Context, req *evidenceclient.AppendRequest) (*evidenceclient.AppendResponse, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls = append(l.calls, req)
	if err := l.failNext; err != nil {
		l.failNext = nil
		return nil, err
	}
	if id, ok := l.byEventID[req.EventID]; ok {
		return &evidenceclient.AppendResponse{EvidenceID: id}, nil
	}
	l.records++
	id := fmt.Sprintf("e0000000-0000-4000-8000-%012d", l.records)
	l.byEventID[req.EventID] = id
	return &evidenceclient.AppendResponse{EvidenceID: id, ChainSequence: int64(l.records)}, nil
}

func (l *fakeLedger) Verify(context.Context, string) (*evidenceclient.VerifyResponse, error) {
	return &evidenceclient.VerifyResponse{Valid: true}, nil
}

func payloadOf(req *evidenceclient.AppendRequest) string {
	b, _ := json.Marshal(req.Payload)
	return string(b)
}
