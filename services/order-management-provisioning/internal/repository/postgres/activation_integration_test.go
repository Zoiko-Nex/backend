//go:build integration

package postgres_test

// Database-backed tests for retail order activation (migration 000008), with
// the real order, provisioning and routing usecases and a fake provider
// gateway. Two synthetic tenants stand for Zoiko Mobile USA and DriverX
// Mobile; every id is generated per run.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	domain "zoikonex/order-management-provisioning/internal/domain/activation"
	pgstore "zoikonex/order-management-provisioning/internal/repository/postgres"
	ucactivation "zoikonex/order-management-provisioning/internal/usecase/activation"
	"zoikonex/order-management-provisioning/internal/usecase/fulfilmentgate"
	ucmanual "zoikonex/order-management-provisioning/internal/usecase/manualtask"
	ucorder "zoikonex/order-management-provisioning/internal/usecase/order"
	ucprov "zoikonex/order-management-provisioning/internal/usecase/provisioning"
)

type itGateway struct {
	mu     sync.Mutex
	down   bool           // refuse before dispatch, nothing claimed
	perKey map[string]int // ActivateSIM calls per key
	claims map[string]*ucactivation.ProviderStatus
	iccid  map[string]string
	sends  int
	calls  []string

	mismatch bool // issue #230: the gateway's mappings disagree with the catalogue
}

func (g *itGateway) Configured(string, string) bool { return true }

// ValidateActivationMapping (issue #230): the synthetic gateway mappings
// resolve to exactly the synthetic codes itCarrier vouches for, unless
// mismatch is set.
func (g *itGateway) ValidateActivationMapping(_ context.Context, _, _ string, req ucactivation.MappingCheck) (*ucactivation.MappingCheckResult, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.mismatch || req.ExpectedProviderPlan != itPlanCode || req.ExpectedProviderBillingCode != itBillingCode {
		return &ucactivation.MappingCheckResult{Result: ucactivation.MappingMismatch, MismatchedFields: []string{"plan"}}, nil
	}
	return &ucactivation.MappingCheckResult{Result: ucactivation.MappingMatch}, nil
}

// Synthetic verified carrier codes (issue #230); never real provider codes.
const (
	itPlanCode    = "SYN-IT-PLAN"
	itBillingCode = "SYN-IT-BILLING"
)

// itCarrier stands for Product Catalogue's verified-carrier-codes read: every
// product is VERIFIED with the synthetic codes.
type itCarrier struct{}

func (itCarrier) Configured(string, string) bool { return true }

func (itCarrier) VerifiedCarrierCodes(_ context.Context, _, brandID, productID string) (*ucactivation.VerifiedCarrierCodes, error) {
	return &ucactivation.VerifiedCarrierCodes{
		ProductID: productID, BrandID: brandID, Status: "ACTIVE", CarrierMappingState: "VERIFIED",
		CarrierCode: itPlanCode, BillingCode: itBillingCode, MappingFingerprint: itFingerprint,
		MappingVerifiedAt: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC),
	}, nil
}

const itFingerprint = "sha256:00000000000000000000000000000000000000000000000000000000000000a1"

func (g *itGateway) ActivateSIM(_ context.Context, tenantID, brandID string, req ucactivation.ActivationRequest) (*ucactivation.ActivationAccepted, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls = append(g.calls, tenantID+"|"+brandID)
	k := tenantID + "|" + brandID + "|" + req.IdempotencyKey
	if g.down {
		return nil, ucactivation.ErrGatewayUnavailable
	}
	g.perKey[k]++
	if c, ok := g.claims[k]; ok {
		return &ucactivation.ActivationAccepted{ProviderReference: c.ProviderTransactionID, Replayed: true}, nil
	}
	g.sends++
	g.claims[k] = &ucactivation.ProviderStatus{Status: domain.ProviderPending, ProviderTransactionID: fmt.Sprintf("ZNIT%018d", g.sends)}
	g.iccid[k] = req.ICCID
	return &ucactivation.ActivationAccepted{ProviderReference: g.claims[k].ProviderTransactionID}, nil
}

