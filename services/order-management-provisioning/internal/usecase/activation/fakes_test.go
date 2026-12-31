package activation

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	domain "zoikonex/order-management-provisioning/internal/domain/activation"
	"zoikonex/order-management-provisioning/internal/domain/fulfilmentroute"
	"zoikonex/order-management-provisioning/internal/domain/order"
	"zoikonex/order-management-provisioning/internal/domain/orderitem"
	"zoikonex/order-management-provisioning/internal/domain/outbox"
	"zoikonex/order-management-provisioning/internal/domain/provisioning"
	provUC "zoikonex/order-management-provisioning/internal/usecase/provisioning"
)

// In-memory collaborators. The gateway fake behaves as the Integration
// Ecosystem does: one claim per idempotency key, a replay sends nothing, and
// the status read reports what the claim and the provider evidence say.

// ─── repository ──────────────────────────────────────────────────────────────

type fakeSIM struct {
	id, tenant, brand, iccid, simType, status, verification, msisdn, orderID, provID string
}

type fakeRepo struct {
	mu          sync.Mutex
	activations map[string]*domain.Activation
	sims        []*fakeSIM
	creates     int
}

func newFakeRepo() *fakeRepo { return &fakeRepo{activations: map[string]*domain.Activation{}} }

func (r *fakeRepo) addSIM(tenant, brand, iccid, simType, verification string) {
	r.sims = append(r.sims, &fakeSIM{id: fmt.Sprintf("sim-%d", len(r.sims)+1), tenant: tenant, brand: brand,
		iccid: iccid, simType: simType, status: "INVENTORY", verification: verification})
}

func (r *fakeRepo) sim(id string) *fakeSIM {
	for _, s := range r.sims {
		if s.id == id {
			return s
		}
	}
	return nil
}

func clone(a *domain.Activation) *domain.Activation {
	c := *a
	return &c
}

func (r *fakeRepo) withICCID(a *domain.Activation) *domain.Activation {
	c := clone(a)
	if s := r.sim(a.SIMID); s != nil {
		c.ICCID = s.iccid
	}
	return c
}

func (r *fakeRepo) Create(_ context.Context, a *domain.Activation) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, x := range r.activations {
		if x.TenantID == a.TenantID && x.BrandID == a.BrandID && x.ExternalOrderReference == a.ExternalOrderReference {
			return errors.New("duplicate external reference")
		}
		// As the database's unique index: one authorisation, one activation,
		// across every tenant.
		if strings.EqualFold(x.PaymentProvider, a.PaymentProvider) && x.PaymentAuthorizationRef == a.PaymentAuthorizationRef {
			return domain.ErrPaymentReferenceReused
		}
	}
	a.Version = 1
	a.CreatedAt, a.UpdatedAt = time.Now(), time.Now()
	r.activations[a.ActivationID] = clone(a)
	r.creates++
	return nil
}

func (r *fakeRepo) Get(_ context.Context, tenantID, id string) (*domain.Activation, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	a, ok := r.activations[id]
	if !ok || a.TenantID != tenantID {
		return nil, nil
	}
	return r.withICCID(a), nil
}

func (r *fakeRepo) GetByExternalReference(_ context.Context, tenantID, brandID, ref string) (*domain.Activation, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, a := range r.activations {
		if a.TenantID == tenantID && a.BrandID == brandID && a.ExternalOrderReference == ref {
			return r.withICCID(a), nil
		}
	}
	return nil, nil
}

func (r *fakeRepo) GetForUpdate(ctx context.Context, tenantID, id string) (*domain.Activation, error) {
	return r.Get(ctx, tenantID, id)
}

func (r *fakeRepo) Update(_ context.Context, a *domain.Activation) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	cur, ok := r.activations[a.ActivationID]
	if !ok || cur.TenantID != a.TenantID || cur.Version != a.Version {
		return domain.ErrVersionConflict
	}
	a.Version++
	a.UpdatedAt = time.Now()
	r.activations[a.ActivationID] = clone(a)
	return nil
}

