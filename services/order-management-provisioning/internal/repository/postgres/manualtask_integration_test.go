//go:build integration

package postgres_test

// Database-backed tests for the manual fulfilment queue (issue #68): the real
// repositories, transaction manager, row locks and optimistic locks against
// PostgreSQL with migrations through 000005 applied.
//
//	OMP_INTEGRATION_DSN='postgres://…/omp?sslmode=disable' \
//	  go test -tags integration ./internal/repository/postgres/ -run Integration -v

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/zoiko/zoikonex/packages/platform/evidenceclient"

	"zoikonex/order-management-provisioning/internal/domain/manualtask"
	"zoikonex/order-management-provisioning/internal/domain/order"
	"zoikonex/order-management-provisioning/internal/domain/outbox"
	"zoikonex/order-management-provisioning/internal/domain/provisioning"
	pgstore "zoikonex/order-management-provisioning/internal/repository/postgres"
	ucmanual "zoikonex/order-management-provisioning/internal/usecase/manualtask"
	ucorder "zoikonex/order-management-provisioning/internal/usecase/order"
	ucprov "zoikonex/order-management-provisioning/internal/usecase/provisioning"
)

// dedupeLedger stands in for the Evidence Ledger with its idempotent append.
type dedupeLedger struct {
	mu      sync.Mutex
	byEvent map[string]string
	calls   int
}

func (l *dedupeLedger) Append(_ context.Context, req *evidenceclient.AppendRequest) (*evidenceclient.AppendResponse, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls++
	if id, ok := l.byEvent[req.EventID]; ok {
		return &evidenceclient.AppendResponse{EvidenceID: id}, nil
	}
	id := uuid()
	l.byEvent[req.EventID] = id
	return &evidenceclient.AppendResponse{EvidenceID: id}, nil
}
func (l *dedupeLedger) Verify(context.Context, string) (*evidenceclient.VerifyResponse, error) {
	return &evidenceclient.VerifyResponse{Valid: true}, nil
}

type manualEnv struct {
	env
	tasks  manualtask.Repository
	queue  ucmanual.Usecase
	ledger *dedupeLedger
}

func setupManual(t *testing.T) manualEnv {
	t.Helper()
	base := setup(t)
	pool := base.pool
	tx := pgstore.NewTxManager(pool)
	orders := pgstore.NewOrderRepository(pool)
	provs := pgstore.NewProvisioningRepository(pool)
	outbox := pgstore.NewOutboxRepository(pool)
	tasks := pgstore.NewManualTaskRepository(pool)
	store := ucmanual.Store{Tasks: tasks, Outbox: outbox}
	ledger := &dedupeLedger{byEvent: map[string]string{}}
	base.ordUC = ucorder.WithSellability(ucorder.NewOrderUsecaseWithManualTasks(store, orders, base.items, outbox, tx, allowCustomerAccountOwnership{}), allowSellable{})
	base.provUC = ucprov.WithSellability(ucprov.NewProvisioningUsecaseWithManualFulfilment(store, provs, pgstore.NewSIMRepository(pool), outbox, tx, orders), allowSellable{})
	return manualEnv{
		env: base, tasks: tasks, ledger: ledger,
		queue: ucmanual.New(ucmanual.Deps{Tasks: tasks, Orders: orders, Provisioning: provs, Outbox: outbox, Tx: tx, Evidence: ledger}),
	}
}

type manualCase struct {
	tenant, brand, orderID, provID, taskID string
}

func (c manualCase) scope() ucmanual.Scope {
	return ucmanual.Scope{TenantID: c.tenant, BrandID: c.brand}
}

// newManualCase creates an order in PROVISIONING and a MANUAL provisioning
// record, and starts it, all through the real usecases.
func newManualCase(t *testing.T, e manualEnv, route string) manualCase {
	t.Helper()
	ctx := pgstore.WithActorID(context.Background(), "sales-agent")
	c := manualCase{tenant: uuid(), brand: uuid()}
	o, err := e.ordUC.CreateOrder(ctx, uuid(), c.tenant, c.brand, uuid(), uuid(), "",
		order.TypeNewService, "CAT-IT", "", "GB", "GB", "GBP", uuid(), "it-trace")
	if err != nil {
		t.Fatalf("create order: %v", err)
	}
	c.orderID = o.OrderID
	for _, step := range []func(context.Context, string, string) error{e.ordUC.ValidateOrder, e.ordUC.ConfirmOrder, e.ordUC.StartProvisioning} {
		if err := step(ctx, c.tenant, c.orderID); err != nil {
			t.Fatalf("order step: %v", err)
		}
	}
	supplier := ""
	if route == provisioning.RouteManual {
		supplier = "BT_OPS"
	}
	p, err := e.provUC.CreateProvisioningRecordWithRoute(ctx, route, supplier, "", c.orderID, c.tenant, c.brand,
		o.CustomerID, o.AccountID, "", uuid(), "", "MOBILE", "GB", uuid(), "it-trace")
	if err != nil {
		t.Fatalf("create provisioning: %v", err)
	}
	c.provID = p.ProvisioningID
	if err := e.provUC.StartProvisioning(ctx, c.tenant, c.provID); err != nil {
		t.Fatalf("start provisioning: %v", err)
	}
	if route == provisioning.RouteManual {
		tasks, err := e.tasks.ListByOrder(context.Background(), c.tenant, c.orderID)
		if err != nil || len(tasks) != 1 {
			t.Fatalf("tasks after manual start = %d (%v), want 1", len(tasks), err)
		}
		c.taskID = tasks[0].TaskID
	}
	return c
}