func (g *itGateway) ActivationStatus(_ context.Context, tenantID, brandID, key, iccid string) (*ucactivation.ProviderStatus, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls = append(g.calls, tenantID+"|"+brandID)
	k := tenantID + "|" + brandID + "|" + key
	c, ok := g.claims[k]
	if !ok {
		return &ucactivation.ProviderStatus{Status: domain.ProviderNotSent}, nil
	}
	out := *c
	if g.iccid[k] != iccid {
		out.MSISDN = ""
	}
	return &out, nil
}

func (g *itGateway) sendsFor(b itBrand) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	n := 0
	for k := range g.claims {
		if strings.HasPrefix(k, b.tenant+"|"+b.brand+"|") {
			n++
		}
	}
	return n
}

func (g *itGateway) set(a *domain.Activation, status, msisdn, code string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	c := g.claims[a.TenantID+"|"+a.BrandID+"|"+a.ProvisioningID]
	c.Status, c.MSISDN, c.ProviderResultCode = status, msisdn, code
	if status == domain.ProviderConfirmed {
		c.ConfirmedBy = "SUBSCRIBER_LOOKUP"
	}
}

type itBrand struct {
	name, tenant, brand, product string
}

type activationEnv struct {
	env
	repo domain.Repository
	uc   *ucactivation.Usecase
	gw   *itGateway
	deps ucactivation.Deps
}

// restart is a new process over the same database and provider gateway.
func (e activationEnv) restart() *ucactivation.Usecase { return ucactivation.New(e.deps) }

func setupActivation(t *testing.T) activationEnv {
	t.Helper()
	base := setup(t)
	pool := base.pool
	tx := pgstore.NewTxManager(pool)
	orders := pgstore.NewOrderRepository(pool)
	provs := pgstore.NewProvisioningRepository(pool)
	outbox := pgstore.NewOutboxRepository(pool)
	tasks := pgstore.NewManualTaskRepository(pool)
	routes := pgstore.NewFulfilmentRouteRepository(pool)
	store := ucmanual.Store{Tasks: tasks, Outbox: outbox}
	// Wired as cmd/server/main.go wires them.
	ord := ucorder.WithSellability(ucorder.NewOrderUsecaseWithManualTasks(store, orders, base.items, outbox, tx, allowCustomerAccountOwnership{}), allowSellable{})
	prov := ucprov.WithSellability(ucprov.NewProvisioningUsecaseWithManualFulfilment(store, provs, pgstore.NewSIMRepository(pool), outbox, tx, orders), allowSellable{})
	prov = ucprov.WithProductRouting(prov, ucprov.ProductRouting{Policies: routes, Items: base.items})
	ord = ucorder.WithFulfilmentGate(ord, &fulfilmentgate.Gate{
		Policies: routes, Items: base.items, Records: pgstore.NewProvisioningOrderLister(pool), Tasks: tasks,
	})
	recorder, ok := ucprov.AsAPIFulfilmentRecorder(prov)
	if !ok {
		t.Fatal("no recorder")
	}
	repo := pgstore.NewActivationRepository(pool)
	gw := &itGateway{claims: map[string]*ucactivation.ProviderStatus{}, iccid: map[string]string{}, perKey: map[string]int{}}
	deps := ucactivation.Deps{
		Repo: repo, Orders: ord, Provisioning: prov, Recorder: recorder, Routes: routes,
		Outbox: outbox, Tx: tx, Gateway: gw, Carrier: itCarrier{}, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	return activationEnv{env: base, repo: repo, uc: ucactivation.New(deps), gw: gw, deps: deps}
}

// newBrand enrols a synthetic brand with an API route carrying its own plan
// and billing references.
func (e activationEnv) newBrand(t *testing.T, name string) itBrand {
	t.Helper()
	b := itBrand{name: name, tenant: uuid(), brand: uuid(), product: uuid()}
	ctx := context.Background()
	if _, err := e.pool.Exec(ctx, `INSERT INTO ordering.fulfilment_routing_enrolments (tenant_id, brand_id) VALUES ($1, $2)`, b.tenant, b.brand); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `
		INSERT INTO ordering.product_fulfilment_routes
			(tenant_id, brand_id, product_id, fulfilment_route, supplier_code, plan_reference, billing_reference, created_by)
		VALUES ($1, $2, $3, 'API', 'MVNOC_NEXUS', $4, $5, 'it-test')`,
		b.tenant, b.brand, b.product, strings.ToLower(name)+"-plan", strings.ToLower(name)+"-billing"); err != nil {
		t.Fatal(err)
	}
	return b
}

