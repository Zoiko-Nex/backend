// Package lineadoption takes lines that were live at the carrier before
// ZoikoNex into our records (issue #193): stage the carrier's daily report,
// read the carrier's record of every line, let staff say whose each one is,
// then record all of them at once. The carrier is only ever read.
package lineadoption

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/zoiko/zoikonex/packages/platform/evidenceclient"

	dom "zoikonex/order-management-provisioning/internal/domain/lineadoption"
	"zoikonex/order-management-provisioning/internal/domain/outbox"
	"zoikonex/order-management-provisioning/internal/domain/sim"
	pgstore "zoikonex/order-management-provisioning/internal/repository/postgres"
)

// CarrierLine is the carrier's own record of a line, found by its ICCID.
type CarrierLine struct {
	State, MSISDNLast4, PlanReference string
	NotFound                          bool
}

// Carrier reads a line at the carrier; it changes nothing there.
type Carrier interface {
	Configured(tenantID, brandID string) bool
	ReadLine(ctx context.Context, tenantID, brandID, iccid string) (*CarrierLine, error)
}

// Owner is an account and the customer it belongs to.
type Owner struct {
	AccountID, CustomerID, Jurisdiction, Region string
}

// Accounts reads an account of the caller's tenant and the given brand.
type Accounts interface {
	AccountOwner(ctx context.Context, tenantID, brandID, accountID string) (*Owner, error)
}

// Billing tells which of an account's lines have ever had a monthly plan.
type Billing interface {
	PlanLines(ctx context.Context, accountID string) ([]string, error)
}

type Deps struct {
	Repo     dom.Repository
	Carrier  Carrier
	Accounts Accounts
	Billing  Billing
	Evidence evidenceclient.Client
	Outbox   outbox.OutboxRepository
	Tx       pgstore.TxManager
	Now      func() time.Time
}

const (
	service = "order-management-provisioning"
	// One request reads this many lines, within the server's answer time.
	checkLines    = 12
	checkAtOnce   = 4
	checkDeadline = 7 * time.Second
)

type Usecase struct{ Deps }

func New(d Deps) *Usecase {
	if d.Now == nil {
		d.Now = time.Now
	}
	return &Usecase{d}
}

// Who is the caller.
type Who struct{ TenantID, BrandID, Actor string }

// Detail is a batch with its lines.
type Detail struct {
	*dom.Batch
	Lines []dom.Row `json:"lines"`
}

// Report is the carrier's daily line report, as the Integration Ecosystem
// gives it.
type Report struct {
	SourceAccount string `json:"source_account"`
	LineReport    struct {
		Path   string `json:"path"`
		Date   string `json:"report_date"`
		SHA256 string `json:"sha256"`
	} `json:"line_report"`
	Lines []dom.ReportLine `json:"lines"`
}

// Stage records a report for review. The same report again gives the batch
// under review; a newer one takes its place and keeps what staff said.
func (u *Usecase) Stage(ctx context.Context, w Who, in Report) (*Detail, error) {
	b := &dom.Batch{TenantID: w.TenantID, BrandID: w.BrandID, SourceAccount: strings.TrimSpace(in.SourceAccount), ReportPath: in.LineReport.Path,
		ReportDate: in.LineReport.Date, ReportSHA256: strings.ToLower(in.LineReport.SHA256), CreatedBy: w.Actor}
	if err := errors.Join(b.Validate(len(in.Lines)), b.Fresh(u.Now())); err != nil {
		return nil, err
	}
	rows := make([]dom.Row, len(in.Lines))
	iccids := make([]string, len(in.Lines))
	for i, l := range in.Lines {
		rows[i] = dom.Row{Number: i + 1, ReportLine: l.Clean()}
		iccids[i] = rows[i].ICCID
	}
	var out *Detail
	err := u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		last, err := u.Repo.Latest(ctx, w.TenantID, w.BrandID, true)
		if err != nil {
			return err
		}
		var before []dom.Row
		if last != nil {
			if last.Status == dom.Staged && last.ReportSHA256 == b.ReportSHA256 {
				out, err = u.read(ctx, last)
				return err
			}
			if last.ReportDate > b.ReportDate {
				return dom.Conflict("a newer report, of %s, was already read", last.ReportDate)
			}
			if before, err = u.Repo.Rows(ctx, last); err != nil {
				return err
			}
			if last.Status == dom.Staged {
				last.Status = dom.Replaced
				if err := u.Repo.Save(ctx, last, nil, w.Actor); err != nil {
					return err
				}
			}
		}
		types, err := u.Repo.SIMTypes(ctx, w.TenantID, w.BrandID, iccids)
		if err != nil {
			return err
		}
		if err := u.Repo.Create(ctx, b, rows); err != nil {
			return err
		}
		if last != nil {
			b.Compare(before, rows)
		}
		known := map[string]dom.Row{}
		for _, r := range before {
			known[r.ICCID] = r
		}
		stored, err := u.Repo.Rows(ctx, b)
		if err != nil {
			return err
		}
		was := slices.Clone(stored)
		for i := range stored {
			stored[i].SIMType = types[stored[i].ICCID]
			stored[i].CarryOver(known[stored[i].ICCID])
		}
		if out, err = u.save(ctx, w, b, was, stored); err != nil {
			return err
		}
		return u.emit(ctx, b, dom.EventBatchStaged)
	})
	return out, err
}

