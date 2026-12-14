package customer

import (
	"context"
	"errors"
	"testing"
	"time"

	"zoikonex/customer-account/internal/domain/customer"
	"zoikonex/customer-account/internal/repository/kyc"
)

type fakeKYC struct {
	c   *kyc.Case
	err error
}

func (f *fakeKYC) LatestCase(context.Context, string) (*kyc.Case, error) { return f.c, f.err }

func approvedKYC() *fakeKYC {
	return &fakeKYC{c: &kyc.Case{CaseID: "kyc_case_9", Status: "APPROVED"}}
}

func pendingCustomerRepo() *fakeCustomerRepo {
	repo := newFakeCustomerRepo()
	repo.customers["cust_1"] = &customer.Customer{CustomerID: "cust_1", TenantID: "tn_1", LifecycleStatus: customer.StatusPendingKYC, Version: 1}
	return repo
}

func TestActivationIsGatedOnApprovedKYC(t *testing.T) {
	past := time.Now().Add(-time.Hour)
	future := time.Now().Add(24 * time.Hour)

	refused := []struct {
		name   string
		opts   []Option
		wantIs error
	}{
		{"no KYC reader configured", nil, ErrKYCCheckUnavailable},
		{"KYC service unreachable", []Option{WithKYCReader(&fakeKYC{err: errors.New("dial tcp: refused")})}, ErrKYCCheckUnavailable},
		{"no KYC case", []Option{WithKYCReader(&fakeKYC{err: kyc.ErrNoCase})}, ErrKYCNotApproved},
		{"case in review", []Option{WithKYCReader(&fakeKYC{c: &kyc.Case{CaseID: "k1", Status: "IN_REVIEW"}})}, ErrKYCNotApproved},
		{"case rejected", []Option{WithKYCReader(&fakeKYC{c: &kyc.Case{CaseID: "k1", Status: "REJECTED"}})}, ErrKYCNotApproved},
		{"approval expired", []Option{WithKYCReader(&fakeKYC{c: &kyc.Case{CaseID: "k1", Status: "APPROVED", ExpiresAt: &past}})}, ErrKYCNotApproved},
	}
	for _, tc := range refused {
		t.Run("refused: "+tc.name, func(t *testing.T) {
			repo := pendingCustomerRepo()
			outboxRepo := &fakeOutboxRepo{}
			uc := NewCustomerUsecase(repo, outboxRepo, &fakeTxManager{}, tc.opts...)

			err := uc.ActivateCustomer(context.Background(), "tn_1", "cust_1", "", "cau_1", "user_1")
			if !errors.Is(err, tc.wantIs) {
				t.Fatalf("expected %v, got %v", tc.wantIs, err)
			}
			stored, _ := repo.GetByID(context.Background(), "tn_1", "cust_1")
			if stored.LifecycleStatus != customer.StatusPendingKYC || stored.KYCStatus == customer.KYCApproved {
				t.Fatalf("customer must stay pending with KYC not approved, got %s / %s", stored.LifecycleStatus, stored.KYCStatus)
			}
			if len(outboxRepo.messages) != 0 {
				t.Fatalf("no activation event may be emitted")
			}
		})
	}

	t.Run("approved and unexpired: activates with the case as evidence", func(t *testing.T) {
		repo := pendingCustomerRepo()
		uc := NewCustomerUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{},
			WithKYCReader(&fakeKYC{c: &kyc.Case{CaseID: "kyc_case_9", Status: "APPROVED", ExpiresAt: &future}}))

		if err := uc.ActivateCustomer(context.Background(), "tn_1", "cust_1", "", "cau_1", "user_1"); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := repo.GetByID(context.Background(), "tn_1", "cust_1")
		if stored.LifecycleStatus != customer.StatusActive || stored.KYCStatus != customer.KYCApproved {
			t.Fatalf("expected ACTIVE / APPROVED, got %s / %s", stored.LifecycleStatus, stored.KYCStatus)
		}
		if stored.EvidenceID != "kyc_case_9" {
			t.Fatalf("expected the KYC case ID as evidence, got %q", stored.EvidenceID)
		}
	})
}
