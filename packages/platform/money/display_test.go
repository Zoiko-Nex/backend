package money

import "testing"

func TestToDisplayString(t *testing.T) {
	for _, c := range []struct {
		minor    int64
		currency string
		want     string
	}{
		{1999, "USD", "19.99"}, {5, "USD", "0.05"}, {0, "USD", "0.00"},
		{-50, "USD", "-0.50"}, {-1999, "USD", "-19.99"}, {-5, "KWD", "-0.005"}, {-500, "JPY", "-500"},
	} {
		if got := (Money{MinorUnits: c.minor, CurrencyCode: c.currency}).ToDisplayString(); got != c.want {
			t.Errorf("%d %s: %q, want %q", c.minor, c.currency, got, c.want)
		}
	}
}
