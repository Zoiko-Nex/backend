package manualtask_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	domain "zoikonex/order-management-provisioning/internal/domain/manualtask"
	"zoikonex/order-management-provisioning/internal/domain/order"
	"zoikonex/order-management-provisioning/internal/domain/provisioning"
	pgstore "zoikonex/order-management-provisioning/internal/repository/postgres"
	"zoikonex/order-management-provisioning/internal/usecase/manualtask"
	ucorder "zoikonex/order-management-provisioning/internal/usecase/order"
	ucprov "zoikonex/order-management-provisioning/internal/usecase/provisioning"
)

const (
	tenantA    = "11111111-1111-4111-8111-111111111111"
	tenantB    = "99999999-9999-4999-8999-999999999999"
	brandX     = "22222222-2222-4222-8222-222222222222"
	brandY     = "33333333-3333-4333-8333-333333333333"
	zeroBrand  = "00000000-0000-0000-0000-000000000000"
	orderID    = "44444444-4444-4444-8444-444444444444"
	customerID = "55555555-5555-4555-8555-555555555555"
	accountID  = "66666666-6666-4666-8666-666666666666"
	productID  = "77777777-7777-4777-8777-777777777777"
	operator   = "staff-alice"
	operator2  = "staff-bob"
)

var scopeX = manualtask.Scope{TenantID: tenantA, BrandID: brandX}

type fixture struct {
	db     *memDB
	ledger *fakeLedger
	queue  manualtask.Usecase
	orders ucorder.OrderUsecase
	provs  ucprov.ProvisioningUsecase
	provID string
	taskID string
}

func actorCtx(actor string) context.Context {
	return pgstore.WithActorID(context.Background(), actor)
}

// newFixture builds an order in PROVISIONING and a provisioning record on the
// given route, then starts provisioning through the real provisioning usecase.
func newFixture(t *testing.T, route string) *fixture {
	t.Helper()
	db := newMemDB()
	ledger := newFakeLedger()
	store := manualtask.Store{Tasks: memTasks{db}, Outbox: memOutbox{db}}
	f := &fixture{
		db: db, ledger: ledger,
		queue: manualtask.New(manualtask.Deps{
			Tasks: memTasks{db}, Orders: memOrders{db}, Provisioning: memProvs{db},
			Outbox: memOutbox{db}, Tx: memTx{db}, Evidence: ledger,
			Now: func() time.Time { return time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC) },
		}),
		orders: ucorder.WithSellability(ucorder.NewOrderUsecaseWithManualTasks(store, memOrders{db}, nil, memOutbox{db}, memTx{db}), allowSellable{}),
		provs:  ucprov.WithSellability(ucprov.NewProvisioningUsecaseWithManualFulfilment(store, memProvs{db}, nil, memOutbox{db}, memTx{db}, memOrders{db}), allowSellable{}),
	}
	db.orders[orderID] = order.Order{
		OrderID: orderID, TenantID: tenantA, BrandID: brandX, CustomerID: customerID, AccountID: accountID,
		OrderType: order.TypeNewService, Status: order.StatusProvisioning, CatalogVersionID: "cv1",
		CurrencyCode: "GBP", CountryCode: "GB", DataResidencyRegion: "eu-west-2", Version: 4,
		CorrelationID: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
	}
	supplier := ""
	if route == provisioning.RouteManual {
		supplier = "BT_OPS"
	}
	ctx := actorCtx("sales-agent")
	p, err := f.provs.CreateProvisioningRecordWithRoute(ctx, route, supplier,
		"", orderID, tenantA, brandX, customerID, accountID, "", productID, "", "MOBILE", "GB",
		"aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", "trace-1")
	if err != nil {
		t.Fatalf("create provisioning: %v", err)
	}
	f.provID = p.ProvisioningID
	if err := f.provs.StartProvisioning(ctx, tenantA, f.provID); err != nil {
		t.Fatalf("start provisioning: %v", err)
	}
	if route == provisioning.RouteManual {
		tasks, _ := memTasks{db}.ListByOrder(context.Background(), tenantA, orderID)
		if len(tasks) != 1 {
			t.Fatalf("manual start created %d tasks, want 1", len(tasks))
		}
		f.taskID = tasks[0].TaskID
	}
	return f
}

