package sftpfiles

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"
	"time"
)

// SIM inventory from the MVNO-C files (backend #192). MVNO-C puts each SIM
// order it fulfilled in sim_out, and every day a report of the account's lines
// in subscriber_report. A sim_out file says which SIMs the brand received, not
// which are still free, so each SIM is looked up in the newest line report.

const (
	simFolder    = "sim_out"
	reportFolder = "subscriber_report"
	maxSIMFile   = 16 << 20
)

var (
	ErrNotSIMFile    = errors.New("path must be a .csv or .txt file directly in " + simFolder)
	ErrUnknownLayout = errors.New("the file's columns are not a layout MVNO-C has used before; its mapping must be checked before import")
	ErrNoLineReport  = errors.New("no usable daily line report was found in " + reportFolder + ", so SIMs already on a line cannot be told apart")
)

// simLayout is one column layout seen in the sim_out files (2026-12-28).
// Another layout is refused: its columns are never guessed.
type simLayout struct {
	columns string
	iccid   string
	code    string // eSIM activation code column; empty: a file of physical SIMs
	esim    string // column that must also say Yes
}

var simLayouts = []simLayout{
	{columns: "SIM,IMSI,PIN1,PUK1,PIN2,PUK2", iccid: "SIM"},
	{columns: "SIM,IMSI,PIN1,PUK1,PIN2,PUK2,QRActivationCode", iccid: "SIM", code: "QRActivationCode"},
	{columns: "BatchNumber,SIM,IMSI,PIN1,PUK1,PIN2,PUK2,ActivationCode", iccid: "SIM", code: "ActivationCode"},
	{columns: "MVNOC_PONumber,Manufacturer,MVNO,Manufacturer_SONumber,BatchNumber,ICCID,IMSI,PIN1,PUK1,PIN2,PUK2,eSIM,ActivateByDate,SKU,eSIMBrand,Carrier,ActivationCode",
		iccid: "ICCID", code: "ActivationCode", esim: "eSIM"},
}

var reportName = regexp.MustCompile(`^DSR_([0-9]+)_([0-9]{8})\.csv$`)

// SIMRow is one SIM, in the form order-management stages.
type SIMRow struct {
	ICCID          string `json:"iccid"`
	SIMType        string `json:"sim_type"`
	ProviderStatus string `json:"provider_status,omitempty"`
	OnCarrierLine  bool   `json:"on_carrier_line,omitempty"`
}

// SIMBatch is the body of order-management's POST /v1/sim-inventory/batches.
type SIMBatch struct {
	BatchReference   string    `json:"batch_reference"`
	SourceAccount    string    `json:"source_account"`
	SourceFileName   string    `json:"source_file_name"`
	SourceFileSHA256 string    `json:"source_file_sha256"`
	SnapshotAt       time.Time `json:"snapshot_at"`
	Rows             []SIMRow  `json:"rows"`
}

// LineReport names the daily report the SIMs were checked against.
type LineReport struct {
	Path   string `json:"path"`
	Date   string `json:"report_date"`
	SHA256 string `json:"sha256"`
	Lines  int    `json:"lines"`
}

// SIMExport is a batch ready to stage and what it was checked against.
type SIMExport struct {
	Batch         SIMBatch   `json:"batch"`
	LineReport    LineReport `json:"line_report"`
	Rows          int        `json:"rows"`
	OnCarrierLine int        `json:"on_carrier_line"`
}

