package recurring

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
)

func (b *bench) writeOffRule(s dom.WriteOffSettings) {
	b.t.Helper()
	s.TenantID, s.UpdatedBy, s.Reason = b.tenant, "owner", "test"
	_, err := b.SaveWriteOffSettings(b.ctx, s, false)
	b.must(err)
}

// ZN-CLO-61-DEC-001 section 6: nobody until the tenant chooses, then its own
// staff by its rule, and the platform's super admin only with its permission.
func TestDBWriteOffIsTheTenantsChoice(t *testing.T) {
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

	off := func(tenant, actor string, super bool) error {
		_, err := b.WriteOff(b.ctx, tenant, inv.InvoiceID, uuid.NewString(), 100, "why", actor, super)
		return err
	}
	refused("staff, nothing chosen", off(b.tenant, "clerk", false), dom.ErrWriteOffsOff)
	refused("super admin, nothing chosen", off(b.tenant, "admin", true), dom.ErrWriteOffsOff)
	allow := dom.WriteOffSettings{TenantID: b.tenant, ApprovalMode: dom.DualControl, SuperAdminAllowed: true, UpdatedBy: "admin", Reason: "mine"}
	_, err := b.SaveWriteOffSettings(b.ctx, allow, true)
	refused("a super admin permits themselves", err, dom.ErrTenantOwnDecision)

	b.writeOffRule(dom.WriteOffSettings{ApprovalMode: dom.DualControl})
	refused("super admin, not permitted", off(b.tenant, "admin", true), dom.ErrSuperAdminBarred)
	w := ask(500)
	if w.Status != dom.WriteOffPending || b.bill1(account, 2).PaymentStatus != dom.Unpaid {
		t.Fatalf("not left waiting: %+v", w)
	}
	refused("super admin approves, not permitted", decide(w, true, "admin", true), dom.ErrSuperAdminBarred)
	refused("super admin rejects, not permitted", decide(w, false, "admin", true), dom.ErrSuperAdminBarred)
	_, err = b.WriteOff(b.ctx, b.tenant, inv.InvoiceID, uuid.NewString(), 500, "again", "clerk", false)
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
	b.writeOffRule(dom.WriteOffSettings{ApprovalMode: dom.SingleAuthorized})
	refused("own approval after the rule changed", decide(w, true, "clerk", false), dom.ErrSelfApproval)
	b.must(decide(w, true, "finance", false))
	if got := b.bill1(account, 2); got.PaymentStatus != dom.PartlyPaid {
		t.Fatalf("after approval: %s", got.PaymentStatus)
	}

	until := b.now.Add(time.Hour)
	b.writeOffRule(dom.WriteOffSettings{ApprovalMode: dom.SingleAuthorized, SuperAdminAllowed: true, SuperAdminUntil: &until})
	b.must(off(b.tenant, "admin", true))
	b.now = until
	refused("super admin, permission ended", off(b.tenant, "admin", true), dom.ErrSuperAdminBarred)
	if w = ask(0); w.Status != dom.WriteOffPosted || w.Amount != 1400 || w.ApprovalMode != dom.SingleAuthorized || b.bill1(account, 2).PaymentStatus != dom.WrittenOff {
		t.Fatalf("the tenant's choice was not followed: %+v", w)
	}
	if other, err := b.WriteOffSettings(b.ctx, uuid.NewString()); err != nil || other.ApprovalMode != "" {
		t.Fatalf("one tenant's choice reached another: %+v %v", other, err)
	}
	list, err := b.WriteOffs(b.ctx, b.tenant, inv.InvoiceID, "", 50, 0)
	b.must(err)
	if len(list) != 5 || list[0].ID != w.ID || list[0].RequestedBy != "clerk" {
		t.Fatalf("history: %+v", list)
	}
}