func (f *fixture) claim(t *testing.T, op string) {
	t.Helper()
	if _, err := f.queue.Claim(context.Background(), scopeX, f.taskID, op); err != nil {
		t.Fatalf("claim: %v", err)
	}
}

func (f *fixture) state() (domain.Task, provisioning.ProvisioningRecord, order.Order, int) {
	f.db.mu.Lock()
	defer f.db.mu.Unlock()
	return f.db.tasks[f.taskID], f.db.provs[f.provID], f.db.orders[orderID], len(f.db.outbox)
}

var completion = manualtask.CompleteInput{ProviderReference: "BTOPS-4711", NetworkIdentity: "447700900123", OperatorNotes: "activated by BT Ops"}

// ─── Task creation ───────────────────────────────────────────────────────────

func TestManualProvisioningStartCreatesExactlyOneTask(t *testing.T) {
	f := newFixture(t, provisioning.RouteManual)
	task, prov, _, _ := f.state()
	if task.Status != domain.StatusOpen || task.SupplierCode != "BT_OPS" || task.TaskType != domain.TypeMobileActivation ||
		task.TenantID != tenantA || task.BrandID != brandX || task.OrderID != orderID || task.ProvisioningID != f.provID {
		t.Fatalf("task = %+v", task)
	}
	if task.CreatedBy != "sales-agent" || task.DataResidencyRegion == "" {
		t.Errorf("task actor/residency = %q/%q", task.CreatedBy, task.DataResidencyRegion)
	}
	if prov.Status != provisioning.StatusInProgress || prov.FulfilmentRoute != provisioning.RouteManual {
		t.Errorf("provisioning = %s/%s", prov.Status, prov.FulfilmentRoute)
	}
	types := f.db.eventTypes()
	if types[len(types)-1] != domain.EventCreated {
		t.Errorf("last event %q, want %s (events %v)", types[len(types)-1], domain.EventCreated, types)
	}
	if len(f.db.actions) != 1 || f.db.actions[0].Action != domain.ActionCreated {
		t.Errorf("audit = %+v", f.db.actions)
	}
	// Starting again is an illegal provisioning transition and writes nothing.
	before := len(f.db.tasks)
	if err := f.provs.StartProvisioning(actorCtx("x"), tenantA, f.provID); err == nil {
		t.Fatal("second start succeeded")
	}
	if len(f.db.tasks) != before {
		t.Fatal("second start created another task")
	}
}

func TestDuplicateOpenTaskIsPrevented(t *testing.T) {
	f := newFixture(t, provisioning.RouteManual)
	p, _ := memProvs{f.db}.GetByID(context.Background(), tenantA, f.provID)
	o, _ := memOrders{f.db}.GetByID(context.Background(), tenantA, orderID)
	store := manualtask.Store{Tasks: memTasks{f.db}, Outbox: memOutbox{f.db}}
	if _, err := store.OpenTask(context.Background(), p, o, "x", time.Now()); !errors.Is(err, domain.ErrOpenTaskExists) {
		t.Fatalf("err = %v, want ErrOpenTaskExists", err)
	}
}

func TestAPIProvisioningCreatesNoTaskAndActivatesAsBefore(t *testing.T) {
	f := newFixture(t, provisioning.RouteAPI)
	if len(f.db.tasks) != 0 {
		t.Fatalf("API route created %d tasks", len(f.db.tasks))
	}
	if err := f.provs.ActivateProvisioning(actorCtx("api"), tenantA, f.provID, "NEXUS-1", "447700900999"); err != nil {
		t.Fatalf("generic activation of an API record: %v", err)
	}
	if err := f.orders.ActivateOrder(actorCtx("api"), tenantA, orderID); err != nil {
		t.Fatalf("generic order activation with no manual task: %v", err)
	}
	_, prov, ord, _ := f.state()
	if prov.Status != provisioning.StatusActivated || ord.Status != order.StatusActive || prov.FulfilmentRoute != provisioning.RouteAPI {
		t.Errorf("API path ended %s/%s/%s", prov.Status, ord.Status, prov.FulfilmentRoute)
	}
	if prov.UpdatedBy != "api" || ord.UpdatedBy != "api" {
		t.Errorf("updated_by = %q/%q, want the verified actor", prov.UpdatedBy, ord.UpdatedBy)
	}
}