func (r *fakeRepo) ClaimDue(_ context.Context, now time.Time, lease time.Duration, limit int) ([]*domain.Activation, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*domain.Activation
	for _, a := range r.activations {
		if a.Terminal() || a.NextCheckAt.After(now) || len(out) >= limit {
			continue
		}
		a.NextCheckAt = now.Add(lease)
		out = append(out, r.withICCID(a))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ActivationID < out[j].ActivationID })
	return out, nil
}

func (r *fakeRepo) ReserveSIM(_ context.Context, res domain.SIMReservation) (*domain.ReservedSIM, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, s := range r.sims {
		if s.tenant == res.TenantID && s.brand == res.BrandID && s.simType == res.SIMType &&
			s.status == "INVENTORY" && s.verification == domain.SIMVerified && (res.ICCID == "" || s.iccid == res.ICCID) {
			s.status, s.orderID, s.provID = "ASSIGNED", res.OrderID, res.ProvisioningID
			return &domain.ReservedSIM{SIMID: s.id, ICCID: s.iccid}, nil
		}
	}
	if res.ICCID != "" {
		return nil, domain.ErrSIMNotAvailable
	}
	return nil, domain.ErrNoSIMAvailable
}

func (r *fakeRepo) ActivateSIM(_ context.Context, tenantID, simID, msisdn, _, _ string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.sim(simID)
	if s == nil || s.tenant != tenantID || s.status != "ASSIGNED" {
		return errors.New("activate SIM: the SIM is not reserved")
	}
	s.status, s.msisdn = "ACTIVATED", msisdn
	return nil
}

func (r *fakeRepo) ReleaseSIM(_ context.Context, tenantID, simID string, keepVerified bool, _ string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.sim(simID)
	if s == nil || s.tenant != tenantID || s.status != "ASSIGNED" {
		return errors.New("release SIM: the SIM is not reserved")
	}
	s.status, s.orderID, s.provID = "INVENTORY", "", ""
	if !keepVerified {
		s.verification = domain.SIMUnverified
	}
	return nil
}

func (r *fakeRepo) ImportSIMs(context.Context, string, string, string, string, string, []domain.InventorySIM) (domain.ImportOutcome, error) {
	return domain.ImportOutcome{}, nil
}

func (r *fakeRepo) HeldElsewhere(context.Context, string, string, []string) ([]string, []string, error) {
	return nil, nil, nil
}
func (r *fakeRepo) VerifySIM(context.Context, string, string, domain.SIMVerification, string) (bool, error) {
	return false, nil
}
func (r *fakeRepo) Figures(context.Context, string, string, time.Time, time.Time) (*domain.Figures, error) {
	return nil, nil
}
func (r *fakeRepo) InventorySummary(context.Context, string, string) ([]domain.InventorySummary, error) {
	return nil, nil
}

// ─── orders and provisioning ─────────────────────────────────────────────────

type fakeOrders struct {
	mu     sync.Mutex
	status map[string]string
	items  map[string]int
	failOn string // fail CreateOrder with this error message when set
}

func newFakeOrders() *fakeOrders {
	return &fakeOrders{status: map[string]string{}, items: map[string]int{}}
}

func (o *fakeOrders) move(id, from, to string) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.status[id] != from {
		return fmt.Errorf("order %s is %s, not %s", id, o.status[id], from)
	}
	o.status[id] = to
	return nil
}