// stock stages n ICCIDs for the brand and records them verified.
func (e activationEnv) stock(t *testing.T, b itBrand, n int, simType string) []string {
	t.Helper()
	ctx := context.Background()
	sims := make([]domain.InventorySIM, n)
	iccids := make([]string, n)
	for i := range sims {
		iccids[i] = "8901" + strings.ReplaceAll(uuid(), "-", "")[:15]
		iccids[i] = digitsOnly(iccids[i])
		for len(iccids[i]) < 19 {
			iccids[i] += "7"
		}
		sims[i] = domain.InventorySIM{ICCID: iccids[i], SIMType: simType}
	}
	res, err := e.uc.ImportSIMs(ctx, b.tenant, b.brand, "it-export-"+b.name, "US", sims)
	if err != nil || res.Added != n {
		t.Fatalf("import = %+v, %v", res, err)
	}
	vs := make([]domain.SIMVerification, n)
	for i, ic := range iccids {
		vs[i] = domain.SIMVerification{ICCID: ic, Result: domain.SIMVerified, Reference: "it-invocation-" + ic[len(ic)-4:]}
	}
	if v, err := e.uc.RecordVerifications(ctx, b.tenant, b.brand, vs); err != nil || v.Recorded != n {
		t.Fatalf("verify = %+v, %v", v, err)
	}
	return iccids
}

func digitsOnly(s string) string {
	var out strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			out.WriteRune(r)
		}
	}
	return out.String()
}

func (e activationEnv) request(b itBrand, ref string) ucactivation.SubmitRequest {
	return ucactivation.SubmitRequest{
		TenantID: b.tenant, BrandID: b.brand, ExternalOrderReference: ref,
		CustomerID: uuid(), AccountID: uuid(), CatalogVersionID: "it-catalog-1", ProductID: b.product,
		SIMType: "ESIM", PostalCode: "98101",
		Items:   []ucactivation.Item{{ProductID: b.product, Quantity: 1, AmountMinor: 3900}},
		Payment: ucactivation.Payment{Provider: "synthetic-psp", AuthorizationReference: "auth-" + uuid(), AmountMinor: 3900, Currency: "USD"},
	}
}

func (e activationEnv) statusOf(t *testing.T, q string, args ...any) string {
	t.Helper()
	var s string
	if err := e.pool.QueryRow(context.Background(), q, args...).Scan(&s); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return s
}