func TestManualStartRequiresTheOrderInProvisioning(t *testing.T) {
	db := newMemDB()
	store := manualtask.Store{Tasks: memTasks{db}, Outbox: memOutbox{db}}
	provs := ucprov.WithSellability(ucprov.NewProvisioningUsecaseWithManualFulfilment(store, memProvs{db}, nil, memOutbox{db}, memTx{db}, memOrders{db}), allowSellable{})
	db.orders[orderID] = order.Order{OrderID: orderID, TenantID: tenantA, BrandID: brandX, CustomerID: customerID,
		AccountID: accountID, Status: order.StatusConfirmed, Version: 3}
	p, err := provs.CreateProvisioningRecordWithRoute(context.Background(), provisioning.RouteManual, "BT_OPS",
		"", orderID, tenantA, brandX, customerID, accountID, "", productID, "", "MOBILE", "GB", "c", "t")
	if err != nil {
		t.Fatal(err)
	}
	if err := provs.StartProvisioning(context.Background(), tenantA, p.ProvisioningID); !errors.Is(err, manualtask.ErrOrderNotProvisioning) {
		t.Fatalf("err = %v, want ErrOrderNotProvisioning", err)
	}
	if len(db.tasks) != 0 || db.provs[p.ProvisioningID].Status != provisioning.StatusPending {
		t.Fatal("refused start left a task or moved the record")
	}
}

func TestRouteAndSupplierAreValidated(t *testing.T) {
	db := newMemDB()
	store := manualtask.Store{Tasks: memTasks{db}, Outbox: memOutbox{db}}
	provs := ucprov.WithSellability(ucprov.NewProvisioningUsecaseWithManualFulfilment(store, memProvs{db}, nil, memOutbox{db}, memTx{db}, memOrders{db}), allowSellable{})
	db.orders[orderID] = order.Order{OrderID: orderID, TenantID: tenantA, CustomerID: customerID, AccountID: accountID, Status: order.StatusProvisioning}
	for _, c := range []struct{ route, supplier string }{{"FAX", "BT_OPS"}, {"manual", "BT_OPS"}, {provisioning.RouteManual, ""}, {provisioning.RouteManual, "bt ops"}} {
		_, err := provs.CreateProvisioningRecordWithRoute(context.Background(), c.route, c.supplier,
			"", orderID, tenantA, brandX, customerID, accountID, "", productID, "", "MOBILE", "GB", "c", "t")
		if err == nil {
			t.Errorf("route %q supplier %q accepted", c.route, c.supplier)
		}
	}
	if len(db.provs) != 0 {
		t.Fatal("an invalid route was persisted")
	}
}

func TestManualRoutingFailsClosedWithoutTheQueue(t *testing.T) {
	db := newMemDB()
	provs := ucprov.WithSellability(ucprov.NewProvisioningUsecase(memProvs{db}, nil, memOutbox{db}, memTx{db}, memOrders{db}), allowSellable{})
	_, err := provs.CreateProvisioningRecordWithRoute(context.Background(), provisioning.RouteManual, "BT_OPS",
		"", orderID, tenantA, brandX, customerID, accountID, "", productID, "", "MOBILE", "GB", "c", "t")
	if !errors.Is(err, domain.ErrManualQueueUnavailable) {
		t.Fatalf("err = %v, want ErrManualQueueUnavailable", err)
	}
}

// ─── Completion ──────────────────────────────────────────────────────────────

