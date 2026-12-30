package privacy

import (
	"errors"
	"testing"
	"time"
)

var now = time.Date(2027, 1, 31, 15, 0, 0, 0, time.UTC)

func TestAnswerIsDueWithinAMonth(t *testing.T) {
	r, err := New(Export, "", now)
	if err != nil || r.ReceivedOn != "2027-01-31" || r.DueOn != "2027-02-28" {
		t.Fatalf("%+v, %v", r, err)
	}
	if r, err = New(Erase, "2027-01-10", now); err != nil || r.DueOn != "2027-02-07" {
		t.Fatalf("earlier letter: %+v, %v", r, err)
	}
	for _, bad := range [][2]string{{"COPY", ""}, {Export, "2027-02-02"}, {Export, "2026-11-01"}, {Export, "31/01/2027"}} {
		if _, err := New(bad[0], bad[1], now); !errors.Is(err, ErrInvalid) {
			t.Errorf("%v: %v", bad, err)
		}
	}
}

func TestWhoMayErase(t *testing.T) {
	r := &Request{Kind: Erase, Status: Open, CreatedBy: "a", CheckedBy: "b"}
	if err := r.MayErase("c", false); !errors.Is(err, ErrNotVerified) {
		t.Errorf("not verified: %v", err)
	}
	r.Verified = true
	for actor, want := range map[string]error{"a": ErrSecondPerson, "b": ErrSecondPerson, "c": nil} {
		if err := r.MayErase(actor, false); !errors.Is(err, want) {
			t.Errorf("%s: %v", actor, err)
		}
	}
	if err := r.MayErase("a", true); err != nil {
		t.Errorf("alone: %v", err)
	}
	if err := r.MayExport(); !errors.Is(err, ErrState) {
		t.Errorf("a copy for an erasure request: %v", err)
	}
}

func TestClose(t *testing.T) {
	for name, c := range map[string]struct {
		r               Request
		status, refusal string
		want            error
	}{
		"no copy yet":                   {Request{Kind: Export, Status: Open}, Done, "", ErrNoCopy},
		"copy with a part missing":      {Request{Kind: Export, Status: Open, ExportedAt: &now, ExportMissing: "bills"}, Done, "", ErrIncomplete},
		"copy given":                    {Request{Kind: Export, Status: Open, ExportedAt: &now}, Done, "", nil},
		"not erased yet":                {Request{Kind: Erase, Status: Open}, Done, "", ErrState},
		"carrier asked":                 {Request{Kind: Erase, Status: Carrier}, Done, "", nil},
		"refused after erasure":         {Request{Kind: Erase, Status: Carrier}, Refused, "MUST_KEEP", ErrState},
		"refused":                       {Request{Kind: Erase, Status: Open}, Refused, "MUST_KEEP", nil},
		"refused without a known cause": {Request{Kind: Erase, Status: Open}, Refused, "", ErrInvalid},
		"withdrawn":                     {Request{Kind: Erase, Status: Open}, Withdrawn, "OTHER", nil},
		"closed already":                {Request{Kind: Export, Status: Done, ExportedAt: &now}, Done, "", ErrState},
	} {
		if err := c.r.Close(c.status, c.refusal, "Letter 12", "me", now); !errors.Is(err, c.want) {
			t.Errorf("%s: %v", name, err)
		} else if err == nil && (c.r.ClosedAt == nil || c.r.ClosedBy != "me" || c.r.Refusal != "" != (c.status == Refused)) {
			t.Errorf("%s: %+v", name, c.r)
		}
	}
	r := Request{Kind: Erase, Status: Open}
	if err := r.Close(Withdrawn, "", " no ", "me", now); !errors.Is(err, ErrInvalid) || r.Status != Open {
		t.Errorf("no note: %v", err)
	}
}
