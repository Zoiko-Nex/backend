package taxdecision

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	exemptionDomain "zoikonex/tax-jurisdiction/internal/domain/exemption"
	jurisdictionDomain "zoikonex/tax-jurisdiction/internal/domain/jurisdiction"
	"zoikonex/tax-jurisdiction/internal/domain/outbox"
	domain "zoikonex/tax-jurisdiction/internal/domain/taxdecision"
)

// ─── Fakes ──────────────────────────────────────────────────────────────────

type fakeDecisionRepo struct {
	mu       sync.Mutex
	byID     map[string]*domain.TaxDecision
	byAgg    map[string][]domain.TaxDecision
	createErr error
}

func newFakeDecisionRepo() *fakeDecisionRepo {
	return &fakeDecisionRepo{byID: map[string]*domain.TaxDecision{}, byAgg: map[string][]domain.TaxDecision{}}
}

func (f *fakeDecisionRepo) Create(ctx context.Context, d *domain.TaxDecision) error {
	if f.createErr != nil {
		return f.createErr
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := *d
	f.byID[d.ID] = &cp
	key := d.AggregateType + "|" + d.AggregateID
	f.byAgg[key] = append(f.byAgg[key], cp)
	return nil
}

func (f *fakeDecisionRepo) GetByID(ctx context.Context, tenantID, id string) (*domain.TaxDecision, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	d, ok := f.byID[id]
	if !ok || d.TenantID != tenantID {
		return nil, nil
	}
	cp := *d
	return &cp, nil
}

func (f *fakeDecisionRepo) ListByAggregate(ctx context.Context, tenantID, aggregateType, aggregateID string) ([]domain.TaxDecision, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := aggregateType + "|" + aggregateID
	var out []domain.TaxDecision
	for _, d := range f.byAgg[key] {
		if d.TenantID == tenantID {
			out = append(out, d)
		}
	}
	return out, nil
}

func (f *fakeDecisionRepo) ListByTenant(ctx context.Context, tenantID, jurisdictionCode string, limit int, cursor string) ([]domain.TaxDecision, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []domain.TaxDecision
	for _, d := range f.byID {
		if d.TenantID != tenantID {
			continue
		}
		if jurisdictionCode != "" && d.JurisdictionCode != jurisdictionCode {
			continue
		}
		out = append(out, *d)
	}
	return out, "", nil
}

func (f *fakeDecisionRepo) CountByJurisdiction(ctx context.Context, tenantID string) (map[string]int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	counts := map[string]int{}
	for _, d := range f.byID {
		if d.TenantID == tenantID {
			counts[d.JurisdictionCode]++
		}
	}
	return counts, nil
}

func (f *fakeDecisionRepo) CountFallbacks(ctx context.Context, tenantID string) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, d := range f.byID {
		if d.TenantID == tenantID && d.IsFallback {
			n++
		}
	}
	return n, nil
}

type fakePolicyRepo struct {
	mu   sync.Mutex
	byJurisdiction map[string]*jurisdictionDomain.JurisdictionPolicy
}

func newFakePolicyRepo() *fakePolicyRepo {
	return &fakePolicyRepo{byJurisdiction: map[string]*jurisdictionDomain.JurisdictionPolicy{}}
}

func (f *fakePolicyRepo) Create(ctx context.Context, p *jurisdictionDomain.JurisdictionPolicy) error {
	return nil
}
func (f *fakePolicyRepo) GetByID(ctx context.Context, tenantID, id string) (*jurisdictionDomain.JurisdictionPolicy, error) {
	return nil, nil
}
func (f *fakePolicyRepo) Update(ctx context.Context, p *jurisdictionDomain.JurisdictionPolicy) error {
	return nil
}
func (f *fakePolicyRepo) GetActiveByJurisdiction(ctx context.Context, tenantID, jurisdictionCode string) (*jurisdictionDomain.JurisdictionPolicy, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := tenantID + "|" + jurisdictionCode
	p, ok := f.byJurisdiction[key]
	if !ok {
		return nil, nil
	}
	cp := *p
	return &cp, nil
}
func (f *fakePolicyRepo) ListByTenant(ctx context.Context, tenantID, jurisdictionCode, status string, limit int, cursor string) ([]jurisdictionDomain.JurisdictionPolicy, string, error) {
	return nil, "", nil
}
func (f *fakePolicyRepo) setActive(tenantID string, p *jurisdictionDomain.JurisdictionPolicy) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.byJurisdiction[tenantID+"|"+p.JurisdictionCode] = p
}

