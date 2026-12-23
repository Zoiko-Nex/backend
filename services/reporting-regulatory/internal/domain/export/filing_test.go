package export

import "testing"

// A filing records who filed it and the regulator's reference; neither may be
// missing (backend #114).
func TestSubmitRecordsTheFiling(t *testing.T) {
	for name, c := range map[string]struct{ by, ref string }{
		"no filer":     {"", "FCC-2026-001"},
		"no reference": {"ops@zoiko.example", " "},
	} {
		e := &RegulatoryExport{Status: StatusReady}
		if _, err := e.Submit(c.by, c.ref); err != ErrFilingRequired {
			t.Errorf("%s: got %v, want ErrFilingRequired", name, err)
		}
		if e.Status != StatusReady {
			t.Errorf("%s: export must stay READY, got %s", name, e.Status)
		}
	}
	e := &RegulatoryExport{Status: StatusReady, Version: 1}
	if _, err := e.Submit("ops@zoiko.example", "FCC-2026-001"); err != nil {
		t.Fatalf("submit: %v", err)
	}
	if e.Status != StatusSubmitted || e.SubmittedBy != "ops@zoiko.example" || e.FilingReference != "FCC-2026-001" || e.SubmittedAt == nil {
		t.Errorf("filing not recorded: %+v", e)
	}
}

// MarkReady takes no signature: an export stays unsigned until the platform
// signs it with its own key.
func TestMarkReadySetsNoSignature(t *testing.T) {
	e := &RegulatoryExport{Status: StatusGenerating, Version: 1}
	if _, err := e.MarkReady("reporting.export_contents/x", "ev_1", "pv_1"); err != nil {
		t.Fatalf("mark ready: %v", err)
	}
	if e.Signature != "" || e.SigningKeyID != "" {
		t.Errorf("signature must stay empty, got %q / %q", e.Signature, e.SigningKeyID)
	}
}