func TestCompletionActivatesProvisioningAndOrderAtomically(t *testing.T) {
	f := newFixture(t, provisioning.RouteManual)
	f.claim(t, operator)
	_, _, _, outboxBefore := f.state()

	got, err := f.queue.Complete(context.Background(), scopeX, f.taskID, operator, completion)
	if err != nil {
		t.Fatalf("complete: %v", err)
	}
	task, prov, ord, outboxAfter := f.state()
	if got.Status != domain.StatusCompleted || task.Status != domain.StatusCompleted {
		t.Fatalf("task status %s", task.Status)
	}
	if prov.Status != provisioning.StatusActivated || prov.ProviderRef != "BTOPS-4711" || prov.NetworkIdentity != "447700900123" {
		t.Errorf("provisioning = %s ref=%q id=%q", prov.Status, prov.ProviderRef, prov.NetworkIdentity)
	}
	if ord.Status != order.StatusActive {
		t.Errorf("order = %s, want ACTIVE (not COMPLETED)", ord.Status)
	}
	// The verified operator is recorded everywhere.
	if task.ResolvedBy != operator || task.UpdatedBy != operator || prov.UpdatedBy != operator || ord.UpdatedBy != operator {
		t.Errorf("actors task=%q/%q prov=%q order=%q", task.ResolvedBy, task.UpdatedBy, prov.UpdatedBy, ord.UpdatedBy)
	}
	// Evidence recorded and its reference persisted on all three aggregates.
	if len(f.ledger.calls) != 1 || task.EvidenceID == "" || prov.EvidenceID != task.EvidenceID || ord.EvidenceID != task.EvidenceID {
		t.Fatalf("evidence calls=%d task=%q prov=%q order=%q", len(f.ledger.calls), task.EvidenceID, prov.EvidenceID, ord.EvidenceID)
	}
	call := f.ledger.calls[0]
	if call.EventID == "" || call.EventID != task.EvidenceEventID || call.AggregateID != f.taskID ||
		call.ProducerService != manualtask.ProducerService || call.TenantID != tenantA || call.BrandID != brandX {
		t.Errorf("evidence request %+v", call)
	}
	payload := payloadOf(call)
	if !strings.Contains(payload, operator) || !strings.Contains(payload, "BTOPS-4711") {
		t.Errorf("evidence payload lacks operator or provider reference: %s", payload)
	}
	if strings.Contains(payload, "447700900123") || strings.Contains(payload, "activated by BT Ops") {
		t.Errorf("evidence payload contains network identity or operator notes: %s", payload)
	}
	// One task event, the existing provisioning-activated and order-activated
	// events, all in the same transaction.
	if outboxAfter-outboxBefore != 3 {
		t.Fatalf("outbox grew by %d, want 3", outboxAfter-outboxBefore)
	}
	types := f.db.eventTypes()[outboxBefore:]
	want := []string{domain.EventCompleted, "provisioning.record.activated.v1", "ordering.order.activated.v1"}
	for i := range want {
		if types[i] != want[i] {
			t.Errorf("event %d = %s, want %s", i, types[i], want[i])
		}
	}
	if last := f.db.actions[len(f.db.actions)-1]; last.Action != domain.ActionCompleted || last.Actor != operator {
		t.Errorf("audit = %+v", last)
	}
}

func TestEvidenceFailureChangesNothing(t *testing.T) {
	f := newFixture(t, provisioning.RouteManual)
	f.claim(t, operator)
	taskBefore, provBefore, ordBefore, outboxBefore := f.state()
	actionsBefore := len(f.db.actions)

	f.ledger.failNext = errors.New("ledger down")
	if _, err := f.queue.Complete(context.Background(), scopeX, f.taskID, operator, completion); !errors.Is(err, manualtask.ErrEvidenceUnavailable) {
		t.Fatalf("err = %v, want ErrEvidenceUnavailable", err)
	}
	task, prov, ord, outboxAfter := f.state()
	if task.Status != taskBefore.Status || prov.Status != provBefore.Status || ord.Status != ordBefore.Status ||
		outboxAfter != outboxBefore || len(f.db.actions) != actionsBefore {
		t.Fatalf("partial change after evidence failure: task=%s prov=%s order=%s outbox %d→%d",
			task.Status, prov.Status, ord.Status, outboxBefore, outboxAfter)
	}
	// And the operator can simply retry.
	if _, err := f.queue.Complete(context.Background(), scopeX, f.taskID, operator, completion); err != nil {
		t.Fatalf("retry after ledger recovery: %v", err)
	}
}

func TestCompletionIsRefusedWithoutAnEvidenceLedger(t *testing.T) {
	f := newFixture(t, provisioning.RouteManual)
	f.claim(t, operator)
	queue := manualtask.New(manualtask.Deps{Tasks: memTasks{f.db}, Orders: memOrders{f.db}, Provisioning: memProvs{f.db},
		Outbox: memOutbox{f.db}, Tx: memTx{f.db}})
	if _, err := queue.Complete(context.Background(), scopeX, f.taskID, operator, completion); !errors.Is(err, manualtask.ErrEvidenceUnavailable) {
		t.Fatalf("err = %v, want ErrEvidenceUnavailable", err)
	}
	if task, _, _, _ := f.state(); task.Status != domain.StatusClaimed {
		t.Fatalf("task moved to %s without evidence", task.Status)
	}
}

