package safeconnections

import (
	"errors"
	"testing"
	"time"
)

func norm(s string) (string, error) {
	d := ""
	for _, r := range s {
		if r >= '0' && r <= '9' {
			d += string(r)
		}
	}
	if len(d) == 11 && d[0] == '1' {
		d = d[1:]
	}
	if len(d) != 10 {
		return "", errors.New("bad")
	}
	return d, nil
}

// 64.6402(a): close of business two business days after receipt; weekends do
// not count (no company holidays are defined yet).
func TestDeadline(t *testing.T) {
	ny, _ := time.LoadLocation(DeadlineZone)
	cases := []struct{ received, due string }{
		{"2026-12-21 10:00", "2026-12-23 17:00"}, // Monday -> Wednesday
		{"2026-12-21 18:30", "2026-12-23 17:00"}, // after hours still counts from that day
		{"2026-12-24 09:00", "2026-12-28 17:00"}, // Thursday -> Monday
		{"2026-12-26 12:00", "2026-12-29 17:00"}, // Saturday -> Tuesday
	}
	for _, c := range cases {
		in, _ := time.ParseInLocation("2006-01-02 15:04", c.received, ny)
		want, _ := time.ParseInLocation("2006-01-02 15:04", c.due, ny)
		if got := Deadline(in); !got.Equal(want) {
			t.Errorf("received %s: due %s, want %s", c.received, got.In(ny), want)
		}
	}
}

func complete() *Case {
	return &Case{Status: StatusReceived, AuthStatus: AuthPending,
		Lines: []Line{{MSISDN: "+1 646 555 0100", Role: RoleSurvivor}, {MSISDN: "6465550101", Role: RoleAbuser}},
		Checklist: Checklist{ReliefRequested: true, NamesProvided: true, ContactMethod: "SMS", ContactLanguage: "es-US",
			EvidenceType: "PROTECTIVE_ORDER"}}
}

func TestCompletenessFollows64_6401a(t *testing.T) {
	c := complete()
	if err := c.Validate(norm); err != nil || c.Lines[0].MSISDN != "6465550100" {
		t.Fatalf("validate %v %+v", err, c.Lines)
	}
	if m := c.MissingElements(); len(m) != 0 {
		t.Fatalf("complete request missing %v", m)
	}
	c.Lines = append(c.Lines, Line{MSISDN: "6465550102", Role: RoleInCare})
	c.Checklist.Represented = true
	if m := c.MissingElements(); len(m) != 2 {
		t.Fatalf("in-care line without affidavit and representative without details: %v", m)
	}
	only := complete()
	only.Lines = only.Lines[1:]
	if m := only.MissingElements(); len(m) != 1 {
		t.Fatalf("a request naming only the abuser's line: %v", m)
	}
	bad := complete()
	bad.Checklist.EvidenceType = "DIARY"
	if err := bad.Validate(norm); !errors.Is(err, ErrInvalidField) {
		t.Fatalf("unknown evidence type: %v", err)
	}
	dup := complete()
	dup.Lines[1].MSISDN = "6465550100"
	if err := dup.Validate(norm); !errors.Is(err, ErrInvalidCase) {
		t.Fatalf("same number twice: %v", err)
	}
	noMethod := complete()
	noMethod.AuthStatus = AuthVerified
	if err := noMethod.Validate(norm); !errors.Is(err, ErrInvalidField) {
		t.Fatalf("verified without a method: %v", err)
	}
}

func TestRefreshSetsTheDeadlineOnceComplete(t *testing.T) {
	now := time.Date(2026, 12, 21, 15, 0, 0, 0, time.UTC)
	c := complete()
	c.Checklist.EvidenceType = ""
	c.Refresh(now)
	if c.Status != StatusReceived || c.CompletedAt != nil || len(c.Missing) != 1 {
		t.Fatalf("incomplete: %+v", c)
	}
	c.Checklist.EvidenceType = "POLICE_REPORT"
	later := now.Add(24 * time.Hour)
	c.Refresh(later)
	if c.Status != StatusComplete || c.CompletedAt == nil || !c.DueAt.Equal(Deadline(later)) {
		t.Fatalf("complete: %+v", c)
	}
}

func TestCloseRules(t *testing.T) {
	now := time.Now()
	c := complete()
	c.Refresh(now)
	if err := c.Close(StatusSeparated, "", false, now); !errors.Is(err, ErrCannotClose) {
		t.Fatalf("separated without authentication: %v", err)
	}
	if err := c.Close(StatusNotFeasible, "TECHNICAL", false, now); !errors.Is(err, ErrCannotClose) {
		t.Fatalf("not feasible without alternatives: %v", err)
	}
	if err := c.Close(StatusRejected, "BECAUSE", true, now); !errors.Is(err, ErrCannotClose) {
		t.Fatalf("unknown reason: %v", err)
	}
	c.AuthStatus, c.AuthMethod = AuthVerified, "LINE_USER_CHECK"
	if err := c.Close(StatusSeparated, "ignored", false, now); err != nil || c.CloseReason != "" || c.Open() {
		t.Fatalf("separated: %v %+v", err, c)
	}
	if err := c.Close(StatusWithdrawn, "", false, now); !errors.Is(err, ErrClosed) {
		t.Fatalf("closed twice: %v", err)
	}
	r := complete()
	r.Refresh(now)
	if err := r.Close(StatusRejected, "SUSPECTED_FRAUD", true, now); err != nil {
		t.Fatalf("rejected: %v", err)
	}
}