type fakeExemptionRepo struct {
	mu   sync.Mutex
	list []exemptionDomain.Exemption
}

func (f *fakeExemptionRepo) Create(ctx context.Context, e *exemptionDomain.Exemption) error { return nil }
func (f *fakeExemptionRepo) GetByID(ctx context.Context, tenantID, id string) (*exemptionDomain.Exemption, error) {
	return nil, nil
}
func (f *fakeExemptionRepo) Update(ctx context.Context, e *exemptionDomain.Exemption) error { return nil }
func (f *fakeExemptionRepo) ListByTenant(ctx context.Context, tenantID, customerID, status string, limit int, cursor string) ([]exemptionDomain.Exemption, error) {
	return nil, nil
}
func (f *fakeExemptionRepo) FindActiveFor(ctx context.Context, tenantID, customerID, jurisdictionCode, taxCategory string) (*exemptionDomain.Exemption, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, e := range f.list {
		if e.TenantID == tenantID && e.CustomerID == customerID && e.IsValidFor(jurisdictionCode, taxCategory, time.Now().UTC()) {
			cp := e
			return &cp, nil
		}
	}
	return nil, nil
}
func (f *fakeExemptionRepo) add(e exemptionDomain.Exemption) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.list = append(f.list, e)
}

type fakeOutboxRepo struct {
	mu      sync.Mutex
	entries []*outbox.Outbox
	err     error
}

