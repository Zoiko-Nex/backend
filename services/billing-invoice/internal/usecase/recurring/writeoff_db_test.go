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
		w, err := b.WriteOff(b.ctx, WriteOffRequest{TenantID: b.tenant, InvoiceID: inv.InvoiceID, Reference: uuid.NewString(), Amount: amount, Reason: "uncollectible", Actor: "clerk", SuperAdmin: false})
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
		_, err := b.WriteOff(b.ctx, WriteOffRequest{TenantID: tenant, InvoiceID: inv.InvoiceID, Reference: uuid.NewString(), Amount: 100, Reason: "why", Actor: actor, SuperAdmin: super})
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
	_, err = b.WriteOff(b.ctx, WriteOffRequest{TenantID: b.tenant, InvoiceID: inv.InvoiceID, Reference: uuid.NewString(), Amount: 500, Reason: "again", Actor: "clerk", SuperAdmin: false})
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
	list, err := b.WriteOffs(b.ctx, b.tenant, dom.WriteOffFilter{InvoiceID: inv.InvoiceID, Limit: 50})
	b.must(err)
	if len(list) != 5 || list[0].ID != w.ID || list[0].RequestedBy != "clerk" {
		t.Fatalf("history: %+v", list)
	}
	day := list[0].AccountingDate
	for from, want := range map[string]int{day: 5, "2999-01-01": 0} {
		if list, err = b.WriteOffs(b.ctx, b.tenant, dom.WriteOffFilter{From: from, Limit: 50}); err != nil || len(list) != want {
			t.Fatalf("from %s: %d, %v", from, len(list), err)
		}
	}
	_, err = b.WriteOffs(b.ctx, b.tenant, dom.WriteOffFilter{To: "soon", Limit: 50})
	refused("a date that is not one", err, dom.ErrInvalid)

	owes, err := b.BillBalance(b.ctx, b.tenant, inv.InvoiceID)
	b.must(err)
	if owes.Due != inv.TotalMinorUnits || owes.Settled != 200 || owes.WrittenOff != inv.TotalMinorUnits-200 || owes.Owed != 0 ||
		owes.PaymentStatus != dom.WrittenOff || owes.Disputed == nil || *owes.Disputed {
		t.Fatalf("balance: %+v", owes)
	}
	_, err = b.BillBalance(b.ctx, uuid.NewString(), inv.InvoiceID)
	refused("another tenant's bill", err, dom.ErrNotFound)
	found, err := b.Invoices.ListInvoices(b.ctx, b.tenant, "", inv.InvoiceNumber, 10, 0)
	b.must(err)
	if len(found) != 1 || found[0].InvoiceID != inv.InvoiceID {
		t.Fatalf("by number: %+v", found)
	}
}

