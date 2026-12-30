package missedpayment

import (
	"errors"
	"fmt"
	"testing"
	"time"
)

func day(d int) time.Time { return time.Date(2027, 1, d, 0, 0, 0, 0, time.UTC) }

func kinds(steps []Step) (out string) {
	for _, s := range steps {
		out += fmt.Sprintf("%s%d ", s.Kind, s.Day)
	}
	return out
}

func TestScheduleDays(t *testing.T) {
	t.Parallel()
	warned := day(2)
	c := Case{DayZero: day(1), Schedule: DefaultSchedule, Status: Open, Warning: Warning{On: &warned}}
	for today, want := range map[int]string{
		1: "", 2: "RETRY1 ", 3: "RETRY1 ", 4: "RETRY1 RETRY3 ", 6: "RETRY1 RETRY3 RETRY5 ",
		7: "RETRY1 RETRY3 RETRY5 ", 8: "RETRY1 RETRY3 RETRY5 SUSPEND0 ", 31: "RETRY1 RETRY3 RETRY5 SUSPEND0 ",
	} {
		if got := kinds(c.Due(day(today))); got != want {
			t.Errorf("1 January bill, %d January: %q, want %q", today, got, want)
		}
	}
}

// The customer has six full days after the warning, however late it was.
func TestNoSuspensionBeforeTheWarning(t *testing.T) {
	t.Parallel()
	c := Case{DayZero: day(1), Schedule: DefaultSchedule, Status: Open, Warning: Warning{Round: 1}}
	if c.WarnDue(day(1)) || !c.WarnDue(day(2)) {
		t.Error("the warning is due on 2 January")
	}
	if got := kinds(c.Due(day(40))); got != "RETRY1 RETRY3 RETRY5 " {
		t.Errorf("not warned: %q", got)
	}
	if n := c.WarningNotice(day(10)); !n.SuspendOn.Equal(day(16)) {
		t.Errorf("warned on the 10th, told %s", n.SuspendOn)
	}
	late := day(10)
	c.Warning.On, c.Warning.MessageID = &late, "m"
	if got := kinds(c.Due(day(15))); got != "RETRY1 RETRY3 RETRY5 " {
		t.Errorf("five days after the warning: %q", got)
	}
	if got := kinds(c.Due(day(16))); got != "RETRY1 RETRY3 RETRY5 SUSPEND0 " {
		t.Errorf("six days after the warning: %q", got)
	}
	before := c.WarningNotice(day(10)).Reference
	on := day(20)
	c.CountFrom(&on) // switched on again: the old date is void
	if c.Warning.On != nil || c.WarnDue(day(20)) || !c.WarnDue(day(21)) || c.WarningNotice(day(21)).Reference == before {
		t.Errorf("after switching on again: %+v", c.Warning)
	}
}

// Day 30 counts from the bill; a late suspension keeps its full 23 days.
func TestCancelOnlyAfterSuspension(t *testing.T) {
	t.Parallel()
	c := Case{DayZero: day(1), Schedule: DefaultSchedule, Status: Open}
	if err := c.Complete(Cancel, day(31), day(31)); !errors.Is(err, ErrConflict) {
		t.Fatalf("cancel before suspension: %v", err)
	}
	if err := c.Complete(Suspend, day(8), day(8)); err != nil {
		t.Fatal(err)
	}
	if got := c.CancelOn(); !got.Equal(day(31)) {
		t.Errorf("suspended on time: cancel on %s, want 31 January", got)
	}
	late := day(20)
	c.SuspendedOn = &late
	if got := c.CancelOn(); !got.Equal(day(20 + 23)) {
		t.Errorf("suspended late: cancel on %s, want 12 February", got)
	}
	if got := kinds(c.Due(day(42))); got != "" {
		t.Errorf("too early: %q", got)
	}
	if got := kinds(c.Due(day(43))); got != "CANCEL0 " {
		t.Errorf("due: %q", got)
	}
	c.PaidAt = &late
	if got := kinds(c.Due(day(60))); got != "" {
		t.Errorf("a paid bill has nothing due: %q", got)
	}
}

// 04:00 UTC on the 2nd is still the 1st in New York.
func TestDayZero(t *testing.T) {
	t.Parallel()
	s := Settings{Timezone: "America/New_York", Schedule: DefaultSchedule}
	at := day(2).Add(4 * time.Hour)
	due, on := day(5), day(9)
	for name, c := range map[string]struct {
		due, starts *time.Time
		want        time.Time
	}{
		"issued": {nil, nil, day(1)}, "due later": {&due, nil, day(5)}, "switched on later": {&due, &on, day(9)},
	} {
		s.StartsOn = c.starts
		got, err := NewCase(s, Bill{IssuedAt: at, DueDate: c.due})
		if err != nil || !got.DayZero.Equal(c.want) {
			t.Errorf("%s: %v %v, want %s", name, got, err, c.want)
		}
	}
}

func TestScheduleIsChecked(t *testing.T) {
	t.Parallel()
	for _, s := range []Schedule{{1, []int{3, 1}, 7, 30}, {1, []int{0}, 7, 30}, {1, []int{7}, 7, 30}, {1, nil, 7, 7}, {0, nil, 0, 5},
		{7, nil, 7, 30}, {-1, nil, 7, 30}} {
		if err := s.Check(); !errors.Is(err, ErrInvalid) {
			t.Errorf("%+v was accepted", s)
		}
	}
	if err := DefaultSchedule.Check(); err != nil {
		t.Error(err)
	}
}