type dbState struct {
	taskStatus, taskEvidence, provStatus, provRoute, provEvidence, provUpdatedBy string
	orderStatus, orderEvidence, orderUpdatedBy                                   string
	orderVersion, actions, outboxRows                                            int
}

func readState(t *testing.T, e manualEnv, c manualCase) dbState {
	t.Helper()
	ctx := context.Background()
	var s dbState
	if c.taskID != "" {
		if err := e.pool.QueryRow(ctx, `SELECT status, evidence_id FROM ordering.manual_fulfilment_tasks WHERE task_id=$1`, c.taskID).
			Scan(&s.taskStatus, &s.taskEvidence); err != nil {
			t.Fatal(err)
		}
		if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM ordering.manual_fulfilment_task_actions WHERE task_id=$1`, c.taskID).Scan(&s.actions); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.pool.QueryRow(ctx, `SELECT status, fulfilment_route, evidence_id, COALESCE(updated_by,'') FROM ordering.provisioning_records WHERE provisioning_id=$1`, c.provID).
		Scan(&s.provStatus, &s.provRoute, &s.provEvidence, &s.provUpdatedBy); err != nil {
		t.Fatal(err)
	}
	if err := e.pool.QueryRow(ctx, `SELECT status, evidence_id, COALESCE(updated_by,''), version FROM ordering.orders WHERE order_id=$1`, c.orderID).
		Scan(&s.orderStatus, &s.orderEvidence, &s.orderUpdatedBy, &s.orderVersion); err != nil {
		t.Fatal(err)
	}
	if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM ordering.outbox WHERE aggregate_id IN ($1,$2,$3)`, c.taskID, c.provID, c.orderID).Scan(&s.outboxRows); err != nil {
		t.Fatal(err)
	}
	return s
}

var itCompletion = ucmanual.CompleteInput{ProviderReference: "BTOPS-IT-1", NetworkIdentity: "447700900123"}

func TestIntegrationManualTaskCompletesEndToEnd(t *testing.T) {
	e := setupManual(t)
	c := newManualCase(t, e, provisioning.RouteManual)
	ctx := context.Background()
	if _, err := e.queue.Claim(ctx, c.scope(), c.taskID, "staff-alice"); err != nil {
		t.Fatalf("claim: %v", err)
	}
	before := readState(t, e, c)
	if _, err := e.queue.Complete(ctx, c.scope(), c.taskID, "staff-alice", itCompletion); err != nil {
		t.Fatalf("complete: %v", err)
	}
	s := readState(t, e, c)
	if s.taskStatus != "COMPLETED" || s.provStatus != "ACTIVATED" || s.orderStatus != "ACTIVE" {
		t.Fatalf("after completion task=%s prov=%s order=%s", s.taskStatus, s.provStatus, s.orderStatus)
	}
	if s.taskEvidence == "" || s.provEvidence != s.taskEvidence || s.orderEvidence != s.taskEvidence {
		t.Errorf("evidence task=%q prov=%q order=%q", s.taskEvidence, s.provEvidence, s.orderEvidence)
	}
	if s.provUpdatedBy != "staff-alice" || s.orderUpdatedBy != "staff-alice" {
		t.Errorf("updated_by prov=%q order=%q, want the operator", s.provUpdatedBy, s.orderUpdatedBy)
	}
	if s.outboxRows-before.outboxRows != 3 || s.orderVersion != before.orderVersion+1 {
		t.Errorf("outbox +%d (want 3), order version %d→%d", s.outboxRows-before.outboxRows, before.orderVersion, s.orderVersion)
	}
	var names []string
	rows, _ := e.pool.Query(ctx, `SELECT event_type FROM ordering.outbox WHERE aggregate_id=$1 ORDER BY created_at`, c.taskID)
	for rows.Next() {
		var n string
		_ = rows.Scan(&n)
		names = append(names, n)
	}
	rows.Close()
	if len(names) != 3 || names[0] != manualtask.EventCreated || names[1] != manualtask.EventClaimed || names[2] != manualtask.EventCompleted {
		t.Errorf("task outbox events = %v", names)
	}
	// Audit trail is append-only at the database.
	if _, err := e.pool.Exec(ctx, `UPDATE ordering.manual_fulfilment_task_actions SET actor='x' WHERE task_id=$1`, c.taskID); err == nil {
		t.Error("audit row was updatable")
	}
	// Generic activation of the (now completed) order is still governed by the
	// state machine: ACTIVE → ACTIVE is illegal.
	if err := e.ordUC.ActivateOrder(ctx, c.tenant, c.orderID); err == nil {
		t.Error("order activated twice")
	}
}

