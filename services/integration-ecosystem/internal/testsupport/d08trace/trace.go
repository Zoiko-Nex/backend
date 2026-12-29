// Package d08trace records the steps of a simulated port-out or SIM-change
// request, in order and with their times, for the D08 evidence pack
// (Closure 04 C04-01). Only tests import it.
//
// A trace is always kept in memory so the test can assert the order of steps.
// When D08_TRACE_DIR is set it is also written there as one Markdown file per
// scenario:
//
//	D08_TRACE_DIR=/path/to/dir go test ./internal/usecase/... -run D08
package d08trace

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// Step is one thing that happened, at a time measured from the trace start.
type Step struct {
	At     time.Duration
	Name   string
	Detail string
}

// Trace is one scenario.
type Trace struct {
	Flow     string // PORT_OUT or SIM_CHANGE
	Scenario string
	start    time.Time
	now      func() time.Time
	mu       sync.Mutex
	steps    []Step
}

// Start begins a trace on the wall clock.
func Start(flow, scenario string) *Trace {
	return &Trace{Flow: flow, Scenario: scenario, start: time.Now(), now: time.Now}
}

// StartAt begins a trace on a test clock, for steps whose time the test sets.
func StartAt(flow, scenario string, start time.Time, now func() time.Time) *Trace {
	return &Trace{Flow: flow, Scenario: scenario, start: start, now: now}
}

// Add records a step now. Safe on a nil trace, so a fake can always call it.
func (t *Trace) Add(name, detail string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.steps = append(t.steps, Step{At: t.now().Sub(t.start), Name: name, Detail: detail})
}

// Steps returns a copy of the steps.
func (t *Trace) Steps() []Step {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]Step(nil), t.steps...)
}

// Has reports whether a step was recorded.
func (t *Trace) Has(name string) bool { return t.index(name) >= 0 }

// RequireOrder fails the test unless every named step happened, in this order.
func (t *Trace) RequireOrder(tb testing.TB, names ...string) {
	tb.Helper()
	last := -1
	for _, n := range names {
		i := t.index(n)
		if i < 0 {
			tb.Fatalf("%s/%s: step %q did not happen; steps: %s", t.Flow, t.Scenario, n, t.names())
		}
		if i < last {
			tb.Fatalf("%s/%s: step %q happened out of order; steps: %s", t.Flow, t.Scenario, n, t.names())
		}
		last = i
	}
}

// RequireAbsent fails the test if the named step happened.
func (t *Trace) RequireAbsent(tb testing.TB, name string) {
	tb.Helper()
	if t.Has(name) {
		tb.Fatalf("%s/%s: step %q must not happen; steps: %s", t.Flow, t.Scenario, name, t.names())
	}
}

// Between is the time from the first step a to the first step b.
func (t *Trace) Between(a, b string) time.Duration {
	s := t.Steps()
	ia, ib := t.index(a), t.index(b)
	if ia < 0 || ib < 0 {
		return -1
	}
	return s[ib].At - s[ia].At
}

func (t *Trace) index(name string) int {
	for i, s := range t.Steps() {
		if s.Name == name {
			return i
		}
	}
	return -1
}

func (t *Trace) names() string {
	var n []string
	for _, s := range t.Steps() {
		n = append(n, s.Name)
	}
	return strings.Join(n, " > ")
}

var unsafeName = regexp.MustCompile(`[^a-z0-9]+`)

// Write saves the trace with its outcome when D08_TRACE_DIR is set.
func (t *Trace) Write(tb testing.TB, outcome string) {
	tb.Helper()
	dir := os.Getenv("D08_TRACE_DIR")
	if dir == "" {
		return
	}
	var b strings.Builder
	fmt.Fprintf(&b, "### %s: %s\n\n", t.Flow, t.Scenario)
	fmt.Fprintf(&b, "Test: `%s`. Outcome: %s\n\n", tb.Name(), outcome)
	b.WriteString("| Time | Step | Detail |\n|---|---|---|\n")
	for _, s := range t.Steps() {
		fmt.Fprintf(&b, "| +%s | %s | %s |\n", s.At.Round(time.Microsecond), s.Name, strings.ReplaceAll(s.Detail, "|", "/"))
	}
	name := strings.Trim(unsafeName.ReplaceAllString(strings.ToLower(t.Flow+"-"+t.Scenario), "-"), "-") + ".md"
	if err := os.MkdirAll(dir, 0o755); err != nil {
		tb.Fatalf("trace dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(b.String()+"\n"), 0o644); err != nil {
		tb.Fatalf("trace write: %v", err)
	}
}
