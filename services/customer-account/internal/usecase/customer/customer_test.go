package customer

import (
	"context"
	"errors"
	"testing"

	"zoikonex/customer-account/internal/domain/customer"
	"zoikonex/customer-account/internal/usecase/contact"
)

func validCreateInput() CreateCustomerInput {
	return CreateCustomerInput{
		ID:                  "cust_1",
		PartyID:             "party_1",
		TenantID:            "tn_1",
		BrandID:             "brand_1",
		CustomerType:        customer.TypeRetail,
		Segment:             "consumer",
		DataResidencyRegion: "us-east",
		JurisdictionCode:    "US",
		CausationID:         "cau_1",
		CorrelationID:       "cor_1",
		TraceID:             "trace_1",
		SourceSystem:        "customer-account",
		CreatedBy:           "user_1",
	}
}

func TestCustomerUsecase_CreateCustomer(t *testing.T) {
	t.Run("creates customer in DRAFT and writes outbox event", func(t *testing.T) {
		repo := newFakeCustomerRepo()
		outboxRepo := &fakeOutboxRepo{}
		uc := NewCustomerUsecase(repo, outboxRepo, &fakeTxManager{})

		created, err := uc.CreateCustomer(context.Background(), validCreateInput())
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if created.LifecycleStatus != customer.StatusDraft {
			t.Errorf("expected status %s, got %s", customer.StatusDraft, created.LifecycleStatus)
		}

		stored, _ := repo.GetByID(context.Background(), "tn_1", "cust_1")
		if stored == nil {
			t.Fatalf("expected customer to be persisted")
		}
		if len(outboxRepo.messages) != 1 {
			t.Fatalf("expected 1 outbox message, got %d", len(outboxRepo.messages))
		}
		if outboxRepo.messages[0].EventType != "customer.customer.created.v1" {
			t.Errorf("unexpected event type %s", outboxRepo.messages[0].EventType)
		}
	})

	t.Run("invalid customer type is rejected before persistence", func(t *testing.T) {
		repo := newFakeCustomerRepo()
		outboxRepo := &fakeOutboxRepo{}
		uc := NewCustomerUsecase(repo, outboxRepo, &fakeTxManager{})

		in := validCreateInput()
		in.CustomerType = "NOT_A_TYPE"

		_, err := uc.CreateCustomer(context.Background(), in)
		if !errors.Is(err, customer.ErrInvalidCustomerType) {
			t.Fatalf("expected ErrInvalidCustomerType, got %v", err)
		}
		if len(repo.customers) != 0 {
			t.Errorf("expected no customer persisted on validation failure")
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox message on validation failure")
		}
	})

	t.Run("repository failure propagates and skips outbox write", func(t *testing.T) {
		repo := newFakeCustomerRepo()
		repo.createErr = errors.New("db unavailable")
		outboxRepo := &fakeOutboxRepo{}
		uc := NewCustomerUsecase(repo, outboxRepo, &fakeTxManager{})

		_, err := uc.CreateCustomer(context.Background(), validCreateInput())
		if err == nil {
			t.Fatalf("expected error from repository failure")
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox message when persistence fails")
		}
	})
}