// settle decides every line again from what is known now.
func (u *Usecase) settle(ctx context.Context, b *dom.Batch, rows []dom.Row) (err error) {
	plans, err := u.Repo.Products(ctx, b.TenantID, b.BrandID)
	if err != nil {
		return err
	}
	dom.MarkDuplicates(rows)
	for i := range rows {
		r := &rows[i]
		r.Products = plans[r.PlanReference]
		// A choice kept from an earlier report waits for the carrier's answer.
		if r.PlanReference != "" && !slices.Contains(r.Products, r.ProductID) {
			r.ProductID = ""
		}
		if len(r.Products) == 1 {
			r.ProductID = r.Products[0]
		}
		r.Evaluate()
	}
	b.Count(rows, u.Now())
	b.NotOnReport, err = u.Repo.NotOnReport(ctx, b)
	return err
}

// save settles the batch and writes it with the lines that changed.
func (u *Usecase) save(ctx context.Context, w Who, b *dom.Batch, was, rows []dom.Row) (*Detail, error) {
	if err := u.settle(ctx, b, rows); err != nil {
		return nil, err
	}
	var changed []dom.Row
	for i := range rows {
		if !reflect.DeepEqual(was[i], rows[i]) {
			changed = append(changed, rows[i])
		}
	}
	if err := u.Repo.Save(ctx, b, changed, w.Actor); err != nil {
		return nil, err
	}
	return &Detail{b, rows}, nil
}

func (u *Usecase) read(ctx context.Context, b *dom.Batch) (*Detail, error) {
	rows, err := u.Repo.Rows(ctx, b)
	if err != nil {
		return nil, err
	}
	if b.Status == dom.Staged {
		err = u.settle(ctx, b, rows)
	}
	return &Detail{b, rows}, err
}

func (u *Usecase) batch(ctx context.Context, w Who, id string, lock bool) (*dom.Batch, error) {
	b, err := u.Repo.Get(ctx, w.TenantID, w.BrandID, id, lock)
	if err == nil && b == nil {
		err = dom.ErrNotFound
	}
	return b, err
}

func (u *Usecase) Get(ctx context.Context, w Who, id string) (*Detail, error) {
	b, err := u.batch(ctx, w, id, false)
	if err != nil {
		return nil, err
	}
	return u.read(ctx, b)
}

func (u *Usecase) List(ctx context.Context, w Who) ([]dom.Batch, error) {
	return u.Repo.List(ctx, w.TenantID, w.BrandID, 50)
}

// change locks a batch under review and applies fn to its lines.
func (u *Usecase) change(ctx context.Context, w Who, id string, fn func(ctx context.Context, b *dom.Batch, rows []dom.Row) error) (*Detail, error) {
	var out *Detail
	err := u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		b, err := u.batch(ctx, w, id, true)
		if err != nil {
			return err
		}
		if b.Status != dom.Staged {
			return dom.Conflict("this report is no longer under review")
		}
		rows, err := u.Repo.Rows(ctx, b)
		if err != nil {
			return err
		}
		was := slices.Clone(rows)
		if err := fn(ctx, b, rows); err != nil {
			return err
		}
		out, err = u.save(ctx, w, b, was, rows)
		return err
	})
	return out, err
}