func TestIntegrationConcurrentCompletionActivatesOnce(t *testing.T) {
	e := setupManual(t)
	c := newManualCase(t, e, provisioning.RouteManual)
	ctx := context.Background()
	if _, err := e.queue.Claim(ctx, c.scope(), c.taskID, "staff-alice"); err != nil {
		t.Fatal(err)
	}
	before := readState(t, e, c)

	const n = 8
	var wg sync.WaitGroup
	errs := make([]error, n)
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			in := itCompletion
			in.ProviderReference = fmt.Sprintf("BTOPS-IT-%d", i) // distinct payloads, distinct evidence ids
			_, errs[i] = e.queue.Complete(ctx, c.scope(), c.taskID, "staff-alice", in)
		}(i)
	}
	close(start)
	wg.Wait()

	succeeded := 0
	for _, err := range errs {
		switch {
		case err == nil:
			succeeded++
		case errors.Is(err, manualtask.ErrInvalidTransition), errors.Is(err, manualtask.ErrVersionConflict),
			errors.Is(err, order.ErrVersionConflict), errors.Is(err, ucmanual.ErrOrderNotProvisioning),
			errors.Is(err, ucmanual.ErrProvisioningNotInProgress):
		default:
			t.Errorf("unexpected error: %v", err)
		}
	}
	if succeeded != 1 {
		t.Fatalf("%d concurrent completions succeeded, want exactly 1", succeeded)
	}
	s := readState(t, e, c)
	if s.orderVersion != before.orderVersion+1 || s.outboxRows-before.outboxRows != 3 {
		t.Fatalf("order version %d→%d, outbox +%d: activated more than once", before.orderVersion, s.orderVersion, s.outboxRows-before.outboxRows)
	}
	var activated int
	_ = e.pool.QueryRow(ctx, `SELECT count(*) FROM ordering.outbox WHERE aggregate_id=$1 AND payload_json->'payload'->>'event_type'='ordering.order.activated.v1'`, c.orderID).Scan(&activated)
	if activated != 1 {
		t.Errorf("order-activated events = %d, want 1", activated)
	}
}

func TestIntegrationConcurrentClaimsHaveOneWinner(t *testing.T) {
	e := setupManual(t)
	c := newManualCase(t, e, provisioning.RouteManual)
	const n = 10
	var wg sync.WaitGroup
	winners := make(chan string, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			op := fmt.Sprintf("staff-%d", i)
			if _, err := e.queue.Claim(context.Background(), c.scope(), c.taskID, op); err == nil {
				winners <- op
			}
		}(i)
	}
	wg.Wait()
	close(winners)
	var won []string
	for w := range winners {
		won = append(won, w)
	}
	if len(won) != 1 {
		t.Fatalf("%d claims succeeded, want 1: %v", len(won), won)
	}
	var assigned string
	_ = e.pool.QueryRow(context.Background(), `SELECT assigned_to FROM ordering.manual_fulfilment_tasks WHERE task_id=$1`, c.taskID).Scan(&assigned)
	if assigned != won[0] {
		t.Errorf("assigned_to = %q, winner %q", assigned, won[0])
	}
}

