package ticket

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestTextRefusesCardNumbers(t *testing.T) {
	for in, ok := range map[string]bool{
		"My card is 4111 1111 1111 1111 thanks": false,
		"4111-1111-1111-1111":                   false,
		"Amex 378282246310005":                  false,
		"SIM 8944538523001234567":               true, // 19 digits
		"IMEI 356938035643809":                  true,
		"Order 4111111111111112":                true, // fails the check digit
		"Call me on +1 512 555 0100":            true,
		"   ":                                   false,
		strings.Repeat("a", 101):                false,
	} {
		if _, err := Text("body", in, 100); (err == nil) != ok || err != nil && !errors.Is(err, ErrInvalid) {
			t.Errorf("%q: %v, want ok %v", in, err, ok)
		}
	}
}

func TestTicketMovesAndTargets(t *testing.T) {
	now := time.Date(2026, 12, 29, 9, 0, 0, 0, time.UTC)
	s := &Settings{Targets: map[string]Target{"HIGH": {Answer: 60, Solve: 240}}}
	x := Ticket{Status: Open, Priority: "HIGH"}
	x.Target(s, now)
	if !x.AnswerDue.Equal(now.Add(time.Hour)) || !x.SolveDue.Equal(now.Add(4*time.Hour)) {
		t.Fatal(x.AnswerDue, x.SolveDue)
	}
	move := func(to string, after time.Duration) {
		t.Helper()
		if err := x.Move(to, s, now.Add(after)); err != nil {
			t.Fatal(err)
		}
	}
	if err := x.Move(Closed, s, now); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	if got := x.NoteLate(now.Add(2 * time.Hour)); got == "" || !x.AnswerLate {
		t.Fatal(got)
	}
	// Two hours with the customer do not count.
	move(Waiting, 3*time.Hour)
	if got := x.NoteLate(now.Add(9 * time.Hour)); got != "" {
		t.Fatal(got)
	}
	move(InProgress, 5*time.Hour)
	if !x.SolveDue.Equal(now.Add(6*time.Hour)) || x.WaitingSince != nil {
		t.Fatal(x.SolveDue)
	}
	move(Solved, 7*time.Hour)
	if !x.SolveLate {
		t.Fatal("solved an hour late")
	}
	move(InProgress, 10*time.Hour)
	if x.SolvedAt != nil || x.SolveLate || !x.SolveDue.Equal(now.Add(14*time.Hour)) || !x.AnswerDue.Equal(now.Add(time.Hour)) {
		t.Fatalf("%+v", x)
	}
	// No targets of the brand: never late.
	y := Ticket{Status: Open, Priority: "LOW"}
	y.Target(s, now)
	if y.AnswerDue != nil || y.NoteLate(now.Add(1e6*time.Second)) != "" {
		t.Fatal("a target from nowhere")
	}
}

func TestSettings(t *testing.T) {
	for name, c := range map[string]struct {
		queues  []string
		targets map[string]Target
		ok      bool
	}{
		"nothing":        {nil, nil, true},
		"good":           {[]string{" Bills ", "Network"}, map[string]Target{"LOW": {Answer: 60}}, true},
		"same queue":     {[]string{"Bills", "bills"}, nil, false},
		"empty queue":    {[]string{" "}, nil, false},
		"no priority":    {nil, map[string]Target{"SOON": {}}, false},
		"answer is last": {nil, map[string]Target{"LOW": {Answer: 60, Solve: 30}}, false},
		"negative":       {nil, map[string]Target{"LOW": {Answer: -1}}, false},
	} {
		s := Settings{BrandID: "b", UpdatedBy: "p", Reason: "r", Queues: c.queues, Targets: c.targets}
		if err := s.Check(); (err == nil) != c.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}