func TestCustomerUsecase_SubmitForKYC(t *testing.T) {
	t.Run("moves a draft customer to PENDING_KYC", func(t *testing.T) {
		repo := newFakeCustomerRepo()
		repo.customers["cust_1"] = &customer.Customer{CustomerID: "cust_1", TenantID: "tn_1", LifecycleStatus: customer.StatusDraft, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := NewCustomerUsecase(repo, outboxRepo, &fakeTxManager{})

		err := uc.SubmitForKYC(context.Background(), "tn_1", "cust_1", "cau_1", "user_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := repo.GetByID(context.Background(), "tn_1", "cust_1")
		if stored.LifecycleStatus != customer.StatusPendingKYC {
			t.Errorf("expected status %s, got %s", customer.StatusPendingKYC, stored.LifecycleStatus)
		}
		if stored.KYCStatus != customer.KYCInProgress {
			t.Errorf("expected KYC status %s, got %s", customer.KYCInProgress, stored.KYCStatus)
		}
		if len(outboxRepo.messages) != 1 || outboxRepo.messages[0].EventType != "customer.customer.kyc_submitted.v1" {
			t.Errorf("expected customer.customer.kyc_submitted.v1 outbox event")
		}
	})

	t.Run("cannot submit an already active customer for KYC", func(t *testing.T) {
		repo := newFakeCustomerRepo()
		repo.customers["cust_1"] = &customer.Customer{CustomerID: "cust_1", TenantID: "tn_1", LifecycleStatus: customer.StatusActive, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := NewCustomerUsecase(repo, outboxRepo, &fakeTxManager{})

		err := uc.SubmitForKYC(context.Background(), "tn_1", "cust_1", "cau_1", "user_1")
		if !errors.Is(err, customer.ErrInvalidLifecycleTransition) {
			t.Fatalf("expected ErrInvalidLifecycleTransition, got %v", err)
		}
		if repo.updateCalls != 0 {
			t.Errorf("expected no update call on illegal transition")
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox event on illegal transition")
		}
	})

	t.Run("errors when customer does not exist", func(t *testing.T) {
		repo := newFakeCustomerRepo()
		outboxRepo := &fakeOutboxRepo{}
		uc := NewCustomerUsecase(repo, outboxRepo, &fakeTxManager{})

		err := uc.SubmitForKYC(context.Background(), "tn_1", "does_not_exist", "cau_1", "user_1")
		if err == nil {
			t.Fatalf("expected error for missing customer")
		}
	})
}

func TestCustomerUsecase_ActivateCustomer(t *testing.T) {
	t.Run("activates a customer pending KYC", func(t *testing.T) {
		repo := newFakeCustomerRepo()
		repo.customers["cust_1"] = &customer.Customer{CustomerID: "cust_1", TenantID: "tn_1", LifecycleStatus: customer.StatusPendingKYC, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := NewCustomerUsecase(repo, outboxRepo, &fakeTxManager{}, WithKYCReader(approvedKYC()))

		err := uc.ActivateCustomer(context.Background(), "tn_1", "cust_1", "ev_1", "cau_1", "user_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := repo.GetByID(context.Background(), "tn_1", "cust_1")
		if stored.LifecycleStatus != customer.StatusActive {
			t.Errorf("expected status %s, got %s", customer.StatusActive, stored.LifecycleStatus)
		}
		if stored.KYCStatus != customer.KYCApproved {
			t.Errorf("expected KYC status %s, got %s", customer.KYCApproved, stored.KYCStatus)
		}
		if len(outboxRepo.messages) != 1 || outboxRepo.messages[0].EventType != "customer.customer.activated.v1" {
			t.Errorf("expected customer.customer.activated.v1 outbox event")
		}
	})

	t.Run("cannot activate a draft customer (must go through KYC)", func(t *testing.T) {
		repo := newFakeCustomerRepo()
		repo.customers["cust_1"] = &customer.Customer{CustomerID: "cust_1", TenantID: "tn_1", LifecycleStatus: customer.StatusDraft, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := NewCustomerUsecase(repo, outboxRepo, &fakeTxManager{}, WithKYCReader(approvedKYC()))

		err := uc.ActivateCustomer(context.Background(), "tn_1", "cust_1", "ev_1", "cau_1", "user_1")
		if !errors.Is(err, customer.ErrInvalidLifecycleTransition) {
			t.Fatalf("expected ErrInvalidLifecycleTransition, got %v", err)
		}
		if repo.updateCalls != 0 {
			t.Errorf("expected no update call on illegal transition")
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox event on illegal transition")
		}
	})

	t.Run("errors when customer does not exist", func(t *testing.T) {
		repo := newFakeCustomerRepo()
		outboxRepo := &fakeOutboxRepo{}
		uc := NewCustomerUsecase(repo, outboxRepo, &fakeTxManager{})

		err := uc.ActivateCustomer(context.Background(), "tn_1", "does_not_exist", "ev_1", "cau_1", "user_1")
		if err == nil {
			t.Fatalf("expected error for missing customer")
		}
	})
}

func TestCustomerUsecase_SuspendCustomer(t *testing.T) {
	t.Run("suspends an active customer", func(t *testing.T) {
		repo := newFakeCustomerRepo()
		repo.customers["cust_1"] = &customer.Customer{CustomerID: "cust_1", TenantID: "tn_1", LifecycleStatus: customer.StatusActive, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := NewCustomerUsecase(repo, outboxRepo, &fakeTxManager{})

		err := uc.SuspendCustomer(context.Background(), "tn_1", "cust_1", "fraud suspected", "cau_1", "user_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := repo.GetByID(context.Background(), "tn_1", "cust_1")
		if stored.LifecycleStatus != customer.StatusSuspended {
			t.Errorf("expected status %s, got %s", customer.StatusSuspended, stored.LifecycleStatus)
		}
	})

	t.Run("cannot suspend a draft customer", func(t *testing.T) {
		repo := newFakeCustomerRepo()
		repo.customers["cust_1"] = &customer.Customer{CustomerID: "cust_1", TenantID: "tn_1", LifecycleStatus: customer.StatusDraft, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := NewCustomerUsecase(repo, outboxRepo, &fakeTxManager{})

		err := uc.SuspendCustomer(context.Background(), "tn_1", "cust_1", "reason", "cau_1", "user_1")
		if !errors.Is(err, customer.ErrInvalidLifecycleTransition) {
			t.Fatalf("expected ErrInvalidLifecycleTransition, got %v", err)
		}
		if repo.updateCalls != 0 {
			t.Errorf("expected no update call on illegal transition")
		}
	})
}

func TestCustomerUsecase_TerminateCustomer(t *testing.T) {
	t.Run("terminates an active customer", func(t *testing.T) {
		repo := newFakeCustomerRepo()
		repo.customers["cust_1"] = &customer.Customer{CustomerID: "cust_1", TenantID: "tn_1", LifecycleStatus: customer.StatusActive, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := NewCustomerUsecase(repo, outboxRepo, &fakeTxManager{})

		err := uc.TerminateCustomer(context.Background(), "tn_1", "cust_1", "customer request", "ev_1", "cau_1", "user_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := repo.GetByID(context.Background(), "tn_1", "cust_1")
		if stored.LifecycleStatus != customer.StatusTerminated {
			t.Errorf("expected status %s, got %s", customer.StatusTerminated, stored.LifecycleStatus)
		}
		if len(outboxRepo.messages) != 1 || outboxRepo.messages[0].EventType != "customer.customer.terminated.v1" {
			t.Errorf("expected customer.customer.terminated.v1 outbox event")
		}
	})

	t.Run("cannot terminate an already terminated customer", func(t *testing.T) {
		repo := newFakeCustomerRepo()
		repo.customers["cust_1"] = &customer.Customer{CustomerID: "cust_1", TenantID: "tn_1", LifecycleStatus: customer.StatusTerminated, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := NewCustomerUsecase(repo, outboxRepo, &fakeTxManager{})

		err := uc.TerminateCustomer(context.Background(), "tn_1", "cust_1", "reason", "ev_1", "cau_1", "user_1")
		if !errors.Is(err, customer.ErrInvalidLifecycleTransition) {
			t.Fatalf("expected ErrInvalidLifecycleTransition, got %v", err)
		}
		if repo.updateCalls != 0 {
			t.Errorf("expected no update call on illegal transition")
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox event on illegal transition")
		}
	})

	t.Run("errors when customer does not exist", func(t *testing.T) {
		repo := newFakeCustomerRepo()
		outboxRepo := &fakeOutboxRepo{}
		uc := NewCustomerUsecase(repo, outboxRepo, &fakeTxManager{})

		err := uc.TerminateCustomer(context.Background(), "tn_1", "does_not_exist", "reason", "ev_1", "cau_1", "user_1")
		if err == nil {
			t.Fatalf("expected error for missing customer")
		}
	})
}

func TestCustomerUsecase_EraseCustomer(t *testing.T) {
	t.Run("terminates and crypto-shreds an active customer's PII in one flow", func(t *testing.T) {
		repo := newFakeCustomerRepo()
		repo.customers["cust_1"] = &customer.Customer{CustomerID: "cust_1", TenantID: "tn_1", LifecycleStatus: customer.StatusActive, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := NewCustomerUsecase(repo, outboxRepo, &fakeTxManager{}, WithDetailsEraser(&fakeEraser{}))

		err := uc.EraseCustomer(context.Background(), "tn_1", "cust_1", "erasure_key_1", "ev_1", "cau_1", "user_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := repo.GetByID(context.Background(), "tn_1", "cust_1")
		if stored.LifecycleStatus != customer.StatusTerminated {
			t.Errorf("expected status %s, got %s", customer.StatusTerminated, stored.LifecycleStatus)
		}
		if stored.PIIErasureKeyID != "erasure_key_1" {
			t.Errorf("expected erasure key to be recorded")
		}
		if stored.ErasedAt == nil {
			t.Errorf("expected ErasedAt to be set")
		}
		if stored.EvidenceID != "ledger-ev" {
			t.Errorf("evidence id = %q, want the ledger's, never the caller's", stored.EvidenceID)
		}
		// Terminate + Erased events.
		if len(outboxRepo.messages) != 2 {
			t.Fatalf("expected 2 outbox messages (terminated + erased), got %d", len(outboxRepo.messages))
		}
		if outboxRepo.messages[1].EventType != "customer.customer.erased.v1" {
			t.Errorf("expected second event to be customer.customer.erased.v1, got %s", outboxRepo.messages[1].EventType)
		}
	})

	t.Run("erases an already terminated customer without re-terminating", func(t *testing.T) {
		repo := newFakeCustomerRepo()
		repo.customers["cust_1"] = &customer.Customer{CustomerID: "cust_1", TenantID: "tn_1", LifecycleStatus: customer.StatusTerminated, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := NewCustomerUsecase(repo, outboxRepo, &fakeTxManager{}, WithDetailsEraser(&fakeEraser{}))

		err := uc.EraseCustomer(context.Background(), "tn_1", "cust_1", "erasure_key_1", "ev_1", "cau_1", "user_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		// Only the erased event, no terminated event since already terminated.
		if len(outboxRepo.messages) != 1 {
			t.Fatalf("expected 1 outbox message (erased only), got %d", len(outboxRepo.messages))
		}
		if outboxRepo.messages[0].EventType != "customer.customer.erased.v1" {
			t.Errorf("expected customer.customer.erased.v1, got %s", outboxRepo.messages[0].EventType)
		}
	})

	t.Run("errors when customer does not exist", func(t *testing.T) {
		repo := newFakeCustomerRepo()
		outboxRepo := &fakeOutboxRepo{}
		uc := NewCustomerUsecase(repo, outboxRepo, &fakeTxManager{}, WithDetailsEraser(&fakeEraser{}))

		err := uc.EraseCustomer(context.Background(), "tn_1", "does_not_exist", "erasure_key_1", "ev_1", "cau_1", "user_1")
		if err == nil {
			t.Fatalf("expected error for missing customer")
		}
	})
}

func TestCustomerUsecase_GetCustomer(t *testing.T) {
	t.Run("returns persisted customer", func(t *testing.T) {
		repo := newFakeCustomerRepo()
		repo.customers["cust_1"] = &customer.Customer{CustomerID: "cust_1", TenantID: "tn_1", LifecycleStatus: customer.StatusActive}
		uc := NewCustomerUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{})

		got, err := uc.GetCustomer(context.Background(), "tn_1", "cust_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.CustomerID != "cust_1" {
			t.Errorf("expected cust_1, got %s", got.CustomerID)
		}
	})

	t.Run("errors when customer does not exist", func(t *testing.T) {
		repo := newFakeCustomerRepo()
		uc := NewCustomerUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{})

		_, err := uc.GetCustomer(context.Background(), "tn_1", "does_not_exist")
		if err == nil {
			t.Fatalf("expected error for missing customer")
		}
	})
}

func TestCustomerUsecase_ListCustomers(t *testing.T) {
	t.Run("lists customers for tenant", func(t *testing.T) {
		repo := newFakeCustomerRepo()
		repo.customers["cust_1"] = &customer.Customer{CustomerID: "cust_1", TenantID: "tn_1"}
		repo.customers["cust_2"] = &customer.Customer{CustomerID: "cust_2", TenantID: "tn_2"}
		uc := NewCustomerUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{})

		got, err := uc.ListCustomers(context.Background(), "tn_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(got) != 1 {
			t.Fatalf("expected 1 customer, got %d", len(got))
		}
	})

	t.Run("repository failure propagates", func(t *testing.T) {
		repo := newFakeCustomerRepo()
		repo.listErr = errors.New("db unavailable")
		uc := NewCustomerUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{})

		_, err := uc.ListCustomers(context.Background(), "tn_1")
		if err == nil {
			t.Fatalf("expected error from repository failure")
		}
	})
}

type fakeEraser struct{ err error }

func (f *fakeEraser) Erase(context.Context, contact.Who, string) (string, error) {
	return "ledger-ev", f.err
}

// A customer is marked erased only when the details really are.
func TestEraseIsRefusedWhenTheDetailsCannotBeDestroyed(t *testing.T) {
	for name, opts := range map[string][]Option{
		"no vault":     nil,
		"vault failed": {WithDetailsEraser(&fakeEraser{err: contact.ErrVaultUnavailable})},
	} {
		repo := newFakeCustomerRepo()
		repo.customers["cust_1"] = &customer.Customer{CustomerID: "cust_1", TenantID: "tn_1", LifecycleStatus: customer.StatusActive, Version: 1}
		ob := &fakeOutboxRepo{}
		err := NewCustomerUsecase(repo, ob, &fakeTxManager{}, opts...).EraseCustomer(context.Background(), "tn_1", "cust_1", "", "", "cau", "user")
		if !errors.Is(err, contact.ErrVaultUnavailable) {
			t.Errorf("%s: err = %v", name, err)
		}
		if c, _ := repo.GetByID(context.Background(), "tn_1", "cust_1"); c.ErasedAt != nil || len(ob.messages) != 0 {
			t.Errorf("%s: the customer was reported erased", name)
		}
	}
}
