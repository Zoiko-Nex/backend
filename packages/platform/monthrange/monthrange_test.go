package monthrange

import "testing"

func TestParse(t *testing.T) {
	start, end, err := Parse("2026-11", "2026-12")
	if err != nil || start.Format("2006-01-02") != "2026-11-01" || end.Format("2006-01-02") != "2027-01-01" {
		t.Fatalf("%v %v %v", start, end, err)
	}
	if _, _, err := Parse("2025-01", "2026-12"); err != nil {
		t.Errorf("24 months: %v", err)
	}
	for _, x := range [][2]string{{"", ""}, {"2026-12", "2026-11"}, {"2024-12", "2026-12"}, {"2026-1", "2026-02"}, {"2026-01-01", "2026-02"}} {
		if _, _, err := Parse(x[0], x[1]); err == nil {
			t.Errorf("%v was taken", x)
		}
	}
}