func (o *fakeOrders) CreateOrder(_ context.Context, id, tenantID, _, _, _, _, _, _, _, _, _, _, _, _ string) (*order.Order, error) {
	if o.failOn != "" {
		return nil, errors.New(o.failOn)
	}
	o.mu.Lock()
	o.status[id] = order.StatusPending
	o.mu.Unlock()
	return &order.Order{OrderID: id, TenantID: tenantID}, nil
}
func (o *fakeOrders) AddOrderItem(_ context.Context, _, itemID, orderID, _, _, _, _, _, _ string, _ int, _ int64) (*orderitem.OrderItem, error) {
	o.mu.Lock()
	o.items[orderID]++
	o.mu.Unlock()
	return &orderitem.OrderItem{}, nil
}
func (o *fakeOrders) ValidateOrder(_ context.Context, _, id string) error {
	return o.move(id, order.StatusPending, order.StatusValidating)
}
func (o *fakeOrders) ConfirmOrder(_ context.Context, _, id string) error {
	return o.move(id, order.StatusValidating, order.StatusConfirmed)
}
func (o *fakeOrders) StartProvisioning(_ context.Context, _, id string) error {
	return o.move(id, order.StatusConfirmed, order.StatusProvisioning)
}
func (o *fakeOrders) ActivateOrder(_ context.Context, _, id string) error {
	return o.move(id, order.StatusProvisioning, order.StatusActive)
}
func (o *fakeOrders) FailOrder(_ context.Context, _, id, _ string) error {
	return o.move(id, order.StatusProvisioning, order.StatusFailed)
}

type fakeProvisioning struct {
	mu        sync.Mutex
	status    map[string]string
	ref       map[string]string
	network   map[string]string
	completed int
}

func newFakeProvisioning() *fakeProvisioning {
	return &fakeProvisioning{status: map[string]string{}, ref: map[string]string{}, network: map[string]string{}}
}

func (p *fakeProvisioning) CreateProvisioningRecord(_ context.Context, id, orderID, tenantID, brandID, _, _, _, productID, _, _, _, _, _ string) (*provisioning.ProvisioningRecord, error) {
	p.mu.Lock()
	p.status[id] = provisioning.StatusPending
	p.mu.Unlock()
	return &provisioning.ProvisioningRecord{ProvisioningID: id, OrderID: orderID, TenantID: tenantID, BrandID: brandID, ProductID: productID}, nil
}

func (p *fakeProvisioning) FailProvisioning(_ context.Context, _, id, _ string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if s := p.status[id]; s != provisioning.StatusPending && s != provisioning.StatusInProgress {
		return fmt.Errorf("cannot fail a %s record", s)
	}
	p.status[id] = provisioning.StatusFailed
	return nil
}

func (p *fakeProvisioning) RecordAPIFulfilment(_ context.Context, _, id string, res provUC.APIFulfilmentResult) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.status[id] == provisioning.StatusPending {
		p.status[id] = provisioning.StatusInProgress
		if res.SupplierReference != "" {
			p.ref[id] = res.SupplierReference
		}
	}
	if res.Outcome == provUC.APIOutcomeCompleted && p.status[id] == provisioning.StatusInProgress {
		if res.SupplierReference == "" {
			return provUC.ErrAPIFulfilmentFailed
		}
		p.status[id], p.ref[id], p.network[id] = provisioning.StatusActivated, res.SupplierReference, res.NetworkIdentity
		p.completed++
	}
	return nil
}

// ─── routes, outbox, transactions ────────────────────────────────────────────

type fakeRoutes struct {
	enrolled map[string]bool
	policies map[string]*fulfilmentroute.Policy
}

func (f *fakeRoutes) IsEnrolled(_ context.Context, tenantID, brandID string) (bool, error) {
	return f.enrolled[tenantID+"|"+brandID], nil
}
func (f *fakeRoutes) GetActive(_ context.Context, tenantID, brandID, productID string) (*fulfilmentroute.Policy, error) {
	return f.policies[tenantID+"|"+brandID+"|"+productID], nil
}

type fakeOutbox struct {
	mu     sync.Mutex
	events []string
}

func (o *fakeOutbox) Create(_ context.Context, m *outbox.Outbox) error {
	o.mu.Lock()
	o.events = append(o.events, m.EventType)
	o.mu.Unlock()
	return nil
}

func (o *fakeOutbox) count(name string) int {
	o.mu.Lock()
	defer o.mu.Unlock()
	n := 0
	for _, e := range o.events {
		if e == name {
			n++
		}
	}
	return n
}

type fakeTx struct{}

func (fakeTx) WithinTransaction(ctx context.Context, fn func(context.Context) error) error {
	return fn(ctx)
}

// ─── the provider gateway ────────────────────────────────────────────────────

