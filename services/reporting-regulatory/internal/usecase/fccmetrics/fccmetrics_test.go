package fccmetrics

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"zoikonex/reporting-regulatory/internal/domain/export"
	"zoikonex/reporting-regulatory/internal/domain/outbox"
)

type fakeSources struct {
	fail string
}

func (f fakeSources) err(name string) error {
	if f.fail == name {
		return errors.New("down")
	}
	return nil
}
func (f fakeSources) SIMChangeRequests(context.Context, time.Time, time.Time) (*RequestSummary, error) {
	return &RequestSummary{Received: 3, ByCode: map[string]int{"ALLOWED": 1, "DENIED": 2}, RequestIDs: []string{"r1", "r2", "r3"}}, f.err("requests")
}
func (f fakeSources) Measures(context.Context, time.Time, time.Time) ([]Measure, error) {
	return []Measure{{MeasureID: "m1", Name: "SIM-change lock", AppliesTo: "SIM_CHANGE"}}, f.err("measures")
}
func (f fakeSources) SIMChangeOutcomes(context.Context, time.Time, time.Time) (*Outcomes, error) {
	return &Outcomes{Attempts: 2, Succeeded: 1, RefusedByProtection: 1, InvocationIDs: []string{"i1", "i2"}}, f.err("outcomes")
}
func (f fakeSources) SIMSwapFraud(context.Context, time.Time, time.Time) (*Fraud, error) {
	return &Fraud{CasesOpened: 1, Complaints: 1, CaseIDs: []string{"c1"}}, f.err("fraud")
}

type fakeExports struct{ created, updated []export.RegulatoryExport }

func (f *fakeExports) Create(_ context.Context, e *export.RegulatoryExport) error {
	f.created = append(f.created, *e)
	return nil
}
func (f *fakeExports) GetByID(context.Context, string, string) (*export.RegulatoryExport, error) {
	return nil, nil
}
func (f *fakeExports) List(context.Context, string, string, string, string, int, int) ([]*export.RegulatoryExport, error) {
	return nil, nil
}
func (f *fakeExports) Update(_ context.Context, e *export.RegulatoryExport) error {
	f.updated = append(f.updated, *e)
	return nil
}

type fakeContents struct{ saved []export.Content }

func (f *fakeContents) SaveContent(_ context.Context, c *export.Content) error {
	f.saved = append(f.saved, *c)
	return nil
}
func (f *fakeContents) GetContent(context.Context, string, string) (*export.Content, error) {
	return nil, nil
}

type fakeOutbox struct{ events []string }

func (f *fakeOutbox) Create(_ context.Context, e outbox.OutboxEntry) error {
	f.events = append(f.events, e.EventType)
	return nil
}
func (f *fakeOutbox) GetPending(context.Context, int) ([]outbox.OutboxEntry, error) { return nil, nil }
func (f *fakeOutbox) MarkProcessed(context.Context, string) error                   { return nil }
func (f *fakeOutbox) MarkFailed(context.Context, string, string, int) error         { return nil }

type fakeTx struct{}

func (fakeTx) WithinTransaction(ctx context.Context, fn func(context.Context) error) error {
	return fn(ctx)
}

var (
	from = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	to   = time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
)

func TestUnitGenerateKeepsTheReportWithItsSourcesAndHash(t *testing.T) {
	ex, ct, ob := &fakeExports{}, &fakeContents{}, &fakeOutbox{}
	u := New(fakeSources{}, ex, ct, ob, fakeTx{}, func() string { return "11111111-1111-1111-1111-111111111111" })
	e, c, err := u.Generate(context.Background(), GenerateInput{TenantID: "t1", From: from, To: to, Actor: "compliance@x"})
	if err != nil {
		t.Fatal(err)
	}
	if e.ExportType != export.ExportTypeFCCSIMChangeMetrics || e.Status != export.StatusReady ||
		e.StorageRef != "reporting.export_contents/"+e.ExportID || e.ReportPeriod != "2026-12-01T00:00:00Z/2027-01-01T00:00:00Z" {
		t.Fatalf("export %+v", e)
	}
	sum := sha256.Sum256(c.Content)
	if len(ct.saved) != 1 || hex.EncodeToString(sum[:]) != c.ContentSHA256 {
		t.Fatal("stored content and hash do not match")
	}
	var r Report
	if err := json.Unmarshal(c.Content, &r); err != nil {
		t.Fatal(err)
	}
	if r.Rule != Rule || r.Requests.Received != 3 || r.CarrierOutcomes.RefusedByProtection != 1 || r.Fraud.Complaints != 1 ||
		len(r.Measures) != 1 || r.GeneratedBy != "compliance@x" || !r.PeriodFrom.Equal(from) {
		t.Fatalf("report %+v", r)
	}
	var src map[string][]string
	if err := json.Unmarshal(e.SourceIDs, &src); err != nil || len(src["protection_request_ids"]) != 3 ||
		len(src["invocation_ids"]) != 2 || len(src["fraud_case_ids"]) != 1 || len(src["measure_ids"]) != 1 {
		t.Fatalf("source ids %s", e.SourceIDs)
	}
	if len(ob.events) != 2 || len(ex.updated) != 1 {
		t.Fatalf("events %v updates %d", ob.events, len(ex.updated))
	}
}

func TestUnitNoReportWhenAnySourceFails(t *testing.T) {
	for _, failing := range []string{"requests", "measures", "outcomes", "fraud"} {
		ex, ct := &fakeExports{}, &fakeContents{}
		u := New(fakeSources{fail: failing}, ex, ct, &fakeOutbox{}, fakeTx{}, func() string { return "x" })
		if _, _, err := u.Generate(context.Background(), GenerateInput{TenantID: "t1", From: from, To: to}); !errors.Is(err, ErrSource) {
			t.Fatalf("%s: %v", failing, err)
		}
		if len(ex.created) != 0 || len(ct.saved) != 0 {
			t.Fatalf("%s: a partial report was stored", failing)
		}
	}
}

func TestUnitGenerateNeedsAPeriod(t *testing.T) {
	u := New(fakeSources{}, &fakeExports{}, &fakeContents{}, &fakeOutbox{}, fakeTx{}, func() string { return "x" })
	if _, _, err := u.Generate(context.Background(), GenerateInput{TenantID: "t1", From: to, To: from}); !errors.Is(err, ErrInvalidPeriod) {
		t.Fatal(err)
	}
}
