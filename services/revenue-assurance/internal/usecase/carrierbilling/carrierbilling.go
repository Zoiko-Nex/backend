// Package carrierbilling checks the lines ZoikoNex bills against what the
// carrier reports for each (MVNO-C business flows section 6). It only finds
// and records differences as leakage cases: nothing is charged, refunded or
// changed (decision 2026-12-19: carrier data is checked, never charged from).
package carrierbilling

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"zoikonex/revenue-assurance/internal/domain/leakage"
	"zoikonex/revenue-assurance/internal/domain/reconciliation"
	leakageUC "zoikonex/revenue-assurance/internal/usecase/leakage"
	reconciliationUC "zoikonex/revenue-assurance/internal/usecase/reconciliation"
)

// BilledLine is one ACTIVE order activation: a line ZoikoNex bills.
type BilledLine struct {
	ActivationID  string `json:"activation_id"`
	BrandID       string `json:"brand_id"`
	MSISDN        string `json:"msisdn"`
	ICCID         string `json:"iccid"`
	PlanReference string `json:"plan_reference"`
}

// CarrierLine is what the carrier reports for a line, in canonical terms.
type CarrierLine struct {
	State         string // ACTIVE, SUSPENDED, DEACTIVATED, PENDING or UNKNOWN
	PlanReference string // empty when the carrier's plan is not mapped
}

// Lines pages through the billed lines (order-management).
type Lines interface {
	ActiveLines(ctx context.Context, cursor string) ([]BilledLine, string, error)
}

// Carrier reads one line at the carrier (integration-ecosystem).
type Carrier interface {
	Lookup(ctx context.Context, msisdn, iccid string) (*CarrierLine, error)
}

// Result summarises one run.
type Result struct {
	RunID        string   `json:"run_id"`
	Status       string   `json:"status"`
	Lines        int64    `json:"lines"`
	Checked      int64    `json:"checked"`
	Matched      int64    `json:"matched"`
	Mismatched   int64    `json:"mismatched"`
	NotChecked   int64    `json:"not_checked"`
	LeakageCases []string `json:"leakage_case_ids"`
}

// Usecase runs the check.
type Usecase struct {
	lines   Lines
	carrier Carrier
	runs    reconciliationUC.ReconciliationUsecase
	cases   leakageUC.LeakageCaseUsecase
	now     func() time.Time
}

// New builds the usecase.
func New(lines Lines, carrier Carrier, runs reconciliationUC.ReconciliationUsecase, cases leakageUC.LeakageCaseUsecase) *Usecase {
	return &Usecase{lines: lines, carrier: carrier, runs: runs, cases: cases, now: time.Now}
}

// maxPages bounds one run (500 lines a page).
const maxPages = 200

// Run checks every billed line once and records the run. A line the carrier
// cannot be asked about, or whose state it cannot say, is NOT CHECKED, and
// the run ends PARTIAL rather than claiming a match.
func (u *Usecase) Run(ctx context.Context, tenantID, brandID, actor string) (*Result, error) {
	now := u.now().UTC()
	run, err := u.runs.StartRun(ctx, tenantID, brandID, reconciliation.RunTypeCarrierToBilling, now, now, actor)
	if err != nil {
		return nil, err
	}
	res := &Result{RunID: run.ID, LeakageCases: []string{}}
	var reasons []string
	note := func(r string) {
		if len(reasons) < 20 {
			reasons = append(reasons, r)
		}
	}
	cursor := ""
	for page := 0; page < maxPages; page++ {
		lines, next, err := u.lines.ActiveLines(ctx, cursor)
		if err != nil {
			msg := "billed lines could not be read: " + err.Error()
			_ = u.runs.FailRun(ctx, tenantID, run.ID, msg, actor)
			return nil, fmt.Errorf("%s", msg)
		}
		for _, l := range lines {
			res.Lines++
			if err := u.check(ctx, tenantID, run.ID, actor, l, res, note); err != nil {
				return nil, err
			}
		}
		if next == "" {
			break
		}
		cursor = next
	}
	notes := fmt.Sprintf("%d billed line(s): %d checked, %d matched, %d mismatched, %d not checked",
		res.Lines, res.Checked, res.Matched, res.Mismatched, res.NotChecked)
	if res.NotChecked > 0 {
		res.Status = reconciliation.StatusPartial
		err = u.runs.PartialRun(ctx, tenantID, run.ID, res.Checked, res.Matched, res.Mismatched, res.NotChecked,
			len(res.LeakageCases), notes, strings.Join(reasons, "; "), "", actor)
	} else {
		res.Status = reconciliation.StatusCompleted
		err = u.runs.CompleteRun(ctx, tenantID, run.ID, res.Checked, res.Matched, res.Mismatched, 0,
			len(res.LeakageCases), notes, "", actor)
	}
	if err != nil {
		return nil, err
	}
	return res, nil
}

func (u *Usecase) check(ctx context.Context, tenantID, runID, actor string, l BilledLine, res *Result, note func(string)) error {
	if l.MSISDN == "" && l.ICCID == "" {
		res.NotChecked++
		note(l.ActivationID + ": no number or SIM recorded")
		return nil
	}
	c, err := u.carrier.Lookup(ctx, l.MSISDN, l.ICCID)
	if err != nil {
		res.NotChecked++
		note(l.ActivationID + ": carrier not asked (" + err.Error() + ")")
		return nil
	}
	switch c.State {
	case "SUSPENDED", "DEACTIVATED":
		res.Checked++
		res.Mismatched++
		return u.open(ctx, tenantID, runID, actor, l, res, leakage.LeakageTypeBilledLineNotLive, leakage.SeverityHigh,
			fmt.Sprintf("Billed as live on plan %s, but the carrier reports the line %s.", l.PlanReference, c.State))
	case "ACTIVE":
	default:
		// PENDING or UNKNOWN: the carrier's state does not say either way.
		res.NotChecked++
		note(l.ActivationID + ": carrier state " + c.State)
		return nil
	}
	res.Checked++
	if c.PlanReference != "" && !strings.EqualFold(c.PlanReference, l.PlanReference) {
		res.Mismatched++
		return u.open(ctx, tenantID, runID, actor, l, res, leakage.LeakageTypeCarrierPlanMismatch, leakage.SeverityMedium,
			fmt.Sprintf("Billed on plan %s, but the carrier has the line on plan %s.", l.PlanReference, c.PlanReference))
	}
	res.Matched++
	return nil
}

func (u *Usecase) open(ctx context.Context, tenantID, runID, actor string, l BilledLine, res *Result, kind, severity, description string) error {
	c, err := u.cases.OpenCase(ctx, tenantID, l.BrandID, runID, kind, severity, description, nil, "",
		"OrderActivation", l.ActivationID, actor)
	if err != nil {
		return fmt.Errorf("open leakage case: %w", err)
	}
	res.LeakageCases = append(res.LeakageCases, c.ID)
	return nil
}

// ErrNotConfigured: the sources are not set.
var ErrNotConfigured = errors.New("set ORDERING_URL and INTEGRATION_URL to run the carrier to billing check")