func TestIntegrationRetailActivationEndToEndForBothBrands(t *testing.T) {
	e := setupActivation(t)
	ctx := context.Background()
	for _, name := range []string{"ZoikoMobileUSA", "DriverXMobile"} {
		t.Run(name, func(t *testing.T) {
			b := e.newBrand(t, name)
			e.stock(t, b, 2, "ESIM")

			req := e.request(b, "it-"+name+"-1")
			a, created, err := e.uc.Submit(ctx, req)
			if err != nil || !created {
				t.Fatalf("submit: %v", err)
			}
			// The website retries the identical order: the same activation,
			// no second order, no second SIM, no second provider call.
			dup, created, err := e.uc.Submit(ctx, req)
			if err != nil || created || dup.ActivationID != a.ActivationID || dup.SIMID != a.SIMID {
				t.Fatalf("identical resubmission = %+v created=%v, %v", dup, created, err)
			}
			var orderCount int
			_ = e.pool.QueryRow(ctx, `SELECT COUNT(*) FROM ordering.orders WHERE tenant_id=$1`, b.tenant).Scan(&orderCount)
			if orderCount != 1 || e.gw.sendsFor(b) != 1 {
				t.Fatalf("%d orders, %d provider sends after a duplicate", orderCount, e.gw.sendsFor(b))
			}
			if a.Status != domain.StatusSubmitted || a.ICCID == "" {
				t.Fatalf("after submit = %s (iccid %q)", a.Status, a.ICCID)
			}
			if got := e.statusOf(t, `SELECT status FROM ordering.sim_records WHERE tenant_id=$1 AND sim_id=$2`, b.tenant, a.SIMID); got != "ASSIGNED" {
				t.Fatalf("SIM = %s", got)
			}
			if got := e.statusOf(t, `SELECT status FROM ordering.provisioning_records WHERE tenant_id=$1 AND provisioning_id=$2`, b.tenant, a.ProvisioningID); got != "IN_PROGRESS" {
				t.Fatalf("provisioning = %s", got)
			}
			// Not active on acceptance: the order cannot be activated yet.
			if got := e.statusOf(t, `SELECT status FROM ordering.orders WHERE tenant_id=$1 AND order_id=$2`, b.tenant, a.OrderID); got != "PROVISIONING" {
				t.Fatalf("order = %s", got)
			}

			// The same order again: the same activation, nothing new.
			again, created, err := e.uc.Submit(ctx, e.request(b, "it-"+name+"-1"))
			if err == nil {
				// the body differs (fresh customer ids), so it is a conflict
				t.Fatalf("a reused reference with a different body was accepted: %+v created=%v", again, created)
			}
			if !errors.Is(err, domain.ErrExternalReferenceConflict) {
				t.Fatalf("reused reference: %v", err)
			}

			e.gw.set(a, domain.ProviderConfirmed, "2065550199", "")
			if err := e.uc.Advance(ctx, b.tenant, a.ActivationID); err != nil {
				t.Fatalf("advance: %v", err)
			}
			cur, err := e.repo.Get(ctx, b.tenant, a.ActivationID)
			if err != nil || cur.Status != domain.StatusActive || cur.MSISDN != "2065550199" {
				t.Fatalf("activation = %+v, %v", cur, err)
			}
			var simStatus, msisdn string
			if err := e.pool.QueryRow(ctx, `SELECT status, msisdn FROM ordering.sim_records WHERE tenant_id=$1 AND sim_id=$2`,
				b.tenant, a.SIMID).Scan(&simStatus, &msisdn); err != nil || simStatus != "ACTIVATED" || msisdn != "2065550199" {
				t.Fatalf("SIM = %s %s, %v", simStatus, msisdn, err)
			}
			var provStatus, providerRef, network string
			if err := e.pool.QueryRow(ctx, `SELECT status, provider_ref, network_identity FROM ordering.provisioning_records WHERE tenant_id=$1 AND provisioning_id=$2`,
				b.tenant, a.ProvisioningID).Scan(&provStatus, &providerRef, &network); err != nil ||
				provStatus != "ACTIVATED" || providerRef == "" || network != "2065550199" {
				t.Fatalf("provisioning = %s %q %q, %v", provStatus, providerRef, network, err)
			}
			if got := e.statusOf(t, `SELECT status FROM ordering.orders WHERE tenant_id=$1 AND order_id=$2`, b.tenant, a.OrderID); got != "ACTIVE" {
				t.Fatalf("order = %s", got)
			}
			// Canonical events, committed with the state changes.
			rows, err := e.pool.Query(ctx, `SELECT event_type FROM ordering.outbox WHERE aggregate_id = ANY($1)`,
				[]string{a.ActivationID, a.SIMID, a.OrderID, a.ProvisioningID})
			if err != nil {
				t.Fatal(err)
			}
			var events []string
			for rows.Next() {
				var ev string
				_ = rows.Scan(&ev)
				events = append(events, ev)
			}
			rows.Close()
			sort.Strings(events)
			for _, want := range []string{domain.EventAccepted, domain.EventSubmitted, domain.EventActivated,
				"sim.record.assigned.v1", "sim.record.activated.v1", "ordering.order.activated.v1", "provisioning.record.activated.v1"} {
				found := false
				for _, ev := range events {
					found = found || ev == want
				}
				if !found {
					t.Errorf("event %s missing from %v", want, events)
				}
			}
			// Running the step again changes nothing.
			if err := e.uc.Advance(ctx, b.tenant, a.ActivationID); err != nil {
				t.Fatal(err)
			}
			if e.gw.sends != len(e.gw.claims) {
				t.Fatalf("%d sends for %d activations", e.gw.sends, len(e.gw.claims))
			}
		})
	}
}