// Failing the order while an operator completes the task: whichever commits
// first wins and the other is refused, never a mix.
func TestIntegrationCompletionRacingOrderFailureIsConsistent(t *testing.T) {
	e := setupManual(t)
	for i := 0; i < 5; i++ {
		c := newManualCase(t, e, provisioning.RouteManual)
		if _, err := e.queue.Claim(context.Background(), c.scope(), c.taskID, "staff-alice"); err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		var completeErr, failErr error
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, completeErr = e.queue.Complete(context.Background(), c.scope(), c.taskID, "staff-alice", itCompletion)
		}()
		go func() {
			defer wg.Done()
			failErr = e.ordUC.FailOrder(pgstore.WithActorID(context.Background(), "supervisor"), c.tenant, c.orderID, "withdrawn")
		}()
		wg.Wait()
		s := readState(t, e, c)
		switch {
		case completeErr == nil && failErr != nil:
			if s.taskStatus != "COMPLETED" || s.orderStatus != "ACTIVE" || s.provStatus != "ACTIVATED" {
				t.Errorf("completion won but state is %+v", s)
			}
		case failErr == nil && completeErr != nil:
			if s.taskStatus != "CANCELLED" || s.orderStatus != "FAILED" {
				t.Errorf("failure won but state is %+v", s)
			}
		default:
			t.Errorf("complete=%v fail=%v: exactly one must win", completeErr, failErr)
		}
	}
}

func TestIntegrationBypassAndCancellation(t *testing.T) {
	e := setupManual(t)
	ctx := pgstore.WithActorID(context.Background(), "someone")
	c := newManualCase(t, e, provisioning.RouteManual)
	if err := e.provUC.ActivateProvisioning(ctx, c.tenant, c.provID, "X", "447700900000"); !errors.Is(err, manualtask.ErrManualFulfilmentRequired) {
		t.Errorf("generic provisioning activation: %v", err)
	}
	if err := e.ordUC.ActivateOrder(ctx, c.tenant, c.orderID); !errors.Is(err, manualtask.ErrManualFulfilmentRequired) {
		t.Errorf("generic order activation: %v", err)
	}
	if s := readState(t, e, c); s.taskStatus != "OPEN" || s.provStatus != "IN_PROGRESS" || s.orderStatus != "PROVISIONING" {
		t.Fatalf("bypass changed state: %+v", s)
	}
	if err := e.provUC.FailProvisioning(ctx, c.tenant, c.provID, "duplicate"); err != nil {
		t.Fatalf("fail provisioning: %v", err)
	}
	if s := readState(t, e, c); s.taskStatus != "CANCELLED" || s.provStatus != "FAILED" {
		t.Errorf("after provisioning failure: %+v", s)
	}

	// API records are unaffected: no task, generic activation works.
	api := newManualCase(t, e, provisioning.RouteAPI)
	if err := e.provUC.ActivateProvisioning(ctx, api.tenant, api.provID, "NEXUS-1", "447700900999"); err != nil {
		t.Fatalf("API activation: %v", err)
	}
	if err := e.ordUC.ActivateOrder(ctx, api.tenant, api.orderID); err != nil {
		t.Fatalf("API order activation: %v", err)
	}
	if s := readState(t, e, api); s.provRoute != "API" || s.provStatus != "ACTIVATED" || s.orderStatus != "ACTIVE" || s.orderUpdatedBy != "someone" {
		t.Errorf("API path: %+v", s)
	}
	var tasks int
	_ = e.pool.QueryRow(context.Background(), `SELECT count(*) FROM ordering.manual_fulfilment_tasks WHERE order_id=$1`, api.orderID).Scan(&tasks)
	if tasks != 0 {
		t.Errorf("API route created %d tasks", tasks)
	}
}

func TestIntegrationManualTaskTenantAndBrandIsolation(t *testing.T) {
	e := setupManual(t)
	c := newManualCase(t, e, provisioning.RouteManual)
	ctx := context.Background()
	for name, scope := range map[string]ucmanual.Scope{
		"other tenant": {TenantID: uuid()},
		"other brand":  {TenantID: c.tenant, BrandID: uuid()},
	} {
		if _, err := e.queue.Claim(ctx, scope, c.taskID, "intruder"); !errors.Is(err, ucmanual.ErrTaskNotFound) {
			t.Errorf("%s claim: %v", name, err)
		}
		list, err := e.queue.List(ctx, scope, "", "", 100, 0)
		if err != nil || len(list) != 0 {
			t.Errorf("%s list: %d %v", name, len(list), err)
		}
	}
	if got, err := e.tasks.GetByID(ctx, uuid(), c.taskID); err != nil || got != nil {
		t.Errorf("repository cross-tenant read: %+v %v", got, err)
	}
	// The database refuses a task whose tenant differs from its order's.
	_, err := e.pool.Exec(ctx, `INSERT INTO ordering.manual_fulfilment_tasks
		(tenant_id, brand_id, order_id, provisioning_id, supplier_code, task_type, status)
		VALUES ($1, $2, $3, $4, 'BT_OPS', 'MOBILE_ACTIVATION', 'CANCELLED')`, uuid(), c.brand, c.orderID, c.provID)
	if err == nil {
		t.Error("cross-tenant task insert accepted")
	}
	if list, _ := e.queue.List(ctx, c.scope(), "OPEN", "BT_OPS", 100, 0); len(list) != 1 {
		t.Errorf("own scope sees %d tasks, want 1", len(list))
	}
}