func (f *fakeOutboxRepo) Create(ctx context.Context, msg *outbox.Outbox) error {
	if f.err != nil {
		return f.err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.entries = append(f.entries, msg)
	return nil
}
func (f *fakeOutboxRepo) GetPending(ctx context.Context, limit int) ([]outbox.Outbox, error) {
	return nil, nil
}
func (f *fakeOutboxRepo) MarkProcessed(ctx context.Context, id string) error { return nil }

type fakeTxManager struct{}

func (fakeTxManager) WithinTransaction(ctx context.Context, fn func(ctx context.Context) error) error {
	return fn(ctx)
}

// ─── Test setup helpers ─────────────────────────────────────────────────────

func activePolicy() *jurisdictionDomain.JurisdictionPolicy {
	return &jurisdictionDomain.JurisdictionPolicy{
		ID:               "pol_1",
		TenantID:         "t1",
		JurisdictionCode: "US-CA",
		CountryCode:      "US",
		ProviderName:     jurisdictionDomain.ProviderLocalTable,
		PolicyVersion:    "v1",
		CurrencyCode:     "USD",
		RoundingPolicyID: "HALF_UP",
		Status:           jurisdictionDomain.StatusActive,
		TaxCategoryMap: jurisdictionDomain.CategoryMap{
			"TELECOM_USAGE": jurisdictionDomain.CategoryRule{Components: []jurisdictionDomain.TaxComponent{{Name: "excise", RateBps: 300}}},
		},
	}
}

func newUsecase() (TaxDecisionUsecase, *fakeDecisionRepo, *fakePolicyRepo, *fakeExemptionRepo, *fakeOutboxRepo) {
	dr := newFakeDecisionRepo()
	pr := newFakePolicyRepo()
	er := &fakeExemptionRepo{}
	ob := &fakeOutboxRepo{}
	uc := NewTaxDecisionUsecase(dr, pr, er, ob, fakeTxManager{})
	return uc, dr, pr, er, ob
}

func baseInput() DetermineInput {
	return DetermineInput{
		AggregateType:           "INVOICE_LINE",
		AggregateID:             "line_1",
		JurisdictionCode:        "US-CA",
		TaxCategory:             "TELECOM_USAGE",
		TaxableAmountMinorUnits: 10000,
		CurrencyCode:            "USD",
	}
}

// ─── Tests ──────────────────────────────────────────────────────────────────

func TestDetermineTax_HappyPath(t *testing.T) {
	uc, dr, pr, _, ob := newUsecase()
	pr.setActive("t1", activePolicy())

	d, err := uc.DetermineTax(context.Background(), "t1", "b1", baseInput())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if d.TaxAmountMinorUnits != 300 {
		t.Errorf("expected tax 300, got %d", d.TaxAmountMinorUnits)
	}
	stored, _ := dr.GetByID(context.Background(), "t1", d.ID)
	if stored == nil {
		t.Fatalf("expected decision persisted")
	}
	if len(ob.entries) != 1 {
		t.Fatalf("expected 1 outbox event, got %d", len(ob.entries))
	}
	if ob.entries[0].EventType != "tax.decision.recorded.v1" {
		t.Errorf("unexpected event type: %s", ob.entries[0].EventType)
	}
}

func TestDetermineTax_MissingJurisdictionCode(t *testing.T) {
	uc, _, _, _, _ := newUsecase()
	in := baseInput()
	in.JurisdictionCode = ""

	_, err := uc.DetermineTax(context.Background(), "t1", "b1", in)
	if !errors.Is(err, jurisdictionDomain.ErrMissingJurisdiction) {
		t.Fatalf("expected ErrMissingJurisdiction, got %v", err)
	}
}

func TestDetermineTax_UnknownJurisdictionCodeFallback(t *testing.T) {
	// No active policy resolves for a jurisdiction that was never
	// registered/activated: the engine must fail closed with
	// ErrPolicyNotFound rather than silently defaulting to some other rate.
	uc, _, _, _, _ := newUsecase()
	in := baseInput()
	in.JurisdictionCode = "ZZ-NOWHERE"

	_, err := uc.DetermineTax(context.Background(), "t1", "b1", in)
	if !errors.Is(err, jurisdictionDomain.ErrPolicyNotFound) {
		t.Fatalf("expected ErrPolicyNotFound for unknown jurisdiction, got %v", err)
	}
}

func TestDetermineTax_CurrencyMismatch(t *testing.T) {
	uc, _, pr, _, _ := newUsecase()
	pr.setActive("t1", activePolicy()) // policy currency is USD

	in := baseInput()
	in.CurrencyCode = "EUR"

	_, err := uc.DetermineTax(context.Background(), "t1", "b1", in)
	if !errors.Is(err, domain.ErrCurrencyMismatch) {
		t.Fatalf("expected ErrCurrencyMismatch, got %v", err)
	}
}

func TestDetermineTax_WithValidExemptionZeroRates(t *testing.T) {
	uc, dr, pr, er, _ := newUsecase()
	pr.setActive("t1", activePolicy())

	exempt := exemptionDomain.Exemption{
		ID:               "exm_1",
		TenantID:         "t1",
		CustomerID:       "cust_1",
		JurisdictionCode: "US-CA",
		CertificateRef:   "cert-ref-1",
		Status:           exemptionDomain.StatusActive,
		ValidFrom:        time.Now().Add(-time.Hour),
	}
	er.add(exempt)

	in := baseInput()
	in.CustomerID = "cust_1"

	d, err := uc.DetermineTax(context.Background(), "t1", "b1", in)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if d.TaxAmountMinorUnits != 0 {
		t.Errorf("expected zero tax for exempt customer, got %d", d.TaxAmountMinorUnits)
	}
	if d.ExemptionID != "exm_1" {
		t.Errorf("expected ExemptionID recorded, got %s", d.ExemptionID)
	}
	stored, _ := dr.GetByID(context.Background(), "t1", d.ID)
	if stored.ExemptionID != "exm_1" {
		t.Errorf("expected persisted decision to retain exemption id")
	}
}

func TestDetermineTax_ExpiredExemptionDoesNotApply(t *testing.T) {
	uc, _, pr, er, _ := newUsecase()
	pr.setActive("t1", activePolicy())

	past := time.Now().Add(-time.Hour)
	expired := exemptionDomain.Exemption{
		ID:               "exm_expired",
		TenantID:         "t1",
		CustomerID:       "cust_1",
		JurisdictionCode: "US-CA",
		CertificateRef:   "cert-ref-1",
		Status:           exemptionDomain.StatusActive,
		ValidFrom:        past.Add(-time.Hour),
		ValidTo:          &past,
	}
	er.add(expired)

	in := baseInput()
	in.CustomerID = "cust_1"

	d, err := uc.DetermineTax(context.Background(), "t1", "b1", in)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if d.TaxAmountMinorUnits != 300 {
		t.Errorf("expected normal tax to apply once exemption has expired, got %d", d.TaxAmountMinorUnits)
	}
	if d.ExemptionID != "" {
		t.Errorf("expected no exemption id on decision, got %s", d.ExemptionID)
	}
}

func TestDetermineTax_RevokedExemptionDoesNotApply(t *testing.T) {
	uc, _, pr, er, _ := newUsecase()
	pr.setActive("t1", activePolicy())

	revoked := exemptionDomain.Exemption{
		ID:               "exm_revoked",
		TenantID:         "t1",
		CustomerID:       "cust_1",
		JurisdictionCode: "US-CA",
		CertificateRef:   "cert-ref-1",
		Status:           exemptionDomain.StatusRevoked,
		ValidFrom:        time.Now().Add(-time.Hour),
	}
	er.add(revoked)

	in := baseInput()
	in.CustomerID = "cust_1"

	d, err := uc.DetermineTax(context.Background(), "t1", "b1", in)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if d.TaxAmountMinorUnits != 300 {
		t.Errorf("expected normal tax for revoked exemption, got %d", d.TaxAmountMinorUnits)
	}
}

func TestDetermineTax_NoCustomerIDSkipsExemptionCheck(t *testing.T) {
	uc, _, pr, er, _ := newUsecase()
	pr.setActive("t1", activePolicy())
	// Even if an exemption technically exists for empty-string customer,
	// the usecase must not look it up when CustomerID is blank.
	er.add(exemptionDomain.Exemption{
		ID: "exm_x", TenantID: "t1", CustomerID: "", JurisdictionCode: "US-CA",
		Status: exemptionDomain.StatusActive, ValidFrom: time.Now().Add(-time.Hour),
	})

	in := baseInput() // CustomerID left empty
	d, err := uc.DetermineTax(context.Background(), "t1", "b1", in)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if d.TaxAmountMinorUnits != 300 {
		t.Errorf("expected normal tax when no customer id supplied, got %d", d.TaxAmountMinorUnits)
	}
}

// TestDetermineTax_PolicyVersionPinningAcrossRuleChange verifies that a
// decision recorded under one active policy version is not retroactively
// altered when the policy is later superseded/updated with new rates.
func TestDetermineTax_PolicyVersionPinningAcrossRuleChange(t *testing.T) {
	uc, dr, pr, _, _ := newUsecase()
	pr.setActive("t1", activePolicy())

	d1, err := uc.DetermineTax(context.Background(), "t1", "b1", baseInput())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Simulate a new policy version taking over the jurisdiction.
	newPolicy := activePolicy()
	newPolicy.PolicyVersion = "v2"
	newPolicy.TaxCategoryMap = jurisdictionDomain.CategoryMap{
		"TELECOM_USAGE": jurisdictionDomain.CategoryRule{Components: []jurisdictionDomain.TaxComponent{{Name: "excise", RateBps: 999}}},
	}
	pr.setActive("t1", newPolicy)

	// The historical decision, once fetched back from the repository, must
	// still show the original policy version and tax amount.
	reloaded, err := dr.GetByID(context.Background(), "t1", d1.ID)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if reloaded.PolicyVersionID != "v1" {
		t.Errorf("expected historical decision to keep policy version v1, got %s", reloaded.PolicyVersionID)
	}
	if reloaded.TaxAmountMinorUnits != 300 {
		t.Errorf("expected historical decision tax amount unchanged at 300, got %d", reloaded.TaxAmountMinorUnits)
	}

	// New decisions under the same aggregate now use v2.
	in2 := baseInput()
	in2.AggregateID = "line_2"
	d2, err := uc.DetermineTax(context.Background(), "t1", "b1", in2)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if d2.PolicyVersionID != "v2" {
		t.Errorf("expected new decision to pin v2, got %s", d2.PolicyVersionID)
	}
}

func TestDetermineTax_CreateFailurePropagatesAndNoOutboxWritten(t *testing.T) {
	dr := newFakeDecisionRepo()
	dr.createErr = errors.New("db write failed")
	pr := newFakePolicyRepo()
	pr.setActive("t1", activePolicy())
	er := &fakeExemptionRepo{}
	ob := &fakeOutboxRepo{}
	uc := NewTaxDecisionUsecase(dr, pr, er, ob, fakeTxManager{})

	_, err := uc.DetermineTax(context.Background(), "t1", "b1", baseInput())
	if err == nil {
		t.Fatalf("expected error from decision repo create failure")
	}
	if len(ob.entries) != 0 {
		t.Errorf("expected no outbox entries written when decision create fails, got %d", len(ob.entries))
	}
}

func TestGetDecision_NotFound(t *testing.T) {
	uc, _, _, _, _ := newUsecase()
	_, err := uc.GetDecision(context.Background(), "t1", "nonexistent")
	if !errors.Is(err, domain.ErrDecisionNotFound) {
		t.Fatalf("expected ErrDecisionNotFound, got %v", err)
	}
}

func TestGetDecision_HappyPath(t *testing.T) {
	uc, _, pr, _, _ := newUsecase()
	pr.setActive("t1", activePolicy())
	created, _ := uc.DetermineTax(context.Background(), "t1", "b1", baseInput())

	got, err := uc.GetDecision(context.Background(), "t1", created.ID)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.ID != created.ID {
		t.Errorf("expected same decision returned")
	}
}

func TestGetDecision_WrongTenantIsNotFound(t *testing.T) {
	uc, _, pr, _, _ := newUsecase()
	pr.setActive("t1", activePolicy())
	created, _ := uc.DetermineTax(context.Background(), "t1", "b1", baseInput())

	_, err := uc.GetDecision(context.Background(), "other_tenant", created.ID)
	if !errors.Is(err, domain.ErrDecisionNotFound) {
		t.Fatalf("expected ErrDecisionNotFound for cross-tenant lookup, got %v", err)
	}
}

func TestListByAggregate_ReturnsAllDecisionsForAggregate(t *testing.T) {
	uc, _, pr, _, _ := newUsecase()
	pr.setActive("t1", activePolicy())

	in := baseInput()
	if _, err := uc.DetermineTax(context.Background(), "t1", "b1", in); err != nil {
		t.Fatalf("setup: %v", err)
	}
	if _, err := uc.DetermineTax(context.Background(), "t1", "b1", in); err != nil {
		t.Fatalf("setup: %v", err)
	}

	list, err := uc.ListByAggregate(context.Background(), "t1", in.AggregateType, in.AggregateID)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("expected 2 decisions (re-rating produces new records, doesn't overwrite), got %d", len(list))
	}
}