// SIMBatch reads one sim_out file and the newest daily line report. It keeps
// neither file and returns no PIN, PUK, IMSI or activation code.
func (u *Usecase) SIMBatch(ctx context.Context, connectorID, file string) (*SIMExport, error) {
	file = path.Clean(strings.TrimSpace(file))
	ext := strings.ToLower(path.Ext(file))
	if path.Dir(file) != simFolder || (ext != ".csv" && ext != ".txt") {
		return nil, ErrNotSIMFile
	}
	ep, err := u.endpoint(ctx, connectorID)
	if err != nil {
		return nil, err
	}
	src, err := u.server.Read(ctx, *ep, file, maxSIMFile)
	if err != nil {
		return nil, err
	}
	rows, err := parseSIMs(src.Data)
	if err != nil {
		return nil, err
	}

	entries, err := u.server.List(ctx, *ep, reportFolder)
	if err != nil {
		return nil, err
	}
	var name, account, date string
	for _, e := range entries {
		m := reportName.FindStringSubmatch(e.Name)
		if m != nil && !e.IsDir && m[2] > date {
			name, account, date = e.Name, m[1], m[2]
		}
	}
	day, derr := time.Parse("20060102", date)
	if derr != nil {
		return nil, ErrNoLineReport
	}
	report, err := u.server.Read(ctx, *ep, path.Join(reportFolder, name), maxSIMFile)
	if err != nil {
		return nil, err
	}
	lines, count, err := parseLineReport(report.Data, account)
	if err != nil {
		return nil, err
	}

	out := &SIMExport{Rows: len(rows), LineReport: LineReport{Path: report.Path, Date: day.Format(time.DateOnly), SHA256: report.SHA256, Lines: count}}
	for i := range rows {
		if state, ok := lines[digits(rows[i].ICCID)]; ok {
			rows[i].OnCarrierLine, rows[i].ProviderStatus = true, state
			out.OnCarrierLine++
		}
	}
	out.Batch = SIMBatch{
		// The report date is part of the reference: the same SIM file checked
		// against a later report is another batch.
		BatchReference: fmt.Sprintf("mvnoc-%s-%.12s-%s", account, src.SHA256, date),
		SourceAccount:  "MVNO-C account " + account,
		SourceFileName: path.Base(src.Path), SourceFileSHA256: src.SHA256, SnapshotAt: src.ModTime, Rows: rows,
	}
	return out, nil
}

// readTable parses a comma-separated file. A row whose width differs from the
// header's is an error, so a cut-short file is never half imported.
func readTable(data []byte) (header []string, rows [][]string, err error) {
	r := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(data, []byte("\ufeff"))))
	all, err := r.ReadAll()
	if err != nil {
		return nil, nil, err // names the line and column, never the content
	}
	if len(all) == 0 {
		return nil, nil, errors.New("the file is empty")
	}
	for _, rec := range all {
		for i := range rec {
			rec[i] = strings.TrimSpace(rec[i])
		}
	}
	return all[0], all[1:], nil
}

func columnIndex(header []string) map[string]int {
	at := make(map[string]int, len(header))
	for i, h := range header {
		at[h] = i
	}
	return at
}

func parseSIMs(data []byte) ([]SIMRow, error) {
	header, records, err := readTable(data)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnknownLayout, err)
	}
	columns := strings.Join(header, ",")
	for _, l := range simLayouts {
		if columns != l.columns {
			continue
		}
		at := columnIndex(header)
		rows := make([]SIMRow, 0, len(records))
		for _, rec := range records {
			row := SIMRow{ICCID: rec[at[l.iccid]], SIMType: "PHYSICAL"}
			if l.code != "" {
				row.SIMType = "ESIM"
				// Without a usable code the row does not prove an eSIM; an
				// empty type is quarantined when the batch is staged.
				if !strings.HasPrefix(strings.ToUpper(rec[at[l.code]]), "LPA:1$") ||
					(l.esim != "" && !strings.EqualFold(rec[at[l.esim]], "Yes")) {
					row.SIMType = ""
				}
			}
			rows = append(rows, row)
		}
		if len(rows) == 0 {
			return nil, fmt.Errorf("%w: it has no SIM rows", ErrUnknownLayout)
		}
		return rows, nil
	}
	return nil, ErrUnknownLayout
}

// parseLineReport returns the state of each SIM on the report, by ICCID.
// Every line must belong to the account the report is named after.
func parseLineReport(data []byte, account string) (map[string]string, int, error) {
	header, records, err := readTable(data)
	if err != nil {
		return nil, 0, fmt.Errorf("%w: %w", ErrNoLineReport, err)
	}
	at := columnIndex(header)
	iccid, ok1 := at["ICCID"]
	state, ok2 := at["SUBSCRIBER_STATE"]
	owner, ok3 := at["TENANT_ID"]
	if !ok1 || !ok2 || !ok3 {
		return nil, 0, fmt.Errorf("%w: a column is missing (ICCID, SUBSCRIBER_STATE, TENANT_ID)", ErrNoLineReport)
	}
	out := make(map[string]string, len(records))
	for _, rec := range records {
		if rec[owner] != account {
			return nil, 0, fmt.Errorf("%w: it holds a line of another account", ErrNoLineReport)
		}
		if d := digits(rec[iccid]); d != "" {
			out[d] = rec[state]
		}
	}
	return out, len(records), nil
}

func digits(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, s)
}