func TestIntegrationRetailActivationReservationIsAtomicUnderConcurrency(t *testing.T) {
	e := setupActivation(t)
	ctx := context.Background()
	zm := e.newBrand(t, "ZoikoMobileUSA")
	dx := e.newBrand(t, "DriverXMobile")
	e.stock(t, zm, 3, "ESIM")
	e.stock(t, dx, 5, "ESIM") // another tenant's stock is never taken

	const orders = 8
	var wg sync.WaitGroup
	results := make([]error, orders)
	sims := make([]string, orders)
	for i := 0; i < orders; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			a, _, err := e.uc.Submit(ctx, e.request(zm, fmt.Sprintf("it-concurrent-%d-%s", i, zm.tenant[:8])))
			results[i] = err
			if a != nil {
				sims[i] = a.SIMID
			}
		}(i)
	}
	wg.Wait()
	taken := map[string]bool{}
	refused := 0
	for i, err := range results {
		switch {
		case errors.Is(err, domain.ErrNoSIMAvailable):
			refused++
		case err != nil:
			t.Fatalf("order %d: %v", i, err)
		default:
			if taken[sims[i]] {
				t.Fatalf("SIM %s reserved twice", sims[i])
			}
			taken[sims[i]] = true
		}
	}
	if len(taken) != 3 || refused != orders-3 {
		t.Fatalf("%d reserved, %d refused; want 3 and %d", len(taken), refused, orders-3)
	}
	// A refused order left nothing behind: its transaction rolled back.
	var orderCount, activationCount int
	_ = e.pool.QueryRow(ctx, `SELECT COUNT(*) FROM ordering.orders WHERE tenant_id=$1`, zm.tenant).Scan(&orderCount)
	_ = e.pool.QueryRow(ctx, `SELECT COUNT(*) FROM ordering.order_activations WHERE tenant_id=$1`, zm.tenant).Scan(&activationCount)
	if orderCount != 3 || activationCount != 3 {
		t.Fatalf("%d orders, %d activations; want 3 and 3", orderCount, activationCount)
	}
	var dxFree int
	_ = e.pool.QueryRow(ctx, `SELECT COUNT(*) FROM ordering.sim_records WHERE tenant_id=$1 AND status='INVENTORY'`, dx.tenant).Scan(&dxFree)
	if dxFree != 5 {
		t.Fatalf("DriverX stock touched: %d of 5 free", dxFree)
	}
}

func TestIntegrationRetailActivationRejectionReleasesSIMForReverification(t *testing.T) {
	e := setupActivation(t)
	ctx := context.Background()
	b := e.newBrand(t, "DriverXMobile")
	e.stock(t, b, 1, "ESIM")
	a, _, err := e.uc.Submit(ctx, e.request(b, "it-reject-1"))
	if err != nil {
		t.Fatal(err)
	}
	e.gw.set(a, domain.ProviderRejected, "", "107")
	if err := e.uc.Advance(ctx, b.tenant, a.ActivationID); err != nil {
		t.Fatal(err)
	}
	var simStatus, verification string
	var order, prov any
	if err := e.pool.QueryRow(ctx, `SELECT status, provider_verification, order_id, provisioning_id FROM ordering.sim_records WHERE tenant_id=$1 AND sim_id=$2`,
		b.tenant, a.SIMID).Scan(&simStatus, &verification, &order, &prov); err != nil {
		t.Fatal(err)
	}
	if simStatus != "INVENTORY" || verification != "UNVERIFIED" || order != nil || prov != nil {
		t.Fatalf("SIM after rejection = %s/%s order=%v prov=%v", simStatus, verification, order, prov)
	}
	if got := e.statusOf(t, `SELECT status FROM ordering.orders WHERE tenant_id=$1 AND order_id=$2`, b.tenant, a.OrderID); got != "FAILED" {
		t.Fatalf("order = %s", got)
	}
	if got := e.statusOf(t, `SELECT status FROM ordering.provisioning_records WHERE tenant_id=$1 AND provisioning_id=$2`, b.tenant, a.ProvisioningID); got != "FAILED" {
		t.Fatalf("provisioning = %s", got)
	}
	// Not reservable until re-verified.
	if _, _, err := e.uc.Submit(ctx, e.request(b, "it-reject-2")); !errors.Is(err, domain.ErrNoSIMAvailable) {
		t.Fatalf("an unverified SIM was offered again: %v", err)
	}
}