// A failure AFTER the ledger accepted the evidence rolls the local transaction
// back. The retry produces the same event_id, the ledger answers with the
// record it already holds, and exactly one evidence record exists.
func TestRetryAfterLocalFailureReusesTheSameEvidence(t *testing.T) {
	f := newFixture(t, provisioning.RouteManual)
	f.claim(t, operator)
	_, _, _, outboxBefore := f.state()

	f.db.failOrderUpdate = errors.New("connection reset")
	if _, err := f.queue.Complete(context.Background(), scopeX, f.taskID, operator, completion); err == nil {
		t.Fatal("complete succeeded despite the order write failing")
	}
	task, prov, ord, outboxAfter := f.state()
	if task.Status != domain.StatusClaimed || prov.Status != provisioning.StatusInProgress || ord.Status != order.StatusProvisioning || outboxAfter != outboxBefore {
		t.Fatalf("partial commit: task=%s prov=%s order=%s outbox %d→%d", task.Status, prov.Status, ord.Status, outboxBefore, outboxAfter)
	}

	if _, err := f.queue.Complete(context.Background(), scopeX, f.taskID, operator, completion); err != nil {
		t.Fatalf("retry: %v", err)
	}
	if len(f.ledger.calls) != 2 || f.ledger.calls[0].EventID != f.ledger.calls[1].EventID {
		t.Fatalf("retry used a different event_id: %v", f.ledger.calls)
	}
	if f.ledger.records != 1 {
		t.Fatalf("ledger holds %d evidence records for one completion, want 1", f.ledger.records)
	}
	task, _, _, _ = f.state()
	if task.EvidenceID != f.ledger.byEventID[task.EvidenceEventID] {
		t.Errorf("task evidence %q does not match the ledger's record", task.EvidenceID)
	}
}

func TestSecondCompletionCannotActivateAgain(t *testing.T) {
	f := newFixture(t, provisioning.RouteManual)
	f.claim(t, operator)
	if _, err := f.queue.Complete(context.Background(), scopeX, f.taskID, operator, completion); err != nil {
		t.Fatal(err)
	}
	_, _, ordBefore, outboxBefore := f.state()
	if _, err := f.queue.Complete(context.Background(), scopeX, f.taskID, operator, completion); !errors.Is(err, domain.ErrInvalidTransition) {
		t.Fatalf("second completion err = %v, want ErrInvalidTransition", err)
	}
	_, _, ord, outboxAfter := f.state()
	if outboxAfter != outboxBefore || ord.Version != ordBefore.Version || len(f.ledger.calls) != 1 {
		t.Fatalf("second completion had effects: outbox %d→%d, order v%d→v%d, ledger calls %d",
			outboxBefore, outboxAfter, ordBefore.Version, ord.Version, len(f.ledger.calls))
	}
}

func TestCompletionChecksTheOperatorAndState(t *testing.T) {
	f := newFixture(t, provisioning.RouteManual)
	// Not claimed yet.
	if _, err := f.queue.Complete(context.Background(), scopeX, f.taskID, operator, completion); !errors.Is(err, domain.ErrInvalidTransition) {
		t.Errorf("complete unclaimed: %v", err)
	}
	f.claim(t, operator)
	if _, err := f.queue.Complete(context.Background(), scopeX, f.taskID, operator2, completion); !errors.Is(err, domain.ErrNotAssignee) {
		t.Errorf("complete by another operator: %v", err)
	}
	bad := completion
	bad.ProviderReference = ""
	if _, err := f.queue.Complete(context.Background(), scopeX, f.taskID, operator, bad); !errors.Is(err, domain.ErrInvalidProviderRef) {
		t.Errorf("missing reference: %v", err)
	}
	// Order moved away from PROVISIONING behind the queue's back.
	f.db.mu.Lock()
	o := f.db.orders[orderID]
	o.Status = order.StatusFailed
	f.db.orders[orderID] = o
	f.db.mu.Unlock()
	if _, err := f.queue.Complete(context.Background(), scopeX, f.taskID, operator, completion); !errors.Is(err, manualtask.ErrOrderNotProvisioning) {
		t.Errorf("order not provisioning: %v", err)
	}
	if len(f.ledger.calls) != 0 {
		t.Errorf("evidence was appended for a refused completion (%d calls)", len(f.ledger.calls))
	}
}

