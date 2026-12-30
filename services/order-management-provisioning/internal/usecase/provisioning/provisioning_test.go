package provisioning

import (
	"context"
	"errors"
	"testing"

	"zoikonex/order-management-provisioning/internal/domain/provisioning"
	"zoikonex/order-management-provisioning/internal/domain/sim"
)

func TestProvisioningUsecase_CreateProvisioningRecord(t *testing.T) {
	t.Run("creates a record and writes outbox event", func(t *testing.T) {
		provRepo := newFakeProvisioningRepo()
		simRepo := newFakeSIMRepo()
		outboxRepo := &fakeOutboxRepo{}
		uc := WithSellability(NewProvisioningUsecase(provRepo, simRepo, outboxRepo, &fakeTxManager{}, ordersOwnedBy("tn_1", "ord_1"), &fakeSubscriberOwnershipLookup{}), allowSellable{})

		created, err := uc.CreateProvisioningRecord(context.Background(),
			"prov_1", "ord_1", "tn_1", "brand_1", "cust_1", "acc_1", "sub",
			"prod_1", "net_1", "MOBILE_VOICE", "US", "cor_1", "trace_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if created.Status != provisioning.StatusPending {
			t.Errorf("expected status %s, got %s", provisioning.StatusPending, created.Status)
		}
		if len(outboxRepo.messages) != 1 || outboxRepo.messages[0].EventType != "provisioning.record.created.v1" {
			t.Errorf("expected provisioning.record.created.v1 outbox event")
		}
	})

	t.Run("rejects missing order ID before persistence", func(t *testing.T) {
		provRepo := newFakeProvisioningRepo()
		simRepo := newFakeSIMRepo()
		outboxRepo := &fakeOutboxRepo{}
		uc := WithSellability(NewProvisioningUsecase(provRepo, simRepo, outboxRepo, &fakeTxManager{}, ordersOwnedBy("tn_1", "ord_1"), &fakeSubscriberOwnershipLookup{}), allowSellable{})

		_, err := uc.CreateProvisioningRecord(context.Background(),
			"prov_1", "", "tn_1", "brand_1", "cust_1", "acc_1", "sub",
			"prod_1", "net_1", "MOBILE_VOICE", "US", "cor_1", "trace_1")
		if !errors.Is(err, provisioning.ErrMissingOrderID) {
			t.Fatalf("expected ErrMissingOrderID, got %v", err)
		}
		if len(provRepo.records) != 0 {
			t.Errorf("expected no record persisted on validation failure")
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox message on validation failure")
		}
	})

	t.Run("repository failure propagates and skips outbox write", func(t *testing.T) {
		provRepo := newFakeProvisioningRepo()
		provRepo.createErr = errors.New("db unavailable")
		simRepo := newFakeSIMRepo()
		outboxRepo := &fakeOutboxRepo{}
		uc := WithSellability(NewProvisioningUsecase(provRepo, simRepo, outboxRepo, &fakeTxManager{}, ordersOwnedBy("tn_1", "ord_1"), &fakeSubscriberOwnershipLookup{}), allowSellable{})

		_, err := uc.CreateProvisioningRecord(context.Background(),
			"prov_1", "ord_1", "tn_1", "brand_1", "cust_1", "acc_1", "sub",
			"prod_1", "net_1", "MOBILE_VOICE", "US", "cor_1", "trace_1")
		if err == nil {
			t.Fatalf("expected error from repository failure")
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox message when persistence fails")
		}
	})
}