func TestGetDashboard_CountsByJurisdictionAndFallbacks(t *testing.T) {
	uc, _, pr, _, _ := newUsecase()
	pr.setActive("t1", activePolicy())

	fallbackPolicy := activePolicy()
	fallbackPolicy.JurisdictionCode = "US-NY"
	fallbackPolicy.ProviderName = jurisdictionDomain.ProviderSureTax
	pr.setActive("t1", fallbackPolicy)

	in1 := baseInput()
	in2 := baseInput()
	in2.JurisdictionCode = "US-NY"
	in2.AggregateID = "line_2"

	if _, err := uc.DetermineTax(context.Background(), "t1", "b1", in1); err != nil {
		t.Fatalf("setup: %v", err)
	}
	// An external provider is not integrated: refused, nothing recorded (#112).
	if _, err := uc.DetermineTax(context.Background(), "t1", "b1", in2); !errors.Is(err, domain.ErrProviderNotIntegrated) {
		t.Fatalf("SURETAX decision: got %v, want ErrProviderNotIntegrated", err)
	}

	dash, err := uc.GetDashboard(context.Background(), "t1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if dash.DecisionsByJurisdiction["US-CA"] != 1 || dash.DecisionsByJurisdiction["US-NY"] != 0 {
		t.Errorf("unexpected jurisdiction counts: %+v", dash.DecisionsByJurisdiction)
	}
	if dash.FallbackDecisionCount != 0 {
		t.Errorf("expected no fallback decision, got %d", dash.FallbackDecisionCount)
	}
}

// TestDetermineTax_ZeroTaxJurisdictionEndToEnd exercises a jurisdiction whose
// active policy has an all-zero rate table (e.g. a tax holiday or an
// intentionally zero-rated territory), verifying it is distinct from an
// exemption-based zero rating (ExemptionID stays empty).
func TestDetermineTax_ZeroTaxJurisdictionEndToEnd(t *testing.T) {
	uc, _, pr, _, _ := newUsecase()
	zeroPolicy := activePolicy()
	zeroPolicy.TaxCategoryMap = jurisdictionDomain.CategoryMap{
		"TELECOM_USAGE": jurisdictionDomain.CategoryRule{Components: []jurisdictionDomain.TaxComponent{{Name: "none", RateBps: 0}}},
	}
	pr.setActive("t1", zeroPolicy)

	d, err := uc.DetermineTax(context.Background(), "t1", "b1", baseInput())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if d.TaxAmountMinorUnits != 0 {
		t.Errorf("expected zero tax, got %d", d.TaxAmountMinorUnits)
	}
	if d.ExemptionID != "" {
		t.Errorf("expected no exemption id for policy-driven zero rate, got %s", d.ExemptionID)
	}
}