// ─── Failure and cancellation ────────────────────────────────────────────────

func TestFailureFailsTaskProvisioningAndOrder(t *testing.T) {
	f := newFixture(t, provisioning.RouteManual)
	f.claim(t, operator)
	_, _, _, outboxBefore := f.state()
	if _, err := f.queue.Fail(context.Background(), scopeX, f.taskID, operator, "BT Ops: no capacity", ""); err != nil {
		t.Fatalf("fail: %v", err)
	}
	task, prov, ord, outboxAfter := f.state()
	if task.Status != domain.StatusFailed || task.ResolvedBy != operator || task.ResolutionReason != "BT Ops: no capacity" {
		t.Errorf("task = %+v", task)
	}
	if prov.Status != provisioning.StatusFailed || ord.Status != order.StatusFailed {
		t.Errorf("provisioning/order = %s/%s, want FAILED/FAILED", prov.Status, ord.Status)
	}
	if prov.UpdatedBy != operator || ord.UpdatedBy != operator {
		t.Errorf("actors = %q/%q", prov.UpdatedBy, ord.UpdatedBy)
	}
	types := f.db.eventTypes()[outboxBefore:]
	if outboxAfter-outboxBefore != 3 || types[0] != domain.EventFailed || types[1] != "provisioning.record.failed.v1" || types[2] != "ordering.order.failed.v1" {
		t.Errorf("events = %v", types)
	}
	if _, err := f.queue.Fail(context.Background(), scopeX, f.taskID, operator, "", ""); !errors.Is(err, domain.ErrMissingReason) {
		t.Errorf("fail without reason: %v", err)
	}
}

func TestFailingTheOrderCancelsItsOpenTask(t *testing.T) {
	f := newFixture(t, provisioning.RouteManual)
	f.claim(t, operator)
	if err := f.orders.FailOrder(actorCtx("supervisor"), tenantA, orderID, "customer withdrew"); err != nil {
		t.Fatalf("fail order: %v", err)
	}
	task, _, ord, _ := f.state()
	if task.Status != domain.StatusCancelled || task.ResolvedBy != "supervisor" || !strings.Contains(task.ResolutionReason, "customer withdrew") {
		t.Errorf("task = %s by %q (%q)", task.Status, task.ResolvedBy, task.ResolutionReason)
	}
	if ord.Status != order.StatusFailed {
		t.Errorf("order = %s", ord.Status)
	}
	if _, err := f.queue.Complete(context.Background(), scopeX, f.taskID, operator, completion); err == nil {
		t.Error("a cancelled task was completed")
	}
}

func TestFailingProvisioningCancelsItsOpenTask(t *testing.T) {
	f := newFixture(t, provisioning.RouteManual)
	if err := f.provs.FailProvisioning(actorCtx("supervisor"), tenantA, f.provID, "duplicate request"); err != nil {
		t.Fatalf("fail provisioning: %v", err)
	}
	task, prov, _, _ := f.state()
	if task.Status != domain.StatusCancelled || prov.Status != provisioning.StatusFailed {
		t.Errorf("task/provisioning = %s/%s", task.Status, prov.Status)
	}
}

// ─── Bypass protection ───────────────────────────────────────────────────────

func TestGenericActivationCannotBypassTheQueue(t *testing.T) {
	f := newFixture(t, provisioning.RouteManual)
	if err := f.provs.ActivateProvisioning(actorCtx("someone"), tenantA, f.provID, "X", "447700900000"); !errors.Is(err, domain.ErrManualFulfilmentRequired) {
		t.Errorf("generic provisioning activation: %v", err)
	}
	if err := f.orders.ActivateOrder(actorCtx("someone"), tenantA, orderID); !errors.Is(err, domain.ErrManualFulfilmentRequired) {
		t.Errorf("generic order activation: %v", err)
	}
	task, prov, ord, _ := f.state()
	if task.Status != domain.StatusOpen || prov.Status != provisioning.StatusInProgress || ord.Status != order.StatusProvisioning {
		t.Fatalf("bypass attempt changed state: %s/%s/%s", task.Status, prov.Status, ord.Status)
	}
}