func TestIntegrationOptimisticLockOnGenericTransitions(t *testing.T) {
	e := setupManual(t)
	api := newManualCase(t, e, provisioning.RouteAPI)
	if err := e.provUC.ActivateProvisioning(context.Background(), api.tenant, api.provID, "R", "447700900999"); err != nil {
		t.Fatal(err)
	}
	const n = 6
	var wg sync.WaitGroup
	var mu sync.Mutex
	ok := 0
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := e.ordUC.ActivateOrder(context.Background(), api.tenant, api.orderID); err == nil {
				mu.Lock()
				ok++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if ok != 1 {
		t.Fatalf("%d concurrent activations succeeded, want 1", ok)
	}
	var activated int
	_ = e.pool.QueryRow(context.Background(), `SELECT count(*) FROM ordering.outbox WHERE aggregate_id=$1 AND payload_json->'payload'->>'event_type'='ordering.order.activated.v1'`, api.orderID).Scan(&activated)
	if activated != 1 {
		t.Errorf("order-activated events = %d, want 1", activated)
	}
}

// failOnceOutbox fails the first write of one event type, simulating a local
// failure late in the completion transaction, after the ledger has accepted
// the evidence.
type failOnceOutbox struct {
	outbox.OutboxRepository
	eventType string
	failed    bool
}

func (f *failOnceOutbox) Create(ctx context.Context, m *outbox.Outbox) error {
	if !f.failed && m.EventType == f.eventType {
		f.failed = true
		return errors.New("injected outbox failure")
	}
	return f.OutboxRepository.Create(ctx, m)
}

// A failure after the ledger accepted the evidence rolls back the real
// PostgreSQL transaction completely; the retry reuses the same event_id and the
// ledger's existing record, so one completion has exactly one evidence record.
func TestIntegrationEvidenceRetryAfterRollbackReusesTheRecord(t *testing.T) {
	e := setupManual(t)
	c := newManualCase(t, e, provisioning.RouteManual)
	ctx := context.Background()
	if _, err := e.queue.Claim(ctx, c.scope(), c.taskID, "staff-alice"); err != nil {
		t.Fatal(err)
	}
	pool := e.pool
	flaky := &failOnceOutbox{OutboxRepository: pgstore.NewOutboxRepository(pool), eventType: "ordering.order.activated.v1"}
	queue := ucmanual.New(ucmanual.Deps{
		Tasks: e.tasks, Orders: pgstore.NewOrderRepository(pool), Provisioning: pgstore.NewProvisioningRepository(pool),
		Outbox: flaky, Tx: pgstore.NewTxManager(pool), Evidence: e.ledger,
	})
	before := readState(t, e, c)

	if _, err := queue.Complete(ctx, c.scope(), c.taskID, "staff-alice", itCompletion); err == nil {
		t.Fatal("completion succeeded despite the injected failure")
	}
	after := readState(t, e, c)
	if after != before {
		t.Fatalf("rolled-back completion left changes: before %+v after %+v", before, after)
	}
	if e.ledger.calls != 1 || len(e.ledger.byEvent) != 1 {
		t.Fatalf("ledger calls=%d records=%d after the first attempt", e.ledger.calls, len(e.ledger.byEvent))
	}

	if _, err := queue.Complete(ctx, c.scope(), c.taskID, "staff-alice", itCompletion); err != nil {
		t.Fatalf("retry: %v", err)
	}
	s := readState(t, e, c)
	if s.taskStatus != "COMPLETED" || s.provStatus != "ACTIVATED" || s.orderStatus != "ACTIVE" {
		t.Fatalf("after retry: %+v", s)
	}
	if e.ledger.calls != 2 || len(e.ledger.byEvent) != 1 {
		t.Fatalf("ledger calls=%d distinct records=%d, want 2 calls and 1 record", e.ledger.calls, len(e.ledger.byEvent))
	}
	var eventID string
	_ = pool.QueryRow(ctx, `SELECT evidence_event_id FROM ordering.manual_fulfilment_tasks WHERE task_id=$1`, c.taskID).Scan(&eventID)
	if e.ledger.byEvent[eventID] != s.taskEvidence {
		t.Errorf("stored evidence %q is not the ledger's record for event %q", s.taskEvidence, eventID)
	}
}
