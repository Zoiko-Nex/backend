// Package fccmetrics generates the FCC SIM-change record (47 CFR
// 64.2010(h)(8); D08, backend #196) for one period from the domains that own
// each figure, and keeps it as a READY export with its exact content.
//
// Every figure comes from a source record, and the report lists the ids of
// those records. If any source cannot be read, no report is made: a partial
// report would show missing figures as zeros.
package fccmetrics

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"zoikonex/reporting-regulatory/internal/domain/export"
	"zoikonex/reporting-regulatory/internal/domain/outbox"
	pgstore "zoikonex/reporting-regulatory/internal/repository/postgres"
)

// Rule is the regulation the report answers.
const Rule = "47 CFR 64.2010(h)(8)"

// RequestSummary is customer-account's count of SIM-change requests.
type RequestSummary struct {
	Received   int            `json:"received"`
	ByCode     map[string]int `json:"by_code"`
	ByReason   map[string]int `json:"by_reason"`
	RequestIDs []string       `json:"request_ids"`
}

// Measure is one protection measure in effect during the period.
type Measure struct {
	MeasureID        string     `json:"measure_id"`
	Name             string     `json:"name"`
	Description      string     `json:"description"`
	AppliesTo        string     `json:"applies_to"`
	DeployedAt       time.Time  `json:"deployed_at"`
	RetiredAt        *time.Time `json:"retired_at"`
	RetirementReason string     `json:"retirement_reason,omitempty"`
}

// Outcomes are integration-ecosystem's carrier outcomes of SIM changes.
type Outcomes struct {
	Attempts            int            `json:"attempts"`
	Succeeded           int            `json:"succeeded"`
	RefusedByProtection int            `json:"refused_by_protection"`
	Failed              int            `json:"failed"`
	Pending             int            `json:"pending"`
	ByOutcome           map[string]int `json:"by_outcome"`
	InvocationIDs       []string       `json:"invocation_ids"`
}

// Fraud are fraud-risk's SIM_SWAP_FRAUD figures.
type Fraud struct {
	CasesOpened            int      `json:"cases_opened"`
	Complaints             int      `json:"complaints"`
	ConfirmedFraudulent    int      `json:"confirmed_fraudulent"`
	Undecided              int      `json:"undecided"`
	MeanRemediationSeconds *int64   `json:"mean_remediation_seconds"`
	CaseIDs                []string `json:"case_ids"`
}

// Sources reads each figure from the domain that owns it, for the caller's
// tenant.
type Sources interface {
	SIMChangeRequests(ctx context.Context, from, to time.Time) (*RequestSummary, error)
	Measures(ctx context.Context, from, to time.Time) ([]Measure, error)
	SIMChangeOutcomes(ctx context.Context, from, to time.Time) (*Outcomes, error)
	SIMSwapFraud(ctx context.Context, from, to time.Time) (*Fraud, error)
}

// Report is the generated content.
type Report struct {
	Rule        string    `json:"rule"`
	TenantID    string    `json:"tenant_id"`
	PeriodFrom  time.Time `json:"period_from"`
	PeriodTo    time.Time `json:"period_to"`
	GeneratedAt time.Time `json:"generated_at"`
	GeneratedBy string    `json:"generated_by"`

	// SIM-change requests received and how they were answered (customer-account).
	Requests RequestSummary `json:"sim_change_requests"`
	// Carrier outcomes of the SIM changes sent (integration-ecosystem).
	CarrierOutcomes Outcomes `json:"carrier_outcomes"`
	// SIM-swap fraud: confirmed fraudulent changes, complaints, mean
	// remediation time (fraud-risk).
	Fraud Fraud `json:"fraud"`
	// Measures in effect at any time in the period, with their dates
	// (customer-account). Only what was recorded; nothing is inferred.
	Measures []Measure `json:"measures"`
}

var (
	ErrInvalidPeriod = errors.New("the period's end must be after its start")
	ErrSource        = errors.New("a source could not be read, so no report was made")
)

// Usecase generates the record.
type Usecase interface {
	Generate(ctx context.Context, in GenerateInput) (*export.RegulatoryExport, *export.Content, error)
	GetContent(ctx context.Context, tenantID, exportID string) (*export.Content, error)
}

// GenerateInput names the tenant, the period and who asked.
type GenerateInput struct {
	TenantID            string
	BrandID             string
	DataResidencyRegion string
	From, To            time.Time
	Actor               string
	CorrelationID       string
}