// Check reads the carrier's record of the next lines that need it, or of one
// line again. Call it until to_check is 0.
func (u *Usecase) Check(ctx context.Context, w Who, id, rowID string) (*Detail, error) {
	d, err := u.Get(ctx, w, id)
	if err != nil {
		return nil, err
	}
	if d.Status != dom.Staged {
		return nil, dom.Conflict("this report is no longer under review")
	}
	if !u.Carrier.Configured(w.TenantID, w.BrandID) {
		return nil, dom.ErrUnavailable
	}
	var due []dom.Row
	for _, r := range d.Lines {
		if len(due) < checkLines && (r.ID == rowID || rowID == "" && r.NeedsCheck(u.Now())) {
			due = append(due, r)
		}
	}
	if len(due) == 0 {
		return d, nil
	}
	found, readErr := u.readLines(ctx, w, due)
	if len(found) == 0 {
		return nil, readErr
	}
	now := u.Now().UTC().Truncate(time.Microsecond)
	return u.change(ctx, w, id, func(_ context.Context, _ *dom.Batch, rows []dom.Row) error {
		for i := range rows {
			l, ok := found[rows[i].ID]
			if !ok {
				continue
			}
			rows[i].CheckedAt, rows[i].CarrierState, rows[i].CarrierLast4 = &now, l.State, l.MSISDNLast4
			if l.NotFound {
				rows[i].CarrierState = dom.CarrierNotFound
			}
			rows[i].PlanReference = l.PlanReference
		}
		return nil
	})
}

func (u *Usecase) readLines(ctx context.Context, w Who, due []dom.Row) (map[string]*CarrierLine, error) {
	ctx, cancel := context.WithTimeout(ctx, checkDeadline)
	defer cancel()
	var (
		mu     sync.Mutex
		wg     sync.WaitGroup
		failed error
		found  = map[string]*CarrierLine{}
		slots  = make(chan struct{}, checkAtOnce)
	)
	for _, r := range due {
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			l, err := u.Carrier.ReadLine(ctx, w.TenantID, w.BrandID, r.ICCID)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				failed = err
				return
			}
			found[r.ID] = l
		}()
	}
	wg.Wait()
	return found, failed
}

// Set is what staff say about some lines: their owner, what could not be told
// from the carrier, or why a line is left out.
type Set struct {
	RowIDs    []string `json:"row_ids"`
	AccountID string   `json:"account_id"`
	ProductID string   `json:"product_id"`
	SIMType   string   `json:"sim_type"`
	Answer    string   `json:"answer"`
}

func (s *Set) validate() error {
	s.Answer = strings.TrimSpace(s.Answer)
	switch {
	case len(s.RowIDs) == 0:
		return dom.Invalid("row_ids is required")
	case s.AccountID == "" && s.ProductID == "" && s.SIMType == "" && s.Answer == "":
		return dom.Invalid("give account_id, product_id, sim_type or answer")
	case s.AccountID != "" && uuid.Validate(s.AccountID) != nil, s.ProductID != "" && uuid.Validate(s.ProductID) != nil:
		return dom.Invalid("account_id and product_id must be UUIDs")
	case s.SIMType != "" && s.SIMType != sim.TypePhysical && s.SIMType != sim.TypeESIM:
		return dom.Invalid("sim_type must be PHYSICAL or ESIM")
	case len(s.Answer) > 1000:
		return dom.Invalid("answer has up to 1000 letters")
	}
	return nil
}

