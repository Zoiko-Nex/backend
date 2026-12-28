package recurring

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
)

// A tenant's own staff: a second person until the tenant chooses otherwise.
func TestDBWriteOffSecondPersonIsTheTenantsChoice(t *testing.T) {
	b := newBench(t, true)
	account := uuid.NewString()
	b.plan(b.product(2000), account, uuid.NewString())
	b.bill(2)
	inv := b.bill1(account, 2)
	ask := func(amount int64) *dom.WriteOff {
		t.Helper()
		w, err := b.WriteOff(b.ctx, b.tenant, inv.InvoiceID, uuid.NewString(), amount, "uncollectible", "clerk", false)
		b.must(err)
		return w
	}
	decide := func(w *dom.WriteOff, approve bool, actor string, super bool) error {
		_, err := b.DecideWriteOff(b.ctx, b.tenant, w.ID, approve, "note", actor, super)
		return err
	}
	refused := func(what string, err, want error) {
		t.Helper()
		if !errors.Is(err, want) {
			t.Fatalf("%s: %v, want %v", what, err, want)
		}
	}

	w := ask(500)
	if w.Status != dom.WriteOffPending || b.bill1(account, 2).PaymentStatus != dom.Unpaid {
		t.Fatalf("not left waiting: %+v", w)
	}
	_, err := b.WriteOff(b.ctx, b.tenant, inv.InvoiceID, uuid.NewString(), 500, "again", "clerk", false)
	refused("a second request", err, dom.ErrConflict)
	refused("own approval", decide(w, true, "Clerk", false), dom.ErrSelfApproval)
	_, err = b.DecideWriteOff(b.ctx, uuid.NewString(), w.ID, true, "", "finance", false)
	refused("another tenant", err, dom.ErrNotFound)
	b.must(decide(w, false, "finance", false))
	refused("approving a rejected one", decide(w, true, "finance", false), dom.ErrConflict)
	if b.bill1(account, 2).PaymentStatus != dom.Unpaid {
		t.Fatal("a rejected write-off changed the bill")
	}

	// The customer pays part while it waits: the amount is checked again.
	w = ask(0)
	b.must(b.Settle(b.ctx, b.tenant, inv.InvoiceID, uuid.NewString(), uuid.NewString(), 200, "USD", b.now))
	refused("more than is still owed", decide(w, true, "finance", false), dom.ErrConflict)
	b.must(decide(w, false, "finance", false))
	w = ask(500)
	b.must(decide(w, true, "finance", false))
	if got := b.bill1(account, 2); got.PaymentStatus != dom.PartlyPaid {
		t.Fatalf("after approval: %s", got.PaymentStatus)
	}

	_, err = b.SaveWriteOffSettings(b.ctx, dom.WriteOffSettings{TenantID: b.tenant, UpdatedBy: "owner", Reason: "small team"})
	b.must(err)
	if w = ask(0); w.Status != dom.WriteOffPosted || w.Amount != 1500 || b.bill1(account, 2).PaymentStatus != dom.WrittenOff {
		t.Fatalf("the tenant's choice was not followed: %+v", w)
	}
	if other, err := b.WriteOffSettings(b.ctx, uuid.NewString()); err != nil || !other.SecondPersonRequired {
		t.Fatalf("one tenant's choice reached another: %+v %v", other, err)
	}
	list, err := b.WriteOffs(b.ctx, b.tenant, inv.InvoiceID, "", 50, 0)
	b.must(err)
	if len(list) != 4 || list[0].ID != w.ID || list[0].RequestedBy != "clerk" {
		t.Fatalf("history: %+v", list)
	}
}