type gwClaim struct {
	tenant, brand, iccid string
	status               string // what the status read reports
	msisdn, txn, code    string
	confirmedBy          string
}

type fakeGateway struct {
	mu         sync.Mutex
	configured map[string]bool
	claims     map[string]*gwClaim // tenant|brand|key
	sends      int                 // requests that reached the provider
	activates  int                 // ActivateSIM calls, replays included
	calls      []string            // tenant|brand of every call

	// Behaviours for the next ActivateSIM.
	refuseInvalid bool  // refuse before dispatch with INVALID_REQUEST (no claim)
	refuseDown    bool  // refuse before dispatch, unavailable (no claim)
	loseAnswer    bool  // reach the provider, then fail as a lost answer
	statusErr     error // fail status reads

	// Issue #230. resolved: tenant|brand|plan|billing -> the provider codes
	// the gateway's mappings resolve (plan, billing). billingNotSpecific marks
	// a Transatel-like brand. validates counts mapping validations; lastSent is
	// the last ActivateSIM request.
	resolved           map[string][2]string
	billingNotSpecific map[string]bool
	validateErr        error
	validateResult     string // overrides the computed result when set
	validates          int
	lastSent           *ActivationRequest
}

func rk(tenant, brand, plan, billing string) string {
	return tenant + "|" + brand + "|" + plan + "|" + billing
}

// compare is the fake gateway's issue #230 comparison, the same rule as the
// real one: plan first, then billing unless it is not product-specific.
func (g *fakeGateway) compare(tenantID, brandID, plan, billing, expPlan, expBilling string) string {
	codes, ok := g.resolved[rk(tenantID, brandID, plan, billing)]
	if !ok {
		return MappingUnmapped
	}
	if g.billingNotSpecific[tenantID+"|"+brandID] {
		return MappingBillingUnverifiable
	}
	if codes[0] != expPlan || codes[1] != expBilling {
		return MappingMismatch
	}
	return MappingMatch
}

func (g *fakeGateway) ValidateActivationMapping(_ context.Context, tenantID, brandID string, req MappingCheck) (*MappingCheckResult, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.validates++
	if g.validateErr != nil {
		return nil, g.validateErr
	}
	if g.validateResult != "" {
		return &MappingCheckResult{Result: g.validateResult}, nil
	}
	return &MappingCheckResult{Result: g.compare(tenantID, brandID, req.PlanReference, req.BillingReference,
		req.ExpectedProviderPlan, req.ExpectedProviderBillingCode)}, nil
}

func newFakeGateway() *fakeGateway {
	return &fakeGateway{configured: map[string]bool{}, claims: map[string]*gwClaim{},
		resolved: map[string][2]string{}, billingNotSpecific: map[string]bool{}}
}

// ─── Product Catalogue's verified carrier codes (issue #230) ─────────────────

type fakeCarrier struct {
	mu         sync.Mutex
	configured map[string]bool                  // tenant|brand
	codes      map[string]*VerifiedCarrierCodes // tenant|brand|product
	err        error
	calls      int
}

func newFakeCarrier() *fakeCarrier {
	return &fakeCarrier{configured: map[string]bool{}, codes: map[string]*VerifiedCarrierCodes{}}
}

func (c *fakeCarrier) Configured(tenantID, brandID string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.configured[tenantID+"|"+brandID]
}

func (c *fakeCarrier) VerifiedCarrierCodes(_ context.Context, tenantID, brandID, productID string) (*VerifiedCarrierCodes, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls++
	if c.err != nil {
		return nil, c.err
	}
	v, ok := c.codes[tenantID+"|"+brandID+"|"+productID]
	if !ok {
		return nil, domain.ErrCarrierCodesNotVerified
	}
	cp := *v
	return &cp, nil
}