func (u *Usecase) SetLines(ctx context.Context, w Who, id string, s Set) (*Detail, error) {
	if err := s.validate(); err != nil {
		return nil, err
	}
	var owner *Owner
	if s.AccountID != "" {
		var err error
		if owner, err = u.Accounts.AccountOwner(ctx, w.TenantID, w.BrandID, s.AccountID); err != nil {
			return nil, err
		}
	}
	return u.change(ctx, w, id, func(ctx context.Context, b *dom.Batch, rows []dom.Row) error {
		plans, err := u.Repo.Products(ctx, b.TenantID, b.BrandID)
		if err != nil {
			return err
		}
		now, set := u.Now().UTC().Truncate(time.Microsecond), 0
		for i := range rows {
			r := &rows[i]
			if !slices.Contains(s.RowIDs, r.ID) {
				continue
			}
			set++
			if owner != nil {
				r.AccountID, r.CustomerID, r.Jurisdiction = owner.AccountID, owner.CustomerID, owner.Jurisdiction
				if owner.Region != "" {
					r.Region = owner.Region
				}
			}
			if s.SIMType != "" {
				r.SIMType = s.SIMType
			}
			if s.ProductID != "" {
				if !slices.Contains(plans[r.PlanReference], s.ProductID) {
					return dom.Conflict("this plan is not what the carrier has for the line on row %d", r.Number)
				}
				r.ProductID = s.ProductID
			}
			if s.Answer != "" {
				if r.Outcome != dom.Exception || r.Reason == dom.NotChecked {
					return dom.Conflict("the line on row %d needs no answer", r.Number)
				}
				r.Answer, r.AnsweredReason, r.AnsweredBy, r.AnsweredAt = s.Answer, r.Reason, w.Actor, &now
			}
		}
		if set != len(slices.Compact(slices.Sorted(slices.Values(s.RowIDs)))) {
			return dom.Invalid("a row_id is not on this report")
		}
		return nil
	})
}

func note(s string) (string, error) {
	if s = strings.TrimSpace(s); s == "" || len(s) > 2000 {
		return "", dom.Invalid("a note is required, up to 2000 letters")
	}
	return s, nil
}

// Adopt records every line that is ready, all or none. It needs a recent
// report, a recent read of each line at the carrier, and an answer for every
// exception.
func (u *Usecase) Adopt(ctx context.Context, w Who, id string, version int, why string) (*Detail, error) {
	why, err := note(why)
	if err != nil {
		return nil, err
	}
	return u.change(ctx, w, id, func(ctx context.Context, b *dom.Batch, rows []dom.Row) error {
		if b.Version != version {
			return dom.ErrStale
		}
		if err := b.Fresh(u.Now()); err != nil {
			return err
		}
		if err := u.settle(ctx, b, rows); err != nil {
			return err
		}
		switch {
		case b.ToCheck > 0:
			return dom.Conflict("%d lines must be read at the carrier again first", b.ToCheck)
		case b.OpenExceptions > 0:
			return dom.Conflict("%d exceptions have no answer yet", b.OpenExceptions)
		case b.AdoptActive+b.AdoptSuspended == 0:
			return dom.Conflict("no line is ready to be recorded")
		}
		now := u.Now().UTC()
		b.Status, b.DecidedBy, b.DecidedAt, b.DecisionNote = dom.Adopted, w.Actor, &now, why
		if err := u.prove(ctx, b, "adopted", why, w.Actor); err != nil {
			return err
		}
		for i := range rows {
			if !rows[i].Adoptable() {
				continue
			}
			if err := u.Repo.Adopt(ctx, b, &rows[i], w.Actor); err != nil {
				return err
			}
			if err := u.emitLine(ctx, b, &rows[i], dom.EventLineAdopted); err != nil {
				return err
			}
		}
		return u.emit(ctx, b, dom.EventBatchAdopted)
	})
}

// Reject closes a report without recording anything.
func (u *Usecase) Reject(ctx context.Context, w Who, id string, version int, why string) (*Detail, error) {
	why, err := note(why)
	if err != nil {
		return nil, err
	}
	return u.change(ctx, w, id, func(ctx context.Context, b *dom.Batch, _ []dom.Row) error {
		if b.Version != version {
			return dom.ErrStale
		}
		now := u.Now().UTC()
		b.Status, b.DecidedBy, b.DecidedAt, b.DecisionNote = dom.Rejected, w.Actor, &now, why
		return u.emit(ctx, b, dom.EventBatchRejected)
	})
}