func TestProvisioningUsecase_StartProvisioning(t *testing.T) {
	t.Run("starts a pending record", func(t *testing.T) {
		provRepo := newFakeProvisioningRepo()
		provRepo.records["prov_1"] = &provisioning.ProvisioningRecord{ProvisioningID: "prov_1", TenantID: "tn_1", Status: provisioning.StatusPending, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := WithSellability(NewProvisioningUsecase(provRepo, newFakeSIMRepo(), outboxRepo, &fakeTxManager{}, ordersOwnedBy("tn_1", "ord_1")), allowSellable{})

		err := uc.StartProvisioning(context.Background(), "tn_1", "prov_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := provRepo.GetByID(context.Background(), "tn_1", "prov_1")
		if stored.Status != provisioning.StatusInProgress {
			t.Errorf("expected status %s, got %s", provisioning.StatusInProgress, stored.Status)
		}
	})

	t.Run("errors when record does not exist", func(t *testing.T) {
		provRepo := newFakeProvisioningRepo()
		outboxRepo := &fakeOutboxRepo{}
		uc := WithSellability(NewProvisioningUsecase(provRepo, newFakeSIMRepo(), outboxRepo, &fakeTxManager{}, ordersOwnedBy("tn_1", "ord_1")), allowSellable{})

		err := uc.StartProvisioning(context.Background(), "tn_1", "does_not_exist")
		if err == nil {
			t.Fatalf("expected error for missing record")
		}
	})

	t.Run("illegal transition rejected and not persisted", func(t *testing.T) {
		provRepo := newFakeProvisioningRepo()
		provRepo.records["prov_1"] = &provisioning.ProvisioningRecord{ProvisioningID: "prov_1", TenantID: "tn_1", Status: provisioning.StatusFailed, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := WithSellability(NewProvisioningUsecase(provRepo, newFakeSIMRepo(), outboxRepo, &fakeTxManager{}, ordersOwnedBy("tn_1", "ord_1")), allowSellable{})

		err := uc.StartProvisioning(context.Background(), "tn_1", "prov_1")
		if !errors.Is(err, provisioning.ErrInvalidLifecycleTransition) {
			t.Fatalf("expected ErrInvalidLifecycleTransition, got %v", err)
		}
		if provRepo.updateCalls != 0 {
			t.Errorf("expected no update call on illegal transition")
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox event on illegal transition")
		}
	})
}

func TestProvisioningUsecase_ActivateProvisioning(t *testing.T) {
	t.Run("activates an in-progress record", func(t *testing.T) {
		provRepo := newFakeProvisioningRepo()
		provRepo.records["prov_1"] = &provisioning.ProvisioningRecord{ProvisioningID: "prov_1", TenantID: "tn_1", Status: provisioning.StatusInProgress, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := WithSellability(NewProvisioningUsecase(provRepo, newFakeSIMRepo(), outboxRepo, &fakeTxManager{}, ordersOwnedBy("tn_1", "ord_1")), allowSellable{})

		err := uc.ActivateProvisioning(context.Background(), "tn_1", "prov_1", "provider_ref_1", "msisdn_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := provRepo.GetByID(context.Background(), "tn_1", "prov_1")
		if stored.Status != provisioning.StatusActivated {
			t.Errorf("expected status %s, got %s", provisioning.StatusActivated, stored.Status)
		}
		if stored.ProviderRef != "provider_ref_1" {
			t.Errorf("expected provider ref recorded, got %s", stored.ProviderRef)
		}
	})

	t.Run("illegal transition rejected and not persisted", func(t *testing.T) {
		provRepo := newFakeProvisioningRepo()
		provRepo.records["prov_1"] = &provisioning.ProvisioningRecord{ProvisioningID: "prov_1", TenantID: "tn_1", Status: provisioning.StatusPending, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := WithSellability(NewProvisioningUsecase(provRepo, newFakeSIMRepo(), outboxRepo, &fakeTxManager{}, ordersOwnedBy("tn_1", "ord_1")), allowSellable{})

		err := uc.ActivateProvisioning(context.Background(), "tn_1", "prov_1", "provider_ref_1", "msisdn_1")
		if !errors.Is(err, provisioning.ErrInvalidLifecycleTransition) {
			t.Fatalf("expected ErrInvalidLifecycleTransition, got %v", err)
		}
		if provRepo.updateCalls != 0 {
			t.Errorf("expected no update call on illegal transition")
		}
	})
}

func TestProvisioningUsecase_SuspendProvisioning(t *testing.T) {
	t.Run("suspends an activated record", func(t *testing.T) {
		provRepo := newFakeProvisioningRepo()
		provRepo.records["prov_1"] = &provisioning.ProvisioningRecord{ProvisioningID: "prov_1", TenantID: "tn_1", Status: provisioning.StatusActivated, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := WithSellability(NewProvisioningUsecase(provRepo, newFakeSIMRepo(), outboxRepo, &fakeTxManager{}, ordersOwnedBy("tn_1", "ord_1")), allowSellable{})

		err := uc.SuspendProvisioning(context.Background(), "tn_1", "prov_1", "fraud")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := provRepo.GetByID(context.Background(), "tn_1", "prov_1")
		if stored.Status != provisioning.StatusSuspended {
			t.Errorf("expected status %s, got %s", provisioning.StatusSuspended, stored.Status)
		}
	})

	t.Run("illegal transition rejected", func(t *testing.T) {
		provRepo := newFakeProvisioningRepo()
		provRepo.records["prov_1"] = &provisioning.ProvisioningRecord{ProvisioningID: "prov_1", TenantID: "tn_1", Status: provisioning.StatusPending, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := WithSellability(NewProvisioningUsecase(provRepo, newFakeSIMRepo(), outboxRepo, &fakeTxManager{}, ordersOwnedBy("tn_1", "ord_1")), allowSellable{})

		err := uc.SuspendProvisioning(context.Background(), "tn_1", "prov_1", "fraud")
		if !errors.Is(err, provisioning.ErrInvalidLifecycleTransition) {
			t.Fatalf("expected ErrInvalidLifecycleTransition, got %v", err)
		}
	})
}

func TestProvisioningUsecase_ReactivateProvisioning(t *testing.T) {
	t.Run("reactivates a suspended record", func(t *testing.T) {
		provRepo := newFakeProvisioningRepo()
		provRepo.records["prov_1"] = &provisioning.ProvisioningRecord{ProvisioningID: "prov_1", TenantID: "tn_1", Status: provisioning.StatusSuspended, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := WithSellability(NewProvisioningUsecase(provRepo, newFakeSIMRepo(), outboxRepo, &fakeTxManager{}, ordersOwnedBy("tn_1", "ord_1")), allowSellable{})

		err := uc.ReactivateProvisioning(context.Background(), "tn_1", "prov_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := provRepo.GetByID(context.Background(), "tn_1", "prov_1")
		if stored.Status != provisioning.StatusActivated {
			t.Errorf("expected status %s, got %s", provisioning.StatusActivated, stored.Status)
		}
	})

	t.Run("illegal transition rejected", func(t *testing.T) {
		provRepo := newFakeProvisioningRepo()
		provRepo.records["prov_1"] = &provisioning.ProvisioningRecord{ProvisioningID: "prov_1", TenantID: "tn_1", Status: provisioning.StatusActivated, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := WithSellability(NewProvisioningUsecase(provRepo, newFakeSIMRepo(), outboxRepo, &fakeTxManager{}, ordersOwnedBy("tn_1", "ord_1")), allowSellable{})

		err := uc.ReactivateProvisioning(context.Background(), "tn_1", "prov_1")
		if !errors.Is(err, provisioning.ErrInvalidLifecycleTransition) {
			t.Fatalf("expected ErrInvalidLifecycleTransition, got %v", err)
		}
	})
}

func TestProvisioningUsecase_DeactivateProvisioning(t *testing.T) {
	t.Run("deactivates an activated record", func(t *testing.T) {
		provRepo := newFakeProvisioningRepo()
		provRepo.records["prov_1"] = &provisioning.ProvisioningRecord{ProvisioningID: "prov_1", TenantID: "tn_1", Status: provisioning.StatusActivated, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := WithSellability(NewProvisioningUsecase(provRepo, newFakeSIMRepo(), outboxRepo, &fakeTxManager{}, ordersOwnedBy("tn_1", "ord_1")), allowSellable{})

		err := uc.DeactivateProvisioning(context.Background(), "tn_1", "prov_1", "customer churn")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := provRepo.GetByID(context.Background(), "tn_1", "prov_1")
		if stored.Status != provisioning.StatusDeactivated {
			t.Errorf("expected status %s, got %s", provisioning.StatusDeactivated, stored.Status)
		}
	})

	t.Run("terminal state rejects further deactivation", func(t *testing.T) {
		provRepo := newFakeProvisioningRepo()
		provRepo.records["prov_1"] = &provisioning.ProvisioningRecord{ProvisioningID: "prov_1", TenantID: "tn_1", Status: provisioning.StatusDeactivated, Version: 2}
		outboxRepo := &fakeOutboxRepo{}
		uc := WithSellability(NewProvisioningUsecase(provRepo, newFakeSIMRepo(), outboxRepo, &fakeTxManager{}, ordersOwnedBy("tn_1", "ord_1")), allowSellable{})

		err := uc.DeactivateProvisioning(context.Background(), "tn_1", "prov_1", "customer churn")
		if !errors.Is(err, provisioning.ErrInvalidLifecycleTransition) {
			t.Fatalf("expected ErrInvalidLifecycleTransition, got %v", err)
		}
		if provRepo.updateCalls != 0 {
			t.Errorf("expected no update call on illegal transition")
		}
	})
}

// TestProvisioningUsecase_FailProvisioning_SagaCompensation exercises the saga
// compensation path (P1-5): a failed provisioning step must flip to FAILED and emit
// exactly one compensation event, and must never be double-compensated.
func TestProvisioningUsecase_FailProvisioning_SagaCompensation(t *testing.T) {
	t.Run("fails an in-progress record as saga compensation", func(t *testing.T) {
		provRepo := newFakeProvisioningRepo()
		provRepo.records["prov_1"] = &provisioning.ProvisioningRecord{ProvisioningID: "prov_1", TenantID: "tn_1", Status: provisioning.StatusInProgress, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := WithSellability(NewProvisioningUsecase(provRepo, newFakeSIMRepo(), outboxRepo, &fakeTxManager{}, ordersOwnedBy("tn_1", "ord_1")), allowSellable{})

		err := uc.FailProvisioning(context.Background(), "tn_1", "prov_1", "network provider rejected activation")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := provRepo.GetByID(context.Background(), "tn_1", "prov_1")
		if stored.Status != provisioning.StatusFailed {
			t.Errorf("expected status %s, got %s", provisioning.StatusFailed, stored.Status)
		}
		if stored.FailureReason != "network provider rejected activation" {
			t.Errorf("expected failure reason recorded, got %q", stored.FailureReason)
		}
		if len(outboxRepo.messages) != 1 || outboxRepo.messages[0].EventType != "provisioning.record.failed.v1" {
			t.Errorf("expected exactly one provisioning.record.failed.v1 compensation event")
		}
	})

	t.Run("cannot double-compensate an already-activated record", func(t *testing.T) {
		provRepo := newFakeProvisioningRepo()
		provRepo.records["prov_1"] = &provisioning.ProvisioningRecord{ProvisioningID: "prov_1", TenantID: "tn_1", Status: provisioning.StatusActivated, Version: 2}
		outboxRepo := &fakeOutboxRepo{}
		uc := WithSellability(NewProvisioningUsecase(provRepo, newFakeSIMRepo(), outboxRepo, &fakeTxManager{}, ordersOwnedBy("tn_1", "ord_1")), allowSellable{})

		err := uc.FailProvisioning(context.Background(), "tn_1", "prov_1", "late failure signal")
		if !errors.Is(err, provisioning.ErrInvalidLifecycleTransition) {
			t.Fatalf("expected ErrInvalidLifecycleTransition, got %v", err)
		}
		stored, _ := provRepo.GetByID(context.Background(), "tn_1", "prov_1")
		if stored.Status != provisioning.StatusActivated {
			t.Errorf("expected record to remain ACTIVATED, got %s", stored.Status)
		}
		if provRepo.updateCalls != 0 {
			t.Errorf("expected no update call on illegal compensation attempt")
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no compensation event fired for an already-activated record")
		}
	})

	t.Run("errors when record does not exist", func(t *testing.T) {
		provRepo := newFakeProvisioningRepo()
		outboxRepo := &fakeOutboxRepo{}
		uc := WithSellability(NewProvisioningUsecase(provRepo, newFakeSIMRepo(), outboxRepo, &fakeTxManager{}, ordersOwnedBy("tn_1", "ord_1")), allowSellable{})

		err := uc.FailProvisioning(context.Background(), "tn_1", "does_not_exist", "reason")
		if err == nil {
			t.Fatalf("expected error for missing record")
		}
	})
}

func TestProvisioningUsecase_AddSIMToInventory(t *testing.T) {
	t.Run("adds a SIM and writes outbox event", func(t *testing.T) {
		simRepo := newFakeSIMRepo()
		outboxRepo := &fakeOutboxRepo{}
		uc := WithSellability(NewProvisioningUsecase(newFakeProvisioningRepo(), simRepo, outboxRepo, &fakeTxManager{}, ordersOwnedBy("tn_1", "ord_1")), allowSellable{})

		created, err := uc.AddSIMToInventory(context.Background(),
			"sim_1", "tn_1", "brand_1", "iccid_1", "", "imsi_1", "",
			sim.TypePhysical, "US", "cor_1", "trace_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if created.Status != sim.StatusInventory {
			t.Errorf("expected status %s, got %s", sim.StatusInventory, created.Status)
		}
		if len(outboxRepo.messages) != 1 || outboxRepo.messages[0].EventType != "sim.record.added_to_inventory.v1" {
			t.Errorf("expected sim.record.added_to_inventory.v1 outbox event")
		}
	})

	t.Run("rejects missing ICCID before persistence", func(t *testing.T) {
		simRepo := newFakeSIMRepo()
		outboxRepo := &fakeOutboxRepo{}
		uc := WithSellability(NewProvisioningUsecase(newFakeProvisioningRepo(), simRepo, outboxRepo, &fakeTxManager{}, ordersOwnedBy("tn_1", "ord_1")), allowSellable{})

		_, err := uc.AddSIMToInventory(context.Background(),
			"sim_1", "tn_1", "brand_1", "", "", "imsi_1", "",
			sim.TypePhysical, "US", "cor_1", "trace_1")
		if !errors.Is(err, sim.ErrMissingICCID) {
			t.Fatalf("expected ErrMissingICCID, got %v", err)
		}
		if len(simRepo.sims) != 0 {
			t.Errorf("expected no SIM persisted on validation failure")
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox message on validation failure")
		}
	})
}

func TestProvisioningUsecase_AssignSIM(t *testing.T) {
	t.Run("assigns a SIM from inventory", func(t *testing.T) {
		simRepo := newFakeSIMRepo()
		simRepo.sims["sim_1"] = &sim.SIMRecord{SIMID: "sim_1", TenantID: "tn_1", Status: sim.StatusInventory, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := WithSellability(NewProvisioningUsecase(newFakeProvisioningRepo(), simRepo, outboxRepo, &fakeTxManager{}, ordersOwnedBy("tn_1", "ord_1"), &fakeSubscriberOwnershipLookup{}), allowSellable{})

		err := uc.AssignSIM(context.Background(), "tn_1", "sim_1", "cust_1", "acc_1", "sub", "ord_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := simRepo.GetByID(context.Background(), "tn_1", "sim_1")
		if stored.Status != sim.StatusAssigned {
			t.Errorf("expected status %s, got %s", sim.StatusAssigned, stored.Status)
		}
		if stored.AssignedCustomerID != "cust_1" || stored.OrderID != "ord_1" {
			t.Errorf("expected assignment fields to be recorded")
		}
	})

	t.Run("illegal transition rejected and not persisted", func(t *testing.T) {
		simRepo := newFakeSIMRepo()
		simRepo.sims["sim_1"] = &sim.SIMRecord{SIMID: "sim_1", TenantID: "tn_1", Status: sim.StatusTerminated, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := WithSellability(NewProvisioningUsecase(newFakeProvisioningRepo(), simRepo, outboxRepo, &fakeTxManager{}, ordersOwnedBy("tn_1", "ord_1"), &fakeSubscriberOwnershipLookup{}), allowSellable{})

		err := uc.AssignSIM(context.Background(), "tn_1", "sim_1", "cust_1", "acc_1", "sub", "ord_1")
		if !errors.Is(err, sim.ErrInvalidLifecycleTransition) {
			t.Fatalf("expected ErrInvalidLifecycleTransition, got %v", err)
		}
		if simRepo.updateCalls != 0 {
			t.Errorf("expected no update call on illegal transition")
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox event on illegal transition")
		}
	})

	t.Run("errors when SIM does not exist", func(t *testing.T) {
		simRepo := newFakeSIMRepo()
		outboxRepo := &fakeOutboxRepo{}
		uc := WithSellability(NewProvisioningUsecase(newFakeProvisioningRepo(), simRepo, outboxRepo, &fakeTxManager{}, ordersOwnedBy("tn_1", "ord_1")), allowSellable{})

		err := uc.AssignSIM(context.Background(), "tn_1", "does_not_exist", "cust_1", "acc_1", "sub", "ord_1")
		if err == nil {
			t.Fatalf("expected error for missing SIM")
		}
	})
}

func TestProvisioningUsecase_ActivateSIM(t *testing.T) {
	t.Run("activates an assigned SIM", func(t *testing.T) {
		simRepo := newFakeSIMRepo()
		simRepo.sims["sim_1"] = &sim.SIMRecord{SIMID: "sim_1", TenantID: "tn_1", Status: sim.StatusAssigned, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := WithSellability(NewProvisioningUsecase(newFakeProvisioningRepo(), simRepo, outboxRepo, &fakeTxManager{}, ordersOwnedBy("tn_1", "ord_1")), allowSellable{})

		err := uc.ActivateSIM(context.Background(), "tn_1", "sim_1", "msisdn_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := simRepo.GetByID(context.Background(), "tn_1", "sim_1")
		if stored.Status != sim.StatusActivated {
			t.Errorf("expected status %s, got %s", sim.StatusActivated, stored.Status)
		}
		if stored.MSISDN != "msisdn_1" {
			t.Errorf("expected MSISDN recorded, got %s", stored.MSISDN)
		}
	})

	t.Run("illegal transition rejected", func(t *testing.T) {
		simRepo := newFakeSIMRepo()
		simRepo.sims["sim_1"] = &sim.SIMRecord{SIMID: "sim_1", TenantID: "tn_1", Status: sim.StatusInventory, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := WithSellability(NewProvisioningUsecase(newFakeProvisioningRepo(), simRepo, outboxRepo, &fakeTxManager{}, ordersOwnedBy("tn_1", "ord_1")), allowSellable{})

		err := uc.ActivateSIM(context.Background(), "tn_1", "sim_1", "msisdn_1")
		if !errors.Is(err, sim.ErrInvalidLifecycleTransition) {
			t.Fatalf("expected ErrInvalidLifecycleTransition, got %v", err)
		}
	})
}

func TestProvisioningUsecase_SuspendSIM(t *testing.T) {
	t.Run("suspends an activated SIM", func(t *testing.T) {
		simRepo := newFakeSIMRepo()
		simRepo.sims["sim_1"] = &sim.SIMRecord{SIMID: "sim_1", TenantID: "tn_1", Status: sim.StatusActivated, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := WithSellability(NewProvisioningUsecase(newFakeProvisioningRepo(), simRepo, outboxRepo, &fakeTxManager{}, ordersOwnedBy("tn_1", "ord_1")), allowSellable{})

		err := uc.SuspendSIM(context.Background(), "tn_1", "sim_1", "fraud")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := simRepo.GetByID(context.Background(), "tn_1", "sim_1")
		if stored.Status != sim.StatusSuspended {
			t.Errorf("expected status %s, got %s", sim.StatusSuspended, stored.Status)
		}
	})

	t.Run("illegal transition rejected", func(t *testing.T) {
		simRepo := newFakeSIMRepo()
		simRepo.sims["sim_1"] = &sim.SIMRecord{SIMID: "sim_1", TenantID: "tn_1", Status: sim.StatusAssigned, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := WithSellability(NewProvisioningUsecase(newFakeProvisioningRepo(), simRepo, outboxRepo, &fakeTxManager{}, ordersOwnedBy("tn_1", "ord_1")), allowSellable{})

		err := uc.SuspendSIM(context.Background(), "tn_1", "sim_1", "fraud")
		if !errors.Is(err, sim.ErrInvalidLifecycleTransition) {
			t.Fatalf("expected ErrInvalidLifecycleTransition, got %v", err)
		}
	})
}

func TestProvisioningUsecase_ReactivateSIM(t *testing.T) {
	t.Run("reactivates a suspended SIM", func(t *testing.T) {
		simRepo := newFakeSIMRepo()
		simRepo.sims["sim_1"] = &sim.SIMRecord{SIMID: "sim_1", TenantID: "tn_1", Status: sim.StatusSuspended, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := WithSellability(NewProvisioningUsecase(newFakeProvisioningRepo(), simRepo, outboxRepo, &fakeTxManager{}, ordersOwnedBy("tn_1", "ord_1")), allowSellable{})

		err := uc.ReactivateSIM(context.Background(), "tn_1", "sim_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := simRepo.GetByID(context.Background(), "tn_1", "sim_1")
		if stored.Status != sim.StatusActivated {
			t.Errorf("expected status %s, got %s", sim.StatusActivated, stored.Status)
		}
	})

	t.Run("illegal transition rejected", func(t *testing.T) {
		simRepo := newFakeSIMRepo()
		simRepo.sims["sim_1"] = &sim.SIMRecord{SIMID: "sim_1", TenantID: "tn_1", Status: sim.StatusActivated, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := WithSellability(NewProvisioningUsecase(newFakeProvisioningRepo(), simRepo, outboxRepo, &fakeTxManager{}, ordersOwnedBy("tn_1", "ord_1")), allowSellable{})

		err := uc.ReactivateSIM(context.Background(), "tn_1", "sim_1")
		if !errors.Is(err, sim.ErrInvalidLifecycleTransition) {
			t.Fatalf("expected ErrInvalidLifecycleTransition, got %v", err)
		}
	})
}

func TestProvisioningUsecase_TerminateSIM(t *testing.T) {
	t.Run("terminates an activated SIM", func(t *testing.T) {
		simRepo := newFakeSIMRepo()
		simRepo.sims["sim_1"] = &sim.SIMRecord{SIMID: "sim_1", TenantID: "tn_1", Status: sim.StatusActivated, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := WithSellability(NewProvisioningUsecase(newFakeProvisioningRepo(), simRepo, outboxRepo, &fakeTxManager{}, ordersOwnedBy("tn_1", "ord_1")), allowSellable{})

		err := uc.TerminateSIM(context.Background(), "tn_1", "sim_1", "customer churn")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := simRepo.GetByID(context.Background(), "tn_1", "sim_1")
		if stored.Status != sim.StatusTerminated {
			t.Errorf("expected status %s, got %s", sim.StatusTerminated, stored.Status)
		}
	})

	t.Run("terminal state rejects further termination", func(t *testing.T) {
		simRepo := newFakeSIMRepo()
		simRepo.sims["sim_1"] = &sim.SIMRecord{SIMID: "sim_1", TenantID: "tn_1", Status: sim.StatusTerminated, Version: 2}
		outboxRepo := &fakeOutboxRepo{}
		uc := WithSellability(NewProvisioningUsecase(newFakeProvisioningRepo(), simRepo, outboxRepo, &fakeTxManager{}, ordersOwnedBy("tn_1", "ord_1")), allowSellable{})

		err := uc.TerminateSIM(context.Background(), "tn_1", "sim_1", "customer churn")
		if !errors.Is(err, sim.ErrInvalidLifecycleTransition) {
			t.Fatalf("expected ErrInvalidLifecycleTransition, got %v", err)
		}
		if simRepo.updateCalls != 0 {
			t.Errorf("expected no update call on illegal transition")
		}
	})
}

func TestProvisioningUsecase_ReplaceSIM(t *testing.T) {
	t.Run("replaces an activated SIM", func(t *testing.T) {
		simRepo := newFakeSIMRepo()
		simRepo.sims["sim_1"] = &sim.SIMRecord{SIMID: "sim_1", TenantID: "tn_1", Status: sim.StatusActivated, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := WithSellability(NewProvisioningUsecase(newFakeProvisioningRepo(), simRepo, outboxRepo, &fakeTxManager{}, ordersOwnedBy("tn_1", "ord_1")), allowSellable{})

		err := uc.ReplaceSIM(context.Background(), "tn_1", "sim_1", "damaged SIM")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := simRepo.GetByID(context.Background(), "tn_1", "sim_1")
		if stored.Status != sim.StatusReplaced {
			t.Errorf("expected status %s, got %s", sim.StatusReplaced, stored.Status)
		}
	})

	t.Run("illegal transition from inventory rejected", func(t *testing.T) {
		simRepo := newFakeSIMRepo()
		simRepo.sims["sim_1"] = &sim.SIMRecord{SIMID: "sim_1", TenantID: "tn_1", Status: sim.StatusInventory, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := WithSellability(NewProvisioningUsecase(newFakeProvisioningRepo(), simRepo, outboxRepo, &fakeTxManager{}, ordersOwnedBy("tn_1", "ord_1")), allowSellable{})

		err := uc.ReplaceSIM(context.Background(), "tn_1", "sim_1", "damaged SIM")
		if !errors.Is(err, sim.ErrInvalidLifecycleTransition) {
			t.Fatalf("expected ErrInvalidLifecycleTransition, got %v", err)
		}
		if simRepo.updateCalls != 0 {
			t.Errorf("expected no update call on illegal transition")
		}
	})
}

func TestProvisioningUsecase_GetProvisioningRecord(t *testing.T) {
	t.Run("returns persisted record", func(t *testing.T) {
		provRepo := newFakeProvisioningRepo()
		provRepo.records["prov_1"] = &provisioning.ProvisioningRecord{ProvisioningID: "prov_1", TenantID: "tn_1"}
		uc := WithSellability(NewProvisioningUsecase(provRepo, newFakeSIMRepo(), &fakeOutboxRepo{}, &fakeTxManager{}, ordersOwnedBy("tn_1", "ord_1")), allowSellable{})

		got, err := uc.GetProvisioningRecord(context.Background(), "tn_1", "prov_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.ProvisioningID != "prov_1" {
			t.Errorf("expected prov_1, got %s", got.ProvisioningID)
		}
	})

	t.Run("repository failure propagates", func(t *testing.T) {
		provRepo := newFakeProvisioningRepo()
		provRepo.getErr = errors.New("db unavailable")
		uc := WithSellability(NewProvisioningUsecase(provRepo, newFakeSIMRepo(), &fakeOutboxRepo{}, &fakeTxManager{}, ordersOwnedBy("tn_1", "ord_1")), allowSellable{})

		_, err := uc.GetProvisioningRecord(context.Background(), "tn_1", "prov_1")
		if err == nil {
			t.Fatalf("expected error from repository failure")
		}
	})
}

func TestProvisioningUsecase_GetProvisioningByOrder(t *testing.T) {
	provRepo := newFakeProvisioningRepo()
	provRepo.records["prov_1"] = &provisioning.ProvisioningRecord{ProvisioningID: "prov_1", TenantID: "tn_1", OrderID: "ord_1"}
	uc := WithSellability(NewProvisioningUsecase(provRepo, newFakeSIMRepo(), &fakeOutboxRepo{}, &fakeTxManager{}, ordersOwnedBy("tn_1", "ord_1")), allowSellable{})

	got, err := uc.GetProvisioningByOrder(context.Background(), "tn_1", "ord_1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got == nil || got.ProvisioningID != "prov_1" {
		t.Errorf("expected prov_1 for order ord_1")
	}
}

func TestProvisioningUsecase_ListProvisioningByCustomer(t *testing.T) {
	provRepo := newFakeProvisioningRepo()
	provRepo.records["prov_1"] = &provisioning.ProvisioningRecord{ProvisioningID: "prov_1", TenantID: "tn_1", CustomerID: "cust_1"}
	provRepo.records["prov_2"] = &provisioning.ProvisioningRecord{ProvisioningID: "prov_2", TenantID: "tn_1", CustomerID: "cust_2"}
	uc := WithSellability(NewProvisioningUsecase(provRepo, newFakeSIMRepo(), &fakeOutboxRepo{}, &fakeTxManager{}, ordersOwnedBy("tn_1", "ord_1")), allowSellable{})

	got, err := uc.ListProvisioningByCustomer(context.Background(), "tn_1", "cust_1", 10, 0)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("expected 1 record, got %d", len(got))
	}
}

func TestProvisioningUsecase_GetSIM(t *testing.T) {
	simRepo := newFakeSIMRepo()
	simRepo.sims["sim_1"] = &sim.SIMRecord{SIMID: "sim_1", TenantID: "tn_1"}
	uc := WithSellability(NewProvisioningUsecase(newFakeProvisioningRepo(), simRepo, &fakeOutboxRepo{}, &fakeTxManager{}, ordersOwnedBy("tn_1", "ord_1")), allowSellable{})

	got, err := uc.GetSIM(context.Background(), "tn_1", "sim_1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.SIMID != "sim_1" {
		t.Errorf("expected sim_1, got %s", got.SIMID)
	}
}

func TestProvisioningUsecase_GetSIMByICCID(t *testing.T) {
	simRepo := newFakeSIMRepo()
	simRepo.sims["sim_1"] = &sim.SIMRecord{SIMID: "sim_1", TenantID: "tn_1", ICCID: "iccid_1"}
	uc := WithSellability(NewProvisioningUsecase(newFakeProvisioningRepo(), simRepo, &fakeOutboxRepo{}, &fakeTxManager{}, ordersOwnedBy("tn_1", "ord_1")), allowSellable{})

	got, err := uc.GetSIMByICCID(context.Background(), "tn_1", "iccid_1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got == nil || got.SIMID != "sim_1" {
		t.Errorf("expected sim_1 for ICCID iccid_1")
	}
}

func TestProvisioningUsecase_ListSIMsByCustomer(t *testing.T) {
	simRepo := newFakeSIMRepo()
	simRepo.sims["sim_1"] = &sim.SIMRecord{SIMID: "sim_1", TenantID: "tn_1", AssignedCustomerID: "cust_1"}
	simRepo.sims["sim_2"] = &sim.SIMRecord{SIMID: "sim_2", TenantID: "tn_1", AssignedCustomerID: "cust_2"}
	uc := WithSellability(NewProvisioningUsecase(newFakeProvisioningRepo(), simRepo, &fakeOutboxRepo{}, &fakeTxManager{}, ordersOwnedBy("tn_1", "ord_1")), allowSellable{})

	got, err := uc.ListSIMsByCustomer(context.Background(), "tn_1", "cust_1", 10, 0)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("expected 1 SIM, got %d", len(got))
	}
}

// TestProvisioningUsecase_SagaCrossAggregate_NoPartialStateOnFailure demonstrates
// the P1-5 saga-compensation guarantee at the boundary between the two aggregates
// this usecase orchestrates (ProvisioningRecord and SIMRecord). A saga driving
// order fulfilment creates a provisioning record, then attempts to assign a SIM;
// if the SIM assignment step fails, the provisioning record must be left exactly
// as the prior step committed it (IN_PROGRESS) — untouched by the failed SIM step —
// so the saga orchestrator can later drive an explicit FailProvisioning compensation
// rather than discovering silently corrupted state.
func TestProvisioningUsecase_SagaCrossAggregate_NoPartialStateOnFailure(t *testing.T) {
	provRepo := newFakeProvisioningRepo()
	provRepo.records["prov_1"] = &provisioning.ProvisioningRecord{ProvisioningID: "prov_1", TenantID: "tn_1", OrderID: "ord_1", Status: provisioning.StatusInProgress, Version: 2}
	simRepo := newFakeSIMRepo()
	simRepo.updateErr = errors.New("sim repository unavailable")
	simRepo.sims["sim_1"] = &sim.SIMRecord{SIMID: "sim_1", TenantID: "tn_1", Status: sim.StatusInventory, Version: 1}
	outboxRepo := &fakeOutboxRepo{}
	uc := WithSellability(NewProvisioningUsecase(provRepo, simRepo, outboxRepo, &fakeTxManager{}, ordersOwnedBy("tn_1", "ord_1"), &fakeSubscriberOwnershipLookup{}), allowSellable{})

	// Step 1 (already committed by a prior saga activity): provisioning is IN_PROGRESS.
	// Step 2: SIM assignment fails at the repository.
	err := uc.AssignSIM(context.Background(), "tn_1", "sim_1", "cust_1", "acc_1", "sub", "ord_1")
	if err == nil {
		t.Fatalf("expected AssignSIM to fail")
	}
	// The failure must be the repository's, reached after ownership validation
	// passed. A validation rejection would also fail, but never call Update.
	if !errors.Is(err, simRepo.updateErr) {
		t.Fatalf("expected the SIM repository update error, got %v", err)
	}
	if simRepo.updateCalls != 1 {
		t.Fatalf("expected exactly one SIM repository update attempt, got %d", simRepo.updateCalls)
	}

	// The provisioning record committed by the earlier step must be untouched.
	provStored, _ := provRepo.GetByID(context.Background(), "tn_1", "prov_1")
	if provStored.Status != provisioning.StatusInProgress {
		t.Errorf("expected provisioning record to remain IN_PROGRESS after downstream SIM failure, got %s", provStored.Status)
	}

	// No outbox event should have been emitted for the failed SIM step.
	if len(outboxRepo.messages) != 0 {
		t.Errorf("expected no outbox event for the failed SIM assignment step, got %d", len(outboxRepo.messages))
	}

	// The saga can now drive an explicit compensating FailProvisioning call.
	if err := uc.FailProvisioning(context.Background(), "tn_1", "prov_1", "sim assignment failed"); err != nil {
		t.Fatalf("expected compensating FailProvisioning to succeed: %v", err)
	}
	provStored, _ = provRepo.GetByID(context.Background(), "tn_1", "prov_1")
	if provStored.Status != provisioning.StatusFailed {
		t.Errorf("expected provisioning record to be FAILED after compensation, got %s", provStored.Status)
	}
	if len(outboxRepo.messages) != 1 || outboxRepo.messages[0].EventType != "provisioning.record.failed.v1" {
		t.Errorf("expected exactly one provisioning.record.failed.v1 compensation event")
	}
}

func TestHoldersCleansWhatItLooksFor(t *testing.T) {
	uc := NewProvisioningUsecase(newFakeProvisioningRepo(), newFakeSIMRepo(), &fakeOutboxRepo{}, &fakeTxManager{}, nil)
	for in, want := range map[[2]string]string{
		{"PHONE", "+1 (646) 555-0100"}: "PHONE 16465550100", {"SIM", "8901 2401"}: "SIM 89012401", {"ORDER", " web-1 "}: "ORDER web-1",
		{"SIM", "abc"}: "", {"BILL", "1"}: "", {"ORDER", ""}: "",
	} {
		got, err := uc.Holders(context.Background(), "tn_1", in[0], in[1])
		if want == "" && !errors.Is(err, ErrHolderLookup) || want != "" && (err != nil || got[0] != want) {
			t.Errorf("%v: %v, %v", in, got, err)
		}
	}
}
