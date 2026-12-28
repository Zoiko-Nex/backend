package sftpfiles

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestUnitLinesReadsTheNewestReport(t *testing.T) {
	const newest = "subscriber_report/DSR_47_20261226.csv"
	read := func(report string) (*LineExport, error) {
		return simUsecase(simServer(map[string]string{newest: report})).Lines(context.Background(), "c1")
	}
	e, err := read(reportHeader + reportLine)
	if err != nil {
		t.Fatal(err)
	}
	want := CarrierLine{MSISDN: "5550100001", ICCID: "8999000000000000012", State: "ACTIVE", BillingCode: "0001", BundleID: "B"}
	if len(e.Lines) != 1 || e.Lines[0] != want || e.SourceAccount != "MVNO-C account 47" ||
		e.LineReport.Date != "2026-12-26" || e.LineReport.Lines != 1 {
		t.Fatalf("%+v", e)
	}
	if body, _ := json.Marshal(e); strings.Contains(string(body), "310990") {
		t.Error("the answer holds an IMSI")
	}

	for name, report := range map[string]string{
		"another account's line": reportHeader + strings.Replace(reportLine, ",47,", ",70,", 1),
		"no number column":       strings.Replace(reportHeader, "MSISDN", "NUMBER", 1) + reportLine,
		"cut short":              reportHeader + "2026-12-26,5550100001\n",
	} {
		if _, err := read(report); !errors.Is(err, ErrNoLineReport) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