// ─── Isolation, claim/release ────────────────────────────────────────────────

func TestTenantAndBrandIsolation(t *testing.T) {
	f := newFixture(t, provisioning.RouteManual)
	ctx := context.Background()
	for name, scope := range map[string]manualtask.Scope{
		"other tenant": {TenantID: tenantB},
		"other brand":  {TenantID: tenantA, BrandID: brandY},
	} {
		if _, err := f.queue.Get(ctx, scope, f.taskID); !errors.Is(err, manualtask.ErrTaskNotFound) {
			t.Errorf("%s get: %v", name, err)
		}
		if _, err := f.queue.Claim(ctx, scope, f.taskID, operator); !errors.Is(err, manualtask.ErrTaskNotFound) {
			t.Errorf("%s claim: %v", name, err)
		}
		list, _ := f.queue.List(ctx, scope, "", "", 50, 0)
		byOrder, _ := f.queue.ListByOrder(ctx, scope, orderID)
		if len(list) != 0 || len(byOrder) != 0 {
			t.Errorf("%s sees %d/%d tasks", name, len(list), len(byOrder))
		}
	}
	// Same brand, and a tenant-level token (no brand / zero brand), see it.
	for _, scope := range []manualtask.Scope{scopeX, {TenantID: tenantA}, {TenantID: tenantA, BrandID: zeroBrand}} {
		if _, err := f.queue.Get(ctx, scope, f.taskID); err != nil {
			t.Errorf("scope %+v: %v", scope, err)
		}
	}
	if task, _, _, _ := f.state(); task.Status != domain.StatusOpen {
		t.Fatal("an out-of-scope claim changed the task")
	}
}

func TestClaimRecordsTheOperatorAndConcurrentClaimLoses(t *testing.T) {
	f := newFixture(t, provisioning.RouteManual)
	f.claim(t, operator)
	if _, err := f.queue.Claim(context.Background(), scopeX, f.taskID, operator2); !errors.Is(err, domain.ErrInvalidTransition) {
		t.Errorf("second claim: %v", err)
	}
	d, err := f.queue.Get(context.Background(), scopeX, f.taskID)
	if err != nil {
		t.Fatal(err)
	}
	if d.Task.AssignedTo != operator || d.Task.ClaimedAt == nil {
		t.Errorf("assigned_to %q", d.Task.AssignedTo)
	}
	if len(d.Actions) != 2 || d.Actions[1].Action != domain.ActionClaimed || d.Actions[1].Actor != operator {
		t.Errorf("audit trail %+v", d.Actions)
	}
	if _, err := f.queue.Release(context.Background(), scopeX, f.taskID, operator2, ""); !errors.Is(err, domain.ErrNotAssignee) {
		t.Errorf("release by another operator: %v", err)
	}
	if _, err := f.queue.Release(context.Background(), scopeX, f.taskID, operator, "end of shift"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.queue.Claim(context.Background(), scopeX, f.taskID, operator2); err != nil {
		t.Errorf("claim after release: %v", err)
	}
}

func TestListFiltersAndValidates(t *testing.T) {
	f := newFixture(t, provisioning.RouteManual)
	ctx := context.Background()
	open, _ := f.queue.List(ctx, scopeX, domain.StatusOpen, "BT_OPS", 50, 0)
	claimed, _ := f.queue.List(ctx, scopeX, domain.StatusClaimed, "", 50, 0)
	other, _ := f.queue.List(ctx, scopeX, "", "OTHER_SUPPLIER", 50, 0)
	if len(open) != 1 || len(claimed) != 0 || len(other) != 0 {
		t.Errorf("filters: open=%d claimed=%d other=%d", len(open), len(claimed), len(other))
	}
	if _, err := f.queue.List(ctx, scopeX, "DONE", "", 50, 0); err == nil {
		t.Error("unknown status accepted")
	}
	if _, err := f.queue.List(ctx, manualtask.Scope{}, "", "", 50, 0); err == nil {
		t.Error("missing tenant accepted")
	}
}