func TestIntegrationSIMImportIsIdempotentAndTenantScoped(t *testing.T) {
	e := setupActivation(t)
	ctx := context.Background()
	zm := e.newBrand(t, "ZoikoMobileUSA")
	dx := e.newBrand(t, "DriverXMobile")
	iccids := e.stock(t, zm, 2, "PHYSICAL")

	// Re-importing the same export adds nothing and changes nothing.
	again, err := e.uc.ImportSIMs(ctx, zm.tenant, zm.brand, "it-export-again", "US",
		[]domain.InventorySIM{{ICCID: iccids[0], SIMType: "PHYSICAL"}, {ICCID: iccids[1], SIMType: "PHYSICAL"}})
	if err != nil || again.Added != 0 || len(again.AlreadyHeld) != 2 {
		t.Fatalf("re-import = %+v, %v", again, err)
	}
	if got := e.statusOf(t, `SELECT provider_verification FROM ordering.sim_records WHERE tenant_id=$1 AND iccid=$2`, zm.tenant, iccids[0]); got != "VERIFIED" {
		t.Fatalf("re-import reset verification: %s", got)
	}
	// DriverX cannot take Zoiko Mobile USA's SIM into its stock.
	cross, err := e.uc.ImportSIMs(ctx, dx.tenant, dx.brand, "it-export-dx", "US",
		[]domain.InventorySIM{{ICCID: iccids[0], SIMType: "PHYSICAL"}})
	if err != nil || cross.Added != 0 || len(cross.OtherTenant) != 1 {
		t.Fatalf("cross-tenant import = %+v, %v", cross, err)
	}
	// Nor verify it.
	v, err := e.uc.RecordVerifications(ctx, dx.tenant, dx.brand,
		[]domain.SIMVerification{{ICCID: iccids[1], Result: domain.SIMRejected, Reference: "it"}})
	if err != nil || v.Recorded != 0 || len(v.NotFound) != 1 {
		t.Fatalf("cross-tenant verification = %+v, %v", v, err)
	}
	sum, err := e.uc.InventorySummary(ctx, zm.tenant, zm.brand)
	if err != nil || len(sum) != 1 || sum[0].Count != 2 || sum[0].Verification != "VERIFIED" {
		t.Fatalf("summary = %+v, %v", sum, err)
	}
	if sum, _ := e.uc.InventorySummary(ctx, dx.tenant, dx.brand); len(sum) != 0 {
		t.Fatalf("DriverX sees stock: %+v", sum)
	}
}

func TestIntegrationRetailActivationSchemaRules(t *testing.T) {
	e := setupActivation(t)
	ctx := context.Background()
	b := e.newBrand(t, "ZoikoMobileUSA")
	e.stock(t, b, 1, "ESIM")
	a, _, err := e.uc.Submit(ctx, e.request(b, "it-schema-1"))
	if err != nil {
		t.Fatal(err)
	}
	// ACTIVE needs its evidence.
	if _, err := e.pool.Exec(ctx, `UPDATE ordering.order_activations SET status='ACTIVE' WHERE tenant_id=$1 AND activation_id=$2`,
		b.tenant, a.ActivationID); err == nil {
		t.Fatal("ACTIVE accepted without confirmation evidence")
	}
	// The plan reference is part of the immutable route.
	if _, err := e.pool.Exec(ctx, `UPDATE ordering.product_fulfilment_routes SET plan_reference='other' WHERE tenant_id=$1 AND product_id=$2`,
		b.tenant, b.product); err == nil {
		t.Fatal("a route's plan reference was rewritten in place")
	}
	// The worker's claim takes a due activation and pushes its next check out.
	if _, err := e.pool.Exec(ctx, `UPDATE ordering.order_activations SET next_check_at = NOW() - interval '1 minute' WHERE tenant_id=$1 AND activation_id=$2`,
		b.tenant, a.ActivationID); err != nil {
		t.Fatal(err)
	}
	claimed, err := e.repo.ClaimDue(ctx, time.Now(), time.Minute, 1000)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, c := range claimed {
		found = found || c.ActivationID == a.ActivationID
	}
	if !found {
		t.Fatal("due activation not claimed")
	}
	again, _ := e.repo.ClaimDue(ctx, time.Now(), time.Minute, 1000)
	for _, c := range again {
		if c.ActivationID == a.ActivationID {
			t.Fatal("a claimed activation was claimed again within its lease")
		}
	}
}

