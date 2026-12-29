package sftpfiles

import (
	"context"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"zoikonex/integration-ecosystem/internal/adapter/sftpfile"
)

// The daily line report: every line MVNO-C holds for the account. SIM batches
// are checked against it (#192) and existing lines are adopted from it (#193).

var reportName = regexp.MustCompile(`^DSR_([0-9]+)_([0-9]{8})\.csv$`)

// LineReport names the daily report that was read.
type LineReport struct {
	Path   string `json:"path"`
	Date   string `json:"report_date"`
	SHA256 string `json:"sha256"`
	Lines  int    `json:"lines"`
}

// CarrierLine is one row of the report, in MVNO-C's own values.
type CarrierLine struct {
	MSISDN         string `json:"msisdn"`
	ICCID          string `json:"iccid"`
	State          string `json:"state"`
	BillingCode    string `json:"billing_code"`
	BundleID       string `json:"bundle_id"`
	ActivationDate string `json:"activation_date"`
	ExpirationDate string `json:"expiration_date"`
}

// LineExport is the account's lines on its newest report.
type LineExport struct {
	SourceAccount string        `json:"source_account"`
	LineReport    LineReport    `json:"line_report"`
	Lines         []CarrierLine `json:"lines"`
}

type lineReport struct {
	LineReport
	account string
	lines   []CarrierLine
}

// Lines reads the newest daily line report. It keeps no copy and returns no
// IMSI.
func (u *Usecase) Lines(ctx context.Context, connectorID string) (*LineExport, error) {
	ep, err := u.endpoint(ctx, connectorID)
	if err != nil {
		return nil, err
	}
	r, err := u.newestLineReport(ctx, *ep)
	if err != nil {
		return nil, err
	}
	return &LineExport{SourceAccount: sourceAccount(r.account), LineReport: r.LineReport, Lines: r.lines}, nil
}

func (u *Usecase) newestLineReport(ctx context.Context, ep sftpfile.Endpoint) (*lineReport, error) {
	entries, err := u.server.List(ctx, ep, reportFolder)
	if err != nil {
		return nil, err
	}
	reports := lineReports(entries)
	if len(reports) == 0 {
		return nil, ErrNoLineReport
	}
	return u.readLineReport(ctx, ep, reports[len(reports)-1])
}

// reportFile is one daily report on the server.
type reportFile struct {
	name, account string
	day           time.Time
}

// lineReports returns the daily reports in a folder listing, oldest first.
func lineReports(entries []sftpfile.Entry) []reportFile {
	var out []reportFile
	for _, e := range entries {
		m := reportName.FindStringSubmatch(e.Name)
		if m == nil || e.IsDir {
			continue
		}
		if day, err := time.Parse("20060102", m[2]); err == nil {
			out = append(out, reportFile{name: e.Name, account: m[1], day: day})
		}
	}
	slices.SortFunc(out, func(a, b reportFile) int { return a.day.Compare(b.day) })
	return out
}

func (u *Usecase) readLineReport(ctx context.Context, ep sftpfile.Endpoint, f reportFile) (*lineReport, error) {
	file, err := u.server.Read(ctx, ep, path.Join(reportFolder, f.name), maxSIMFile)
	if err != nil {
		return nil, err
	}
	lines, err := parseLineReport(file.Data, f.account)
	if err != nil {
		return nil, err
	}
	return &lineReport{account: f.account, lines: lines, LineReport: LineReport{
		Path: file.Path, Date: f.day.Format(time.DateOnly), SHA256: file.SHA256, Lines: len(lines)}}, nil
}

// parseLineReport reads the rows of a report. Every line must belong to the
// account the report is named after.
func parseLineReport(data []byte, account string) ([]CarrierLine, error) {
	header, records, err := readTable(data)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNoLineReport, err)
	}
	at := columnIndex(header)
	var missing []string
	for _, c := range []string{"TENANT_ID", "MSISDN", "ICCID", "SUBSCRIBER_STATE", "BILLING_CODE", "BUNDLE_ID", "ACTIVATION_DATE", "EXPIRATION_DATE"} {
		if _, ok := at[c]; !ok {
			missing = append(missing, c)
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("%w: missing columns: %s", ErrNoLineReport, strings.Join(missing, ", "))
	}
	lines := make([]CarrierLine, 0, len(records))
	for _, rec := range records {
		if rec[at["TENANT_ID"]] != account {
			return nil, fmt.Errorf("%w: it holds a line of another account", ErrNoLineReport)
		}
		lines = append(lines, CarrierLine{
			MSISDN: rec[at["MSISDN"]], ICCID: rec[at["ICCID"]], State: rec[at["SUBSCRIBER_STATE"]],
			BillingCode: rec[at["BILLING_CODE"]], BundleID: rec[at["BUNDLE_ID"]],
			ActivationDate: rec[at["ACTIVATION_DATE"]], ExpirationDate: rec[at["EXPIRATION_DATE"]],
		})
	}
	return lines, nil
}

func sourceAccount(account string) string { return "MVNO-C account " + account }
