package oncall

import (
	"testing"
	"time"
)

var t0 = time.Date(2027, 1, 4, 0, 0, 0, 0, time.UTC)

func at(h int) time.Time { return t0.Add(time.Duration(h) * time.Hour) }

func TestGaps(t *testing.T) {
	shifts := []Shift{
		{Level: 1, StartsAt: at(-2), EndsAt: at(8)}, {Level: 1, StartsAt: at(8), EndsAt: at(16)},
		{Level: 2, StartsAt: at(16), EndsAt: at(24)}, // level 2 does not cover level 1
	}
	got := Gaps(shifts, at(0), at(24))
	if len(got) != 1 || got[0].From != at(16) || got[0].To != at(24) {
		t.Fatalf("gaps = %v", got)
	}
	if got := Gaps(shifts, at(0), at(16)); len(got) != 0 {
		t.Fatalf("covered time has gaps %v", got)
	}
	if got := Gaps(nil, at(0), at(1)); len(got) != 1 {
		t.Fatalf("an empty rota has gaps %v", got)
	}
}

func TestNext(t *testing.T) {
	yes := t0
	ann := Contact{ContactID: "a", PhoneConfirmedAt: &yes, EmailConfirmedAt: &yes}
	bob := Contact{ContactID: "b", EmailConfirmedAt: &yes}
	cat := Contact{ContactID: "c"} // confirmed nothing
	all := []Contact{ann, bob, cat}
	both := []string{SMS, Email}
	shifts := []Shift{{Level: 1, ContactID: "a", StartsAt: at(0), EndsAt: at(8)}, {Level: 2, ContactID: "c", StartsAt: at(0), EndsAt: at(8)},
		{Level: 3, ContactID: "b", StartsAt: at(0), EndsAt: at(8)}}
	for _, c := range []struct {
		name     string
		step     int
		now      time.Time
		working  []string
		wantStep int
		want     string
	}{
		{"level 1 first", 0, at(1), both, 1, "a"},
		{"level 2 cannot be reached, so 3", 1, at(1), both, 3, "b"},
		{"then everybody who can be", 3, at(1), both, 4, "ab"},
		{"and again", 4, at(1), both, 5, "ab"},
		{"the end of a shift is not on duty", 0, at(8), both, 4, "ab"},
		{"only texts work", 0, at(9), []string{SMS}, 4, "a"},
		{"nothing works", 0, at(1), nil, 4, ""},
	} {
		step, to := Next(c.step, shifts, all, c.working, c.now)
		got := ""
		for _, p := range to {
			got += p.ContactID
		}
		if step != c.wantStep || got != c.want {
			t.Errorf("%s: step %d to %q, want %d to %q", c.name, step, got, c.wantStep, c.want)
		}
	}
}

func TestWaitSlowsDown(t *testing.T) {
	if Wait(1, 5) != 5*time.Minute || Wait(6, 5) != 5*time.Minute || Wait(7, 5) != time.Hour {
		t.Fatal("wrong pause between steps")
	}
}

func TestContactCheck(t *testing.T) {
	c := Contact{Name: " Ann ", Phone: "+1 (500) 555-0123"}
	if err := c.Check(); err != nil || c.Phone != "+15005550123" || c.Name != "Ann" {
		t.Fatalf("%+v %v", c, err)
	}
	for _, bad := range []Contact{{Name: "A"}, {Name: "A", Phone: "07700900123"}, {Name: "A", Email: "x"}, {Name: "A", Email: "A <a@b.test>"}, {Name: "A", Phone: "+447700900123"}, {Phone: "+15005550123"}} {
		if bad.Check() == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}