// syntheticFingerprint is a well-formed, synthetic mapping fingerprint.
func syntheticFingerprint(seed string) string {
	sum := sha256.Sum256([]byte(seed))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func gk(tenant, brand, key string) string { return tenant + "|" + brand + "|" + key }

func (g *fakeGateway) Configured(tenantID, brandID string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.configured[tenantID+"|"+brandID]
}

func (g *fakeGateway) ActivateSIM(_ context.Context, tenantID, brandID string, req ActivationRequest) (*ActivationAccepted, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls = append(g.calls, tenantID+"|"+brandID)
	g.activates++
	k := gk(tenantID, brandID, req.IdempotencyKey)
	if c, ok := g.claims[k]; ok {
		return &ActivationAccepted{ProviderReference: c.txn, Replayed: true}, nil
	}
	sent := req
	g.lastSent = &sent
	// The gateway's own dispatch-time comparison (issue #230): refused before
	// dispatch, nothing claimed.
	if req.ExpectedProviderPlan != "" || req.ExpectedProviderBillingCode != "" {
		switch g.compare(tenantID, brandID, req.PlanReference, req.BillingReference, req.ExpectedProviderPlan, req.ExpectedProviderBillingCode) {
		case MappingMatch:
		case MappingBillingUnverifiable:
			return nil, &GatewayError{HTTPStatus: 400, Code: GatewayInvalidRequest, Reason: GatewayReasonBillingCodeUnverifiable,
				Message: "the provider's billing value is not product-specific"}
		default:
			return nil, &GatewayError{HTTPStatus: 400, Code: GatewayInvalidRequest, Reason: GatewayReasonProviderCodeMismatch,
				Message: "provider code mapping mismatch (plan): nothing was sent"}
		}
	}
	switch {
	case g.refuseInvalid:
		return nil, &GatewayError{HTTPStatus: 400, Code: GatewayInvalidRequest, Message: `no registered plan mapping for product "x"`}
	case g.refuseDown:
		return nil, ErrGatewayUnavailable
	}
	g.sends++
	txn := fmt.Sprintf("ZN%020d", g.sends)
	g.claims[k] = &gwClaim{tenant: tenantID, brand: brandID, iccid: req.ICCID, status: domain.ProviderPending, txn: txn}
	if g.loseAnswer {
		g.loseAnswer = false
		g.claims[k].status = domain.ProviderOutcomeUnknown
		return nil, fmt.Errorf("%w: context deadline exceeded", ErrGatewayUnavailable)
	}
	return &ActivationAccepted{ProviderReference: txn}, nil
}

func (g *fakeGateway) ActivationStatus(_ context.Context, tenantID, brandID, key, iccid string) (*ProviderStatus, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls = append(g.calls, tenantID+"|"+brandID)
	if g.statusErr != nil {
		return nil, g.statusErr
	}
	c, ok := g.claims[gk(tenantID, brandID, key)]
	if !ok {
		return &ProviderStatus{Status: domain.ProviderNotSent}, nil
	}
	st := &ProviderStatus{Status: c.status, ProviderTransactionID: c.txn, ProviderResultCode: c.code}
	if c.status == domain.ProviderConfirmed && strings.EqualFold(c.iccid, iccid) {
		st.MSISDN, st.ConfirmedBy = c.msisdn, c.confirmedBy
	}
	return st, nil
}

// provider sets what the provider has done with the activation sent under key.
func (g *fakeGateway) provider(tenant, brand, key, status, msisdn, code string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	c := g.claims[gk(tenant, brand, key)]
	c.status, c.msisdn, c.code = status, msisdn, code
	if status == domain.ProviderConfirmed {
		c.confirmedBy = "SUBSCRIBER_LOOKUP"
	}
}

// ─── harness ─────────────────────────────────────────────────────────────────

type brand struct {
	name, tenant, brand, product, plan, billing string
}

// The two brands, by their dev-seed tenant and brand ids
// (services/integration-ecosystem/seed/seed.sql, identity-tenancy seed).
var brands = []brand{
	{name: "ZoikoMobileUSA", tenant: "a1000000-0000-4000-8000-000000000001", brand: "b2000000-0000-4000-8000-000000000001",
		product: "d1000000-0000-4000-8000-000000000001", plan: "zm-unlimited", billing: "zm-retail"},
	{name: "DriverXMobile", tenant: "a1000000-0000-4000-8000-000000000002", brand: "b2000000-0000-4000-8000-000000000002",
		product: "d1000000-0000-4000-8000-000000000002", plan: "dx-unlimited", billing: "dx-retail"},
}

type harness struct {
	uc      *Usecase
	repo    *fakeRepo
	orders  *fakeOrders
	prov    *fakeProvisioning
	gw      *fakeGateway
	out     *fakeOutbox
	routes  *fakeRoutes
	carrier *fakeCarrier
	now     time.Time
}

func newHarness() *harness {
	h := &harness{repo: newFakeRepo(), orders: newFakeOrders(), prov: newFakeProvisioning(), gw: newFakeGateway(), carrier: newFakeCarrier(),
		out: &fakeOutbox{}, routes: &fakeRoutes{enrolled: map[string]bool{}, policies: map[string]*fulfilmentroute.Policy{}},
		now: time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)}
	for i, b := range brands {
		h.routes.enrolled[b.tenant+"|"+b.brand] = true
		h.routes.policies[b.tenant+"|"+b.brand+"|"+b.product] = &fulfilmentroute.Policy{
			PolicyID: fmt.Sprintf("pol-%d", i), TenantID: b.tenant, BrandID: b.brand, ProductID: b.product,
			FulfilmentRoute: provisioning.RouteAPI, Status: fulfilmentroute.StatusActive,
			PlanReference: b.plan, BillingReference: b.billing,
		}
		h.gw.configured[b.tenant+"|"+b.brand] = true
		// Issue #230: each brand's product is VERIFIED in the catalogue with
		// synthetic codes its gateway mappings resolve to.
		h.carrier.configured[b.tenant+"|"+b.brand] = true
		h.carrier.codes[b.tenant+"|"+b.brand+"|"+b.product] = &VerifiedCarrierCodes{
			ProductID: b.product, BrandID: b.brand, Status: "ACTIVE", CarrierMappingState: "VERIFIED",
			CarrierCode: "SYN-PLAN-" + b.plan, BillingCode: "SYN-BILL-" + b.billing,
			MappingFingerprint: syntheticFingerprint(b.product), MappingVerifiedAt: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC),
		}
		h.gw.resolved[rk(b.tenant, b.brand, b.plan, b.billing)] = [2]string{"SYN-PLAN-" + b.plan, "SYN-BILL-" + b.billing}
	}
	ids := 0
	h.uc = New(Deps{
		Repo: h.repo, Orders: h.orders, Provisioning: h.prov, Recorder: h.prov, Routes: h.routes,
		Outbox: h.out, Tx: fakeTx{}, Gateway: h.gw, Carrier: h.carrier, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Config: DefaultConfig(), Now: func() time.Time { return h.now },
		NewID: func() string { ids++; return fmt.Sprintf("00000000-0000-4000-8000-%012d", ids) },
	})
	return h
}

func (h *harness) stock(b brand, n int, simType string) {
	for i := 0; i < n; i++ {
		h.repo.addSIM(b.tenant, b.brand, fmt.Sprintf("89012600000%s%04d", b.tenant[len(b.tenant)-1:], len(h.repo.sims)+1), simType, domain.SIMVerified)
	}
}

func request(b brand, ref string) SubmitRequest {
	return SubmitRequest{
		TenantID: b.tenant, BrandID: b.brand, ExternalOrderReference: ref,
		CustomerID: "c0000000-0000-4000-8000-000000000001", AccountID: "ac000000-0000-4000-8000-000000000001",
		CatalogVersionID: "cat-2026-12", ProductID: b.product, SIMType: "ESIM", PostalCode: "98101",
		Items:   []Item{{ProductID: b.product, Quantity: 1, AmountMinor: 4500}},
		Payment: Payment{Provider: "stripe", AuthorizationReference: "pi_test_" + ref, AmountMinor: 4500, Currency: "USD"},
	}
}

// tick advances the clock and runs the worker once.
func (h *harness) tick(d time.Duration) {
	h.now = h.now.Add(d)
	_, _ = h.uc.ProcessDue(context.Background(), 100)
}