// ─── review fixes (2026-12-18) ───────────────────────────────────────────────

func (e activationEnv) count(t *testing.T, q string, args ...any) int {
	t.Helper()
	var n int
	if err := e.pool.QueryRow(context.Background(), q, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return n
}

// One PSP authorisation pays for one activation, across tenants. The second
// order is refused and leaves nothing behind: no order, no SIM taken.
func TestIntegrationPaymentAuthorisationIsUsedOnceAcrossTenants(t *testing.T) {
	e := setupActivation(t)
	ctx := context.Background()
	zm, dx := e.newBrand(t, "ZoikoMobileUSA"), e.newBrand(t, "DriverXMobile")
	e.stock(t, zm, 1, "ESIM")
	e.stock(t, dx, 1, "ESIM")
	first := e.request(zm, "it-pay-1-"+zm.tenant[:8])
	if _, _, err := e.uc.Submit(ctx, first); err != nil {
		t.Fatal(err)
	}
	second := e.request(dx, "it-pay-2-"+dx.tenant[:8])
	second.Payment.AuthorizationReference = first.Payment.AuthorizationReference
	second.Payment.Provider = strings.ToUpper(first.Payment.Provider)
	if _, _, err := e.uc.Submit(ctx, second); !errors.Is(err, domain.ErrPaymentReferenceReused) {
		t.Fatalf("reused authorisation: %v", err)
	}
	if n := e.count(t, `SELECT COUNT(*) FROM ordering.orders WHERE tenant_id=$1`, dx.tenant); n != 0 {
		t.Fatalf("a refused order left %d orders", n)
	}
	if n := e.count(t, `SELECT COUNT(*) FROM ordering.sim_records WHERE tenant_id=$1 AND status='INVENTORY'`, dx.tenant); n != 1 {
		t.Fatalf("a refused order took the SIM (%d free)", n)
	}
}

// The website retries one order many times at once (double click, timeouts):
// one order, one SIM, one provider write.
func TestIntegrationConcurrentIdenticalSubmissionsAreOneActivation(t *testing.T) {
	e := setupActivation(t)
	ctx := context.Background()
	b := e.newBrand(t, "DriverXMobile")
	e.stock(t, b, 5, "ESIM")
	req := e.request(b, "it-dup-"+b.tenant[:8])
	var wg sync.WaitGroup
	ids := make([]string, 6)
	errs := make([]error, 6)
	for i := range ids {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			a, _, err := e.uc.Submit(ctx, req)
			errs[i] = err
			if a != nil {
				ids[i] = a.ActivationID
			}
		}(i)
	}
	wg.Wait()
	for i := range ids {
		if errs[i] != nil || ids[i] != ids[0] {
			t.Fatalf("submission %d = %s, %v (first %s)", i, ids[i], errs[i], ids[0])
		}
	}
	if n := e.count(t, `SELECT COUNT(*) FROM ordering.orders WHERE tenant_id=$1`, b.tenant); n != 1 {
		t.Fatalf("%d orders", n)
	}
	if n := e.count(t, `SELECT COUNT(*) FROM ordering.sim_records WHERE tenant_id=$1 AND status<>'INVENTORY'`, b.tenant); n != 1 {
		t.Fatalf("%d SIMs taken", n)
	}
	if n := e.gw.sendsFor(b); n != 1 {
		t.Fatalf("%d provider writes", n)
	}
}

