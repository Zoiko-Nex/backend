package simimport

import (
	"testing"
	"time"
)

func TestClassifyGivesEveryRowAnOutcome(t *testing.T) {
	src := []SourceRow{
		{ICCID: "8901 2401 8711 5556 6664", SIMType: "physical"},                                        // 1 accepted, spaces allowed
		{ICCID: "89012401871155566664", SIMType: "ESIM"},                                                // 2 duplicate of row 1
		{ICCID: "8901240187115556667x", SIMType: "ESIM"},                                                // 3 bad ICCID
		{ICCID: "123", SIMType: "ESIM"},                                                                 // 4 too short
		{ICCID: "89012401871155566665", SIMType: "USIM"},                                                // 5 bad type
		{ICCID: "89012401871155566666", SIMType: "ESIM", EID: "E1"},                                     // 6 another tenant
		{ICCID: "89012401871155566667", SIMType: "ESIM", ProviderStatus: "AVAILABLE"},                   // 7 accepted
		{ICCID: "89012401871155566665", SIMType: "ESIM"},                                                // 8 duplicate of a quarantined ICCID
		{ICCID: "89012401871155566668", SIMType: "ESIM"},                                                // 9 another brand of the tenant
		{ICCID: "89012401871155566669", SIMType: "ESIM", ProviderStatus: "ACTIVE", OnCarrierLine: true}, // 10 already on a line
	}
	rows := Classify(src, map[string]bool{"89012401871155566666": true}, map[string]bool{"89012401871155566668": true})
	want := []struct{ outcome, reason string }{
		{OutcomeAccepted, ""}, {OutcomeDuplicate, ReasonDuplicateICCID}, {OutcomeQuarantined, ReasonInvalidICCID},
		{OutcomeQuarantined, ReasonInvalidICCID}, {OutcomeQuarantined, ReasonInvalidSIMType},
		{OutcomeQuarantined, ReasonOtherTenant}, {OutcomeAccepted, ""}, {OutcomeDuplicate, ReasonDuplicateICCID},
		{OutcomeQuarantined, ReasonOtherBrand}, {OutcomeQuarantined, ReasonOnCarrierLine},
	}
	if len(rows) != len(want) {
		t.Fatalf("%d rows", len(rows))
	}
	for i, w := range want {
		if rows[i].RowNumber != i+1 || rows[i].Outcome != w.outcome || rows[i].Reason != w.reason {
			t.Errorf("row %d: %+v, want %s/%s", i+1, rows[i], w.outcome, w.reason)
		}
	}
	if rows[0].ICCID != "89012401871155566664" || rows[0].SIMType != SIMTypePhysical || rows[6].ProviderStatus != "AVAILABLE" {
		t.Fatalf("normalisation: %+v %+v", rows[0], rows[6])
	}
	if rows[2].ICCID != "8901240187115556667x" {
		t.Fatal("a quarantined ICCID must be kept as given, for the reviewer")
	}
	a, q, d := Totals(rows)
	if a != 2 || q != 6 || d != 2 || a+q+d != len(src) {
		t.Fatalf("totals %d %d %d", a, q, d)
	}
}

func TestBatchHeaderIsRequired(t *testing.T) {
	ok := Batch{BatchReference: "mvnoc-2026-12-19", SourceAccount: "ZM USA", SourceFileName: "sims.csv",
		SourceFileSHA256: "A3F1" + "0000000000000000000000000000000000000000000000000000000000AB", SnapshotAt: time.Now()}
	if err := ok.Validate(1); err != nil || ok.SourceFileSHA256[:4] != "a3f1" {
		t.Fatalf("%v %s", err, ok.SourceFileSHA256)
	}
	for name, b := range map[string]Batch{
		"no reference": {SourceAccount: "a", SourceFileName: "f", SourceFileSHA256: ok.SourceFileSHA256, SnapshotAt: time.Now()},
		"bad hash":     {BatchReference: "r", SourceAccount: "a", SourceFileName: "f", SourceFileSHA256: "abc", SnapshotAt: time.Now()},
		"no snapshot":  {BatchReference: "r", SourceAccount: "a", SourceFileName: "f", SourceFileSHA256: ok.SourceFileSHA256},
	} {
		if err := b.Validate(1); err != ErrInvalidBatch {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := ok.Validate(0); err != ErrInvalidBatch {
		t.Error("an empty file is not a batch")
	}
}
