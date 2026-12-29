package sftpfiles

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"zoikonex/integration-ecosystem/internal/adapter/sftpfile"
	domcred "zoikonex/integration-ecosystem/internal/domain/credential"
)

// Column names are MVNO-C's (2026-12-28); every value is synthetic.
const (
	reportHeader = "USAGE_DATE,MSISDN,IMSI,TENANT_ID,BILLING_CODE,ACTIVE_STATUS,SUSPEND_STATUS,VOICE,SMS,GPRS,FLAG,SUBSCRIBER_STATE,ACTIVATION_DATE,SUSPEND_DATE,DEACTIVATION_DATE,BUNDLE_ID,EXPIRATION_DATE,ICCID,ZIPCODE,SUBSCRIBER_ID\n"
	reportLine   = "2026-12-26,5550100001,310990000000002,47,0001,1,0,0,0,0,NO_CDR,ACTIVE,,,,B,,8999000000000000012,00000,1\n"
	esimHeader   = "SIM,IMSI,PIN1,PUK1,PIN2,PUK2,QRActivationCode\n"
	esimFile     = esimHeader +
		"8999000000000000011,310990000000001,1111,11112222,3333,33334444,LPA:1$smdp.example.test$CODE-A\n" +
		"8999000000000000012,310990000000002,1111,11112222,3333,33334444,LPA:1$smdp.example.test$CODE-B\n" +
		"8999000000000000013,310990000000003,1111,11112222,3333,33334444,\n"
)

func simServer(files map[string]string) *fakeServer {
	return &fakeServer{files: files, entries: []sftpfile.Entry{
		{Name: "DSR_47_20261226.csv"}, {Name: "DSR_47_20261225.csv"}, {Name: "notes.txt"}, {Name: "DSR_47_20270101.csv", IsDir: true},
	}}
}

func simUsecase(s *fakeServer) *Usecase {
	return New(fakeConnectors{c: sftpConnector()}, &fakeCreds{cred: &domcred.Credential{Username: "u", Password: "p"}}, "zoikonex", s)
}

func TestUnitSIMBatchMarksSIMsAlreadyOnALineAndLeaksNoSecret(t *testing.T) {
	u := simUsecase(simServer(map[string]string{"sim_out/e.csv": esimFile, "subscriber_report/DSR_47_20261226.csv": reportHeader + reportLine}))
	e, err := u.SIMBatch(context.Background(), "c1", "sim_out/e.csv")
	if err != nil {
		t.Fatal(err)
	}
	want := []SIMRow{{ICCID: "8999000000000000011", SIMType: "ESIM"},
		{ICCID: "8999000000000000012", SIMType: "ESIM", ProviderStatus: "ACTIVE", OnCarrierLine: true},
		{ICCID: "8999000000000000013"}} // no activation code: not proven an eSIM
	if len(e.Batch.Rows) != 3 || e.Batch.Rows[0] != want[0] || e.Batch.Rows[1] != want[1] || e.Batch.Rows[2] != want[2] {
		t.Fatalf("rows %+v", e.Batch.Rows)
	}
	if e.Rows != 3 || e.OnCarrierLine != 1 || e.LineReport.Date != "2026-12-26" || e.LineReport.Lines != 1 ||
		e.Batch.BatchReference != "mvnoc-47-abababababab-20261226" || e.Batch.SourceAccount != "MVNO-C account 47" ||
		e.Batch.SourceFileName != "e.csv" || e.Batch.SnapshotAt.IsZero() {
		t.Fatalf("%+v", e)
	}
	body, _ := json.Marshal(e)
	for _, leak := range []string{"LPA", "CODE-", "11112222", "33334444", "310990", "5550100001"} {
		if strings.Contains(string(body), leak) {
			t.Errorf("the answer holds %q", leak)
		}
	}
}

func TestUnitSIMLayouts(t *testing.T) {
	const code = "LPA:1$smdp.example.test$X"
	for name, c := range map[string]struct{ file, want string }{
		"physical":        {"SIM,IMSI,PIN1,PUK1,PIN2,PUK2\n8999000000000000011,1,1,1,1,1\n", "PHYSICAL"},
		"byte order mark": {"\ufeffSIM,IMSI,PIN1,PUK1,PIN2,PUK2\r\n8999000000000000011,1,1,1,1,1\r\n", "PHYSICAL"},
		"eSIM with batch": {"BatchNumber,SIM,IMSI,PIN1,PUK1,PIN2,PUK2,ActivationCode\n9,8999000000000000011,1,1,1,1,1," + code + "\n", "ESIM"},
		"eSIM data only":  {simLayouts[3].columns + "\nP,M,V,,9,8999000000000000011,1,1,1,1,1,Yes,d,s,4,c," + code + "\n", "ESIM"},
		"eSIM column No":  {simLayouts[3].columns + "\nP,M,V,,9,8999000000000000011,1,1,1,1,1,No,d,s,4,c," + code + "\n", ""},
	} {
		rows, err := parseSIMs([]byte(c.file))
		if err != nil || len(rows) != 1 || rows[0].ICCID != "8999000000000000011" || rows[0].SIMType != c.want {
			t.Errorf("%s: %+v %v", name, rows, err)
		}
	}
	for name, file := range map[string]string{
		"unknown columns": "ICCID,STATUS\n8999000000000000011,FREE\n",
		"no rows":         esimHeader,
		"cut short":       esimHeader + "8999000000000000011,310\n",
		"empty":           "",
	} {
		if _, err := parseSIMs([]byte(file)); !errors.Is(err, ErrUnknownLayout) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestUnitSIMBatchRefusals(t *testing.T) {
	const report = "subscriber_report/DSR_47_20261226.csv"
	for name, c := range map[string]struct {
		path, report string
		want         error
	}{
		"another folder":         {"cdr/e.csv", reportHeader, ErrNotSIMFile},
		"climbing out":           {"sim_out/../cdr/e.csv", reportHeader, ErrNotSIMFile},
		"not a table":            {"sim_out/e.xlsx", reportHeader, ErrNotSIMFile},
		"report without columns": {"sim_out/e.csv", "A,B\n1,2\n", ErrNoLineReport},
		"another account's line": {"sim_out/e.csv", reportHeader + strings.Replace(reportLine, ",47,", ",70,", 1), ErrNoLineReport},
	} {
		s := simServer(map[string]string{"sim_out/e.csv": esimFile, report: c.report})
		if _, err := simUsecase(s).SIMBatch(context.Background(), "c1", c.path); !errors.Is(err, c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	s := simServer(map[string]string{"sim_out/e.csv": esimFile})
	s.entries = []sftpfile.Entry{{Name: "notes.txt"}}
	if _, err := simUsecase(s).SIMBatch(context.Background(), "c1", "sim_out/e.csv"); !errors.Is(err, ErrNoLineReport) {
		t.Errorf("no report: %v", err)
	}
}