// Activations accepted while the gateway was unreachable survive a restart,
// and two workers running at once send each exactly once.
func TestIntegrationWorkersAfterRestartSendEachActivationOnce(t *testing.T) {
	e := setupActivation(t)
	ctx := context.Background()
	b := e.newBrand(t, "ZoikoMobileUSA")
	e.stock(t, b, 6, "PHYSICAL")
	e.gw.mu.Lock()
	e.gw.down = true
	e.gw.mu.Unlock()
	var ids []string
	for i := 0; i < 6; i++ {
		req := e.request(b, fmt.Sprintf("it-worker-%d-%s", i, b.tenant[:8]))
		req.SIMType = "PHYSICAL"
		a, _, err := e.uc.Submit(ctx, req)
		if err != nil || a.Status != domain.StatusSIMReserved {
			t.Fatalf("submit %d = %+v, %v", i, a, err)
		}
		ids = append(ids, a.ActivationID)
	}
	// The process stops; the gateway comes back; two new workers start.
	e.gw.mu.Lock()
	e.gw.down = false
	e.gw.mu.Unlock()
	if _, err := e.pool.Exec(ctx, `UPDATE ordering.order_activations SET next_check_at = NOW() - interval '1 minute' WHERE tenant_id=$1`, b.tenant); err != nil {
		t.Fatal(err)
	}
	workers := []*ucactivation.Usecase{e.restart(), e.restart()}
	var wg sync.WaitGroup
	for _, w := range workers {
		wg.Add(1)
		go func(w *ucactivation.Usecase) {
			defer wg.Done()
			for i := 0; i < 5; i++ {
				_, _ = w.ProcessDue(ctx, 2)
			}
		}(w)
	}
	wg.Wait()
	e.gw.mu.Lock()
	defer e.gw.mu.Unlock()
	for k, n := range e.gw.perKey {
		if n != 1 {
			t.Errorf("activation %s sent %d times", k, n)
		}
	}
	if len(e.gw.perKey) != len(ids) {
		t.Fatalf("%d of %d activations sent", len(e.gw.perKey), len(ids))
	}
	if n := e.count(t, `SELECT COUNT(*) FROM ordering.order_activations WHERE tenant_id=$1 AND status='SUBMITTED'`, b.tenant); n != len(ids) {
		t.Fatalf("%d of %d submitted", n, len(ids))
	}
}

// A SIM still tied to a customer, subscriber or number is not stock, even in
// INVENTORY and verified: an order never takes it over.
func TestIntegrationAnAssociatedSIMIsNeverReserved(t *testing.T) {
	e := setupActivation(t)
	ctx := context.Background()
	b := e.newBrand(t, "ZoikoMobileUSA")
	iccids := e.stock(t, b, 3, "ESIM")
	subscriber, customer := uuid(), uuid()
	for i, set := range []string{
		`assigned_subscriber_id = '` + subscriber + `'`,
		`assigned_customer_id = '` + customer + `'`,
		`msisdn = '2065550177'`,
	} {
		if _, err := e.pool.Exec(ctx, `UPDATE ordering.sim_records SET `+set+` WHERE tenant_id=$1 AND iccid=$2`, b.tenant, iccids[i]); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := e.uc.Submit(ctx, e.request(b, "it-assoc-"+b.tenant[:8])); !errors.Is(err, domain.ErrNoSIMAvailable) {
		t.Fatalf("an associated SIM was offered: %v", err)
	}
	var sub string
	if err := e.pool.QueryRow(ctx, `SELECT assigned_subscriber_id::text FROM ordering.sim_records WHERE tenant_id=$1 AND iccid=$2`,
		b.tenant, iccids[0]).Scan(&sub); err != nil || sub != subscriber {
		t.Fatalf("subscriber association = %q, %v", sub, err)
	}
}

// Two tenants import the same ICCID at the same moment: exactly one holds it.
func TestIntegrationConcurrentCrossTenantImportHasOneHolder(t *testing.T) {
	e := setupActivation(t)
	ctx := context.Background()
	zm, dx := e.newBrand(t, "ZoikoMobileUSA"), e.newBrand(t, "DriverXMobile")
	for round := 0; round < 5; round++ {
		// A UUID can hold fewer than 15 decimal digits: pad before cutting.
		iccid := (digitsOnly("8901"+strings.ReplaceAll(uuid(), "-", "")) + strings.Repeat("3", 19))[:19]
		var wg sync.WaitGroup
		for _, b := range []itBrand{zm, dx} {
			wg.Add(1)
			go func(b itBrand) {
				defer wg.Done()
				_, _ = e.uc.ImportSIMs(ctx, b.tenant, b.brand, "it-race", "US", []domain.InventorySIM{{ICCID: iccid, SIMType: "ESIM"}})
			}(b)
		}
		wg.Wait()
		if n := e.count(t, `SELECT COUNT(*) FROM ordering.sim_records WHERE iccid=$1`, iccid); n != 1 {
			t.Fatalf("round %d: ICCID held by %d tenants", round, n)
		}
	}
}