// Undo takes an adopted batch back out of our records; service is not
// affected. It is refused once a line changed or its billing began.
func (u *Usecase) Undo(ctx context.Context, w Who, id string, version int, why string) (*Detail, error) {
	why, err := note(why)
	if err != nil {
		return nil, err
	}
	var out *Detail
	err = u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		b, err := u.batch(ctx, w, id, true)
		if err != nil {
			return err
		}
		if b.Status != dom.Adopted {
			return dom.Conflict("this report was not adopted")
		}
		if b.Version != version {
			return dom.ErrStale
		}
		if n, err := u.Repo.ChangedSince(ctx, b); err != nil {
			return err
		} else if n > 0 {
			return dom.Conflict("%d of these lines were changed after they were recorded", n)
		}
		rows, err := u.Repo.Rows(ctx, b)
		if err != nil {
			return err
		}
		lines := map[string][]string{}
		for _, r := range rows {
			if r.SIMID != "" {
				lines[r.AccountID] = append(lines[r.AccountID], r.SIMID)
			}
		}
		for account, sims := range lines {
			billed, err := u.Billing.PlanLines(ctx, account)
			if err != nil {
				return err
			}
			if slices.ContainsFunc(sims, func(id string) bool { return slices.Contains(billed, id) }) {
				return dom.Conflict("billing has begun for these lines; correct bills with credit notes instead")
			}
		}
		if err := u.Repo.Undo(ctx, b, w.Actor); err != nil {
			return err
		}
		now := u.Now().UTC()
		b.Status, b.UndoneBy, b.UndoneAt, b.UndoNote = dom.Undone, w.Actor, &now, why
		if err := u.prove(ctx, b, "undone", why, w.Actor); err != nil {
			return err
		}
		if err := u.Repo.Save(ctx, b, nil, w.Actor); err != nil {
			return err
		}
		for i := range rows {
			if rows[i].SIMID == "" {
				continue
			}
			if err := u.emitLine(ctx, b, &rows[i], dom.EventLineAdoptUndone); err != nil {
				return err
			}
			rows[i].SIMID = ""
		}
		out = &Detail{b, rows}
		return u.emit(ctx, b, dom.EventBatchUndone)
	})
	return out, err
}

func (u *Usecase) prove(ctx context.Context, b *dom.Batch, what, why, actor string) (err error) {
	b.EvidenceID, err = evidenceclient.Record(ctx, u.Evidence, &evidenceclient.AppendRequest{TenantID: b.TenantID, BrandID: b.BrandID,
		AggregateType: "LineAdoption", AggregateID: b.ID, ProducerService: service, OccurredAt: u.Now().UTC(),
		Payload: map[string]any{"what": what, "why": why, "by": actor, "report_date": b.ReportDate, "report_sha256": b.ReportSHA256,
			"total_lines": b.TotalLines, "adopt_active": b.AdoptActive, "adopt_suspended": b.AdoptSuspended, "already_held": b.AlreadyHeld,
			"deactivated": b.Deactivated, "exceptions": b.Exceptions}})
	return err
}

func (u *Usecase) emit(ctx context.Context, b *dom.Batch, event string) error {
	return u.outbox(ctx, "LineAdoption", b.ID, event, map[string]any{"batch_id": b.ID, "tenant_id": b.TenantID, "brand_id": b.BrandID,
		"report_date": b.ReportDate, "report_sha256": b.ReportSHA256, "status": b.Status, "total_lines": b.TotalLines, "adopt_active": b.AdoptActive,
		"adopt_suspended": b.AdoptSuspended, "already_held": b.AlreadyHeld, "deactivated": b.Deactivated, "exceptions": b.Exceptions})
}

// emitLine tells that a line was recorded. It is not an activation: nobody may
// charge or write to the customer because of it.
func (u *Usecase) emitLine(ctx context.Context, b *dom.Batch, r *dom.Row, event string) error {
	return u.outbox(ctx, "SIMRecord", r.SIMID, event, map[string]any{"sim_id": r.SIMID, "batch_id": b.ID, "tenant_id": b.TenantID, "brand_id": b.BrandID,
		"customer_id": r.CustomerID, "account_id": r.AccountID, "product_id": r.ProductID, "plan_reference": r.PlanReference, "status": r.SIMStatus(),
		"activated_on": r.ActivationDate, "data_residency_region": r.Region, "jurisdiction_code": r.Jurisdiction})
}

func (u *Usecase) outbox(ctx context.Context, aggregate, id, event string, payload map[string]any) error {
	payload["timestamp"] = u.Now().UTC()
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return u.Outbox.Create(ctx, &outbox.Outbox{AggregateType: aggregate, AggregateID: id, EventType: event, PayloadJSON: string(b), Status: "PENDING"})
}
