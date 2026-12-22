package stockcount

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// Synthetic ICCIDs only.
const (
	a = "89012401980000000001"
	b = "89012401980000000002"
)

func TestClassifyKeepsTheFirstLineOfEachICCID(t *testing.T) {
	got := Classify([]string{a, "8901 2401 9800 0000 0001", b, "not-an-iccid", "8901-2401-9800-0000-0002", "", a})
	want := []Line{
		{1, a, a, LineValid},
		{2, "8901 2401 9800 0000 0001", a, LineDuplicate},
		{3, b, b, LineValid},
		{4, "not-an-iccid", "", LineInvalid},
		{5, "8901-2401-9800-0000-0002", b, LineDuplicate},
		{6, "", "", LineInvalid},
		{7, a, a, LineDuplicate},
	}
	if len(got) != len(want) {
		t.Fatalf("%d lines", len(got))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("line %d: %+v, want %+v", i+1, got[i], want[i])
		}
	}
}

func TestClassifyUsesTheImportICCIDRule(t *testing.T) {
	for _, raw := range []string{"12345", strings.Repeat("1", 23), "8901240198000000000F", "89012401\t980000000001"} {
		if l := Classify([]string{raw}); l[0].Outcome != LineInvalid {
			t.Errorf("%q: %s, want INVALID", raw, l[0].Outcome)
		}
	}
	long := strings.Repeat("x", 500)
	if l := Classify([]string{long}); len(l[0].SubmittedICCID) != 64 {
		t.Errorf("submitted ICCID kept %d characters, want 64", len(l[0].SubmittedICCID))
	}
}

func valid() Submission {
	return Submission{CountReference: " count-1 ", LocationCode: " wh-a ", CountedBy: " counter ",
		CountedAt: time.Date(2026, 12, 20, 10, 0, 0, 0, time.FixedZone("x", 3600)), DeclaredTotal: 2, ICCIDs: []string{a, b}}
}

var now = time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)

func TestValidateNormalisesTheHeader(t *testing.T) {
	s := valid()
	if err := s.Validate(now); err != nil {
		t.Fatal(err)
	}
	if s.CountReference != "count-1" || s.LocationCode != "WH-A" || s.CountedBy != "counter" || s.CountedAt.Location() != time.UTC {
		t.Fatalf("%+v", s)
	}
}

func TestValidateRefuses(t *testing.T) {
	many := make([]string, MaxLines+1)
	for i := range many {
		many[i] = a
	}
	for name, c := range map[string]struct {
		edit func(*Submission)
		want error
	}{
		"control total":   {func(s *Submission) { s.DeclaredTotal = 3 }, ErrControlTotal},
		"no ICCID":        {func(s *Submission) { s.ICCIDs, s.DeclaredTotal = nil, 0 }, ErrTooManyLines},
		"50,001 ICCIDs":   {func(s *Submission) { s.ICCIDs, s.DeclaredTotal = many, len(many) }, ErrTooManyLines},
		"future":          {func(s *Submission) { s.CountedAt = now.Add(time.Second) }, ErrInvalidCount},
		"no counted_at":   {func(s *Submission) { s.CountedAt = time.Time{} }, ErrInvalidCount},
		"no reference":    {func(s *Submission) { s.CountReference = "  " }, ErrInvalidCount},
		"long reference":  {func(s *Submission) { s.CountReference = strings.Repeat("r", 201) }, ErrInvalidCount},
		"no counted_by":   {func(s *Submission) { s.CountedBy = "" }, ErrInvalidCount},
		"no location":     {func(s *Submission) { s.LocationCode = " " }, ErrInvalidCount},
		"long location":   {func(s *Submission) { s.LocationCode = strings.Repeat("L", 101) }, ErrInvalidCount},
		"non-ASCII":       {func(s *Submission) { s.LocationCode = "LAGER-Ö" }, ErrInvalidCount},
		"control char":    {func(s *Submission) { s.LocationCode = "WH\tA" }, ErrInvalidCount},
		"total mismatch2": {func(s *Submission) { s.DeclaredTotal = 1 }, ErrControlTotal},
	} {
		s := valid()
		c.edit(&s)
		if err := s.Validate(now); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
	s := valid()
	s.ICCIDs = many[:MaxLines]
	s.DeclaredTotal = MaxLines
	if err := s.Validate(now); err != nil {
		t.Fatalf("50,000 ICCIDs: %v", err)
	}
}

func TestFingerprintBindsTheWholePayload(t *testing.T) {
	base := valid()
	_ = base.Validate(now)
	fp := base.Fingerprint()
	same := valid()
	_ = same.Validate(now)
	if same.Fingerprint() != fp {
		t.Fatal("the same payload must have the same fingerprint")
	}
	for name, edit := range map[string]func(*Submission){
		"ICCID":      func(s *Submission) { s.ICCIDs = []string{a, "89012401980000000003"} },
		"order":      func(s *Submission) { s.ICCIDs = []string{b, a} },
		"formatting": func(s *Submission) { s.ICCIDs = []string{a, "8901 2401 9800 0000 0002"} },
		"location":   func(s *Submission) { s.LocationCode = "WH-B" },
		"counted_by": func(s *Submission) { s.CountedBy = "other" },
		"counted_at": func(s *Submission) { s.CountedAt = s.CountedAt.Add(time.Minute) },
	} {
		s := valid()
		_ = s.Validate(now)
		edit(&s)
		if s.Fingerprint() == fp {
			t.Errorf("%s change kept the fingerprint", name)
		}
	}
}

func TestFilters(t *testing.T) {
	for _, c := range Categories {
		if !ValidCategory(c) {
			t.Errorf("%s", c)
		}
	}
	if ValidCategory("SOLD") || ValidScope("TENANT") || ValidOutcome("LOST") || ValidID("x") || ValidBrand("") {
		t.Fatal("unknown filter accepted")
	}
}
