package recurring

import (
	"errors"
	"testing"
	"time"
)

func day(s string) time.Time { t, _ := time.Parse(time.DateOnly, s); return t }

func TestProrate(t *testing.T) {
	for _, c := range []struct {
		joined   string
		amount   int64
		days, in int
		want     int64
	}{
		{"2027-01-01", 3000, 31, 31, 3000}, // the 1st is the full month
		{"2027-01-16", 3100, 16, 31, 1600},
		{"2027-01-31", 3100, 1, 31, 100},
		{"2028-02-29", 2900, 1, 29, 100},  // leap year
		{"2027-04-20", 1999, 11, 30, 733}, // 732.97 rounds half up
	} {
		got, days, in, err := Prorate(Price{AmountMinorUnits: c.amount, CurrencyCode: "USD"}, day(c.joined))
		if err != nil || got != c.want || days != c.days || in != c.in {
			t.Errorf("%s: got %d for %d/%d days (%v), want %d for %d/%d", c.joined, got, days, in, err, c.want, c.days, c.in)
		}
	}
}

func offer(id string, bps int, combinable bool) Enrolment {
	return Enrolment{ID: id, Status: EnrolmentActive, Promotion: Promotion{Name: id, PercentBps: bps, MaxPaidCycles: 6,
		ProductIDs: []string{"plan"}, Combinable: combinable}}
}

func TestChooseDiscounts(t *testing.T) {
	s := &Subscription{Price: Price{ProductID: "plan", AmountMinorUnits: 4001, CurrencyCode: "USD"}}
	unpaid, used, other, ended := offer("a", 5000, false), offer("a", 5000, false), offer("a", 5000, false), offer("a", 5000, false)
	unpaid.Unpaid, used.PaidCycles, other.Promotion.ProductIDs, ended.Status = 1, 6, []string{"another"}, EnrolmentEnded
	for name, c := range map[string]struct {
		in   []Enrolment
		want int64
		n    int
	}{
		"half up":                      {[]Enrolment{offer("a", 5000, false)}, 2001, 1},
		"highest saving wins":          {[]Enrolment{offer("postal", 1500, true), offer("holiday", 5000, false)}, 2001, 1},
		"both must allow combining":    {[]Enrolment{offer("postal", 1500, true), offer("holiday", 5000, true)}, 2601, 2},
		"together never make it free":  {[]Enrolment{offer("a", 6000, true), offer("b", 5000, true)}, 2401, 1},
		"unpaid bill pauses the offer": {[]Enrolment{unpaid}, 0, 0},
		"all cycles used":              {[]Enrolment{used}, 0, 0},
		"plan outside the offer":       {[]Enrolment{other}, 0, 0},
		"ended offer gives nothing":    {[]Enrolment{ended}, 0, 0},
	} {
		got, err := ChooseDiscounts(s, c.in)
		var sum int64
		for _, d := range got {
			sum += d.AmountMinorUnits
		}
		if err != nil || sum != c.want || len(got) != c.n {
			t.Errorf("%s: got %v (%v), want %d in %d", name, got, err, c.want, c.n)
		}
	}
}

func TestResumeDoesNotBillSuspendedMonths(t *testing.T) {
	s := &Subscription{Status: SubActive, NextBillOn: day("2027-02-01")}
	if err := s.Suspend("unpaid", "u"); err != nil {
		t.Fatal(err)
	}
	if err := s.Resume("paid", "u", day("2027-04-10")); err != nil || !s.NextBillOn.Equal(day("2027-05-01")) {
		t.Fatalf("next bill %v (%v), want 1 May", s.NextBillOn, err)
	}
	if err := s.Resume("again", "u", day("2027-04-10")); !errors.Is(err, ErrConflict) {
		t.Fatalf("resuming an active plan: %v", err)
	}
}

func TestTodayUsesTheBrandsTimeZone(t *testing.T) {
	s := Settings{Timezone: "America/New_York"}
	got, err := s.Today(time.Date(2027, 2, 1, 4, 59, 0, 0, time.UTC)) // 23:59 on 31 January there
	if err != nil || !got.Equal(day("2027-01-31")) {
		t.Fatalf("got %v (%v)", got, err)
	}
	for _, bad := range []string{"", "Local", "Mars/Base"} {
		if _, err := (&Settings{Timezone: bad}).Today(time.Now()); !errors.Is(err, ErrInvalid) {
			t.Errorf("time zone %q: %v", bad, err)
		}
	}
}

func TestBalanceStatus(t *testing.T) {
	for _, c := range []struct {
		b    Balance
		want string
	}{
		{Balance{Due: 100}, Unpaid}, {Balance{Due: 100, Settled: 40}, PartlyPaid}, {Balance{Due: 100, Settled: 100}, Paid},
		{Balance{Due: 100, Settled: 40, WrittenOff: 60}, WrittenOff}, {Balance{Due: 0}, Credited},
	} {
		if got := c.b.Status(); got != c.want {
			t.Errorf("%+v: %s, want %s", c.b, got, c.want)
		}
	}
}