// A wrong write-off is undone by a linked entry, never edited, and nothing is
// entered in a month the tenant has closed.
func TestDBWriteOffCorrection(t *testing.T) {
	b := newBench(t, true)
	account := uuid.NewString()
	b.plan(b.product(2000), account, uuid.NewString())
	b.bill(2)
	inv := b.bill1(account, 2)
	b.now = time.Date(2027, 3, 10, 17, 0, 0, 0, time.UTC)
	request := func(amount int64, date string) WriteOffRequest {
		return WriteOffRequest{TenantID: b.tenant, InvoiceID: inv.InvoiceID, Reference: uuid.NewString(), Amount: amount,
			AccountingDate: date, Reason: "r", Actor: "clerk"}
	}
	owes := func(status string, amount int64) {
		t.Helper()
		got, err := b.Repo.LockBalance(b.ctx, b.tenant, inv.InvoiceID)
		b.must(err)
		if now := b.bill1(account, 2).PaymentStatus; now != status || got.Outstanding() != amount {
			t.Fatalf("bill %s owing %d, want %s owing %d", now, got.Outstanding(), status, amount)
		}
	}
	b.writeOffRule(dom.WriteOffSettings{ApprovalMode: dom.SingleAuthorized})

	b.closed = "2027-02"
	_, err := b.WriteOff(b.ctx, request(0, "2027-02-28"))
	b.wants("in a closed month", err, dom.ErrPeriodClosed)
	for _, date := range []string{"2027-03-11", "2027-01-31", "soon"} {
		_, err = b.WriteOff(b.ctx, request(0, date))
		b.wants("dated "+date, err, dom.ErrInvalid)
	}
	b.booksDown = true
	_, err = b.WriteOff(b.ctx, request(0, ""))
	b.wants("the books do not answer", err, dom.ErrUnchecked)
	b.booksDown = false
	owes(dom.Unpaid, 2200)

	wrong, err := b.WriteOff(b.ctx, request(0, ""))
	b.must(err)
	if wrong.AccountingDate != "2027-03-10" {
		t.Fatalf("dated %s", wrong.AccountingDate)
	}
	owes(dom.WrittenOff, 0)

	// The tenant now wants two people, so a correction waits for the second.
	b.writeOffRule(dom.WriteOffSettings{ApprovalMode: dom.DualControl})
	_, err = b.CorrectWriteOff(b.ctx, wrong.ID, WriteOffRequest{TenantID: uuid.NewString(), Reference: "k", Reason: "r", Actor: "clerk"})
	b.wants("another tenant", err, dom.ErrNotFound)
	b.now = b.now.AddDate(0, 0, 5)
	fix, err := b.CorrectWriteOff(b.ctx, wrong.ID, request(1, ""))
	b.must(err)
	if fix.Status != dom.WriteOffPending || fix.Amount != 2200 || fix.Corrects != wrong.ID {
		t.Fatalf("%+v", fix)
	}
	owes(dom.WrittenOff, 0)
	_, err = b.CorrectWriteOff(b.ctx, wrong.ID, request(0, ""))
	b.wants("corrected twice", err, dom.ErrConflict)
	_, err = b.DecideWriteOff(b.ctx, b.tenant, fix.ID, true, "", "clerk", false)
	b.wants("own approval", err, dom.ErrSelfApproval)
	b.closed = "2027-03" // closed while it waits
	_, err = b.DecideWriteOff(b.ctx, b.tenant, fix.ID, true, "", "finance", false)
	b.wants("approved into a closed month", err, dom.ErrPeriodClosed)
	b.closed = ""
	_, err = b.DecideWriteOff(b.ctx, b.tenant, fix.ID, true, "", "finance", false)
	b.must(err)
	owes(dom.Unpaid, 2200)
	_, err = b.CorrectWriteOff(b.ctx, fix.ID, request(0, ""))
	b.wants("correcting a correction", err, dom.ErrConflict)
	_, err = b.CorrectWriteOff(b.ctx, wrong.ID, request(0, ""))
	b.wants("corrected again", err, dom.ErrConflict)

	// The first entry stays, and lateness starts again.
	list, err := b.WriteOffs(b.ctx, b.tenant, dom.WriteOffFilter{InvoiceID: inv.InvoiceID, Status: dom.WriteOffPosted, Limit: 50})
	b.must(err)
	if len(list) != 2 || list[1].ID != wrong.ID || list[1].Amount != 2200 {
		t.Fatalf("history: %+v", list)
	}
	_, _, due, err := b.overdue(b.ctx, b.tenant, inv.InvoiceID)
	b.must(err)
	unpaid, err := b.UnpaidBills(b.ctx, b.tenant, inv.BrandID, inv.InvoiceID, "")
	b.must(err)
	if due.Format(time.DateOnly) != "2027-03-15" || len(unpaid) != 1 || !unpaid[0].IssuedAt.Equal(b.now) {
		t.Fatalf("late from %s, unpaid %+v", due, unpaid)
	}

	b.must(b.Settle(b.ctx, b.tenant, inv.InvoiceID, uuid.NewString(), uuid.NewString(), 2200, "USD", b.now))
	owes(dom.Paid, 0)
}