type usecase struct {
	sources  Sources
	exports  export.Repository
	contents export.ContentRepository
	outbox   outbox.Repository
	tx       pgstore.TxManager
	now      func() time.Time
	newID    func() string
}

// New builds the usecase.
func New(sources Sources, exports export.Repository, contents export.ContentRepository, ob outbox.Repository,
	tx pgstore.TxManager, newID func() string) Usecase {
	return &usecase{sources: sources, exports: exports, contents: contents, outbox: ob, tx: tx, now: time.Now, newID: newID}
}

func (u *usecase) Generate(ctx context.Context, in GenerateInput) (*export.RegulatoryExport, *export.Content, error) {
	from, to := in.From.UTC(), in.To.UTC()
	if !to.After(from) {
		return nil, nil, ErrInvalidPeriod
	}
	report := Report{Rule: Rule, TenantID: in.TenantID, PeriodFrom: from, PeriodTo: to,
		GeneratedAt: u.now().UTC(), GeneratedBy: in.Actor}

	requests, err := u.sources.SIMChangeRequests(ctx, from, to)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: SIM-change requests: %v", ErrSource, err)
	}
	outcomes, err := u.sources.SIMChangeOutcomes(ctx, from, to)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: carrier outcomes: %v", ErrSource, err)
	}
	fraud, err := u.sources.SIMSwapFraud(ctx, from, to)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: fraud cases: %v", ErrSource, err)
	}
	measures, err := u.sources.Measures(ctx, from, to)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: protection measures: %v", ErrSource, err)
	}
	report.Requests, report.CarrierOutcomes, report.Fraud = *requests, *outcomes, *fraud
	report.Measures = measures
	if report.Measures == nil {
		report.Measures = []Measure{}
	}

	body, err := json.Marshal(report)
	if err != nil {
		return nil, nil, err
	}
	sum := sha256.Sum256(body)
	sourceIDs, err := json.Marshal(map[string]any{
		"protection_request_ids": requests.RequestIDs, "invocation_ids": outcomes.InvocationIDs,
		"fraud_case_ids": fraud.CaseIDs, "measure_ids": measureIDs(measures),
	})
	if err != nil {
		return nil, nil, err
	}

	e := &export.RegulatoryExport{}
	created, err := e.Create(u.newID(), in.TenantID, in.BrandID, in.DataResidencyRegion, "US",
		export.ExportTypeFCCSIMChangeMetrics, from.Format(time.RFC3339)+"/"+to.Format(time.RFC3339),
		in.CorrelationID, sourceIDs)
	if err != nil {
		return nil, nil, err
	}
	content := &export.Content{ExportID: e.ExportID, TenantID: in.TenantID, BrandID: in.BrandID,
		ContentType: "application/json", Content: body, ContentSHA256: hex.EncodeToString(sum[:]),
		CreatedBy: in.Actor, CorrelationID: in.CorrelationID}
	err = u.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		if err := u.exports.Create(ctx, e); err != nil {
			return err
		}
		if err := u.outbox.Create(ctx, outbox.OutboxEntry{AggregateType: "RegulatoryExport", AggregateID: e.ExportID,
			EventType: created.EventType, Payload: mustJSON(e)}); err != nil {
			return err
		}
		if err := u.contents.SaveContent(ctx, content); err != nil {
			return err
		}
		// Not signed: the platform has no export signing key yet (#196).
		ready, err := e.MarkReady("reporting.export_contents/"+e.ExportID, "", "", "", "")
		if err != nil {
			return err
		}
		if err := u.exports.Update(ctx, e); err != nil {
			return err
		}
		return u.outbox.Create(ctx, outbox.OutboxEntry{AggregateType: "RegulatoryExport", AggregateID: e.ExportID,
			EventType: ready.EventType, Payload: mustJSON(e)})
	})
	if err != nil {
		return nil, nil, err
	}
	return e, content, nil
}

func (u *usecase) GetContent(ctx context.Context, tenantID, exportID string) (*export.Content, error) {
	return u.contents.GetContent(ctx, tenantID, exportID)
}

func measureIDs(ms []Measure) []string {
	ids := make([]string, 0, len(ms))
	for _, m := range ms {
		ids = append(ids, m.MeasureID)
	}
	return ids
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}
