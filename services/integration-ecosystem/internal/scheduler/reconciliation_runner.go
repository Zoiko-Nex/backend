// Package scheduler implements the §28 background reconciliation runner.
//
// The runner ticks on an interval and executes reconciliation profiles that are
// due. What it must never do is decide the answer itself.
//
// It used to. executeProfile assigned TotalRecords=1000, MatchedRecords=1000,
// DiscrepancyRecords=0, Status=MATCHED with a comment saying a production
// adapter would call the real engine, and it was wired live in main. So the
// service logged a clean three-way match every fifteen minutes for a comparison
// that had never been performed, and INT-REC-004 — material exceptions can block
// period close — was answered with a number nobody had computed.
//
// A reconciliation that cannot run is an exception with an owner (INT-REC-003),
// not a pass. With no engine configured the run is recorded as
// ENGINE_UNAVAILABLE and raises an incident.
package scheduler

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"
)

// ReconciliationStatus values align with the reconciliation_runs CHECK
// constraint. They previously did not: the Go constant was BREAK while the
// column only accepted DISCREPANCY_FOUND, so a discrepancy could never have been
// persisted even once a writer existed.
type ReconciliationStatus string

const (
	StatusRunning ReconciliationStatus = "RUNNING"
	StatusMatched ReconciliationStatus = "MATCHED"
	// StatusDiscrepancy is raised when the engine finds breaks beyond tolerance.
	StatusDiscrepancy ReconciliationStatus = "DISCREPANCY_FOUND"
	StatusFailed      ReconciliationStatus = "FAILED"
	// StatusEngineUnavailable means the profile was due and nothing was
	// configured to reconcile it. It is not a match and is never reported as one.
	StatusEngineUnavailable ReconciliationStatus = "ENGINE_UNAVAILABLE"
	// StatusIncompleteCoverage means the comparison ran, found nothing wrong in
	// what it could see, and could not see everything the profile requires.
	//
	// Distinct from MATCHED, which asserts the profile's own question was
	// answered. A two-way comparison recorded as a three-way match is how a
	// missing ledger becomes a clean bill of health.
	StatusIncompleteCoverage ReconciliationStatus = "INCOMPLETE_COVERAGE"
)

// Result is what a reconciliation engine returns for one period.
//
// Monetary variance is integer minor units plus an ISO 4217 code (INT-MON-001).
// It was a float64.
type Result struct {
	TotalRecords       int
	MatchedRecords     int
	DiscrepancyRecords int
	VarianceMinorUnits int64
	CurrencyCode       string

	// LegsExpected and LegsCompared are what stop a partial comparison being
	// recorded as a complete one (INT-REC-001).
	//
	// This service can read platform state and the provider's own account; the
	// authoritative ledger belongs to finance-fabric-ledger. A run that compared
	// two of three legs found what it found — that number is true — but it did
	// not answer the question a three-way profile asked, and MATCHED asserts it
	// did. So the engine reports coverage and the runner refuses the claim.
	//
	// Empty LegsExpected means an engine that does not report coverage, and is
	// treated as full coverage: an engine written before this existed should not
	// have its results silently downgraded.
	LegsExpected []string
	LegsCompared []string
}

// FullyCovered reports whether every expected leg was compared.
func (r Result) FullyCovered() bool {
	if len(r.LegsExpected) == 0 {
		return true
	}
	compared := make(map[string]bool, len(r.LegsCompared))
	for _, leg := range r.LegsCompared {
		compared[leg] = true
	}
	for _, leg := range r.LegsExpected {
		if !compared[leg] {
			return false
		}
	}
	return true
}

// Engine performs the actual comparison. INT-REC-001: where a ledger effect
// exists this is a three-way match across ZoikoNex domain state, the provider
// statement and the authoritative ledger.
//
// No implementation ships in this service yet. That is the point of
// ENGINE_UNAVAILABLE: the gap is recorded and escalated rather than papered over.
type Engine interface {
	RunThreeWay(ctx context.Context, profile ProfileDef, periodStart, periodEnd time.Time) (Result, error)
}

// RunStore persists run records. INT-REC-003 requires an exception to have an
// owner, materiality, aging and evidence — none of which survives a process
// restart if runs only ever live in a slice, which is where they used to live.
type RunStore interface {
	RecordReconciliationRun(ctx context.Context, rec RunRecord) error
}

// IncidentRaiser escalates a run that did not produce a clean comparison.
type IncidentRaiser interface {
	RaiseIncident(ctx context.Context, tenantID, partnerName, severity, title, description string) error
}

// ProfileSource supplies the profiles due for reconciliation. Profiles are
// configuration and belong in the control plane; the runner previously carried
// one hardcoded literal registered from main.
type ProfileSource interface {
	ListActiveReconciliationProfiles(ctx context.Context) ([]ProfileDef, error)
}

// RunRecord summarises a single reconciliation run execution.
type RunRecord struct {
	RunID              string               `json:"run_id"`
	ProfileID          string               `json:"profile_id"`
	TenantID           string               `json:"tenant_id"`
	PeriodStart        time.Time            `json:"period_start"`
	PeriodEnd          time.Time            `json:"period_end"`
	Status             ReconciliationStatus `json:"status"`
	TotalRecords       int                  `json:"total_records"`
	MatchedRecords     int                  `json:"matched_records"`
	DiscrepancyRecords int                  `json:"discrepancy_records"`
	VarianceMinorUnits int64                `json:"variance_minor_units"`
	CurrencyCode       string               `json:"currency_code,omitempty"`
	LegsExpected       []string             `json:"legs_expected,omitempty"`
	LegsCompared       []string             `json:"legs_compared,omitempty"`
	ErrorMessage       string               `json:"error_message,omitempty"`
	ExecutedAt         time.Time            `json:"executed_at"`
	CompletedAt        *time.Time           `json:"completed_at,omitempty"`
}

// ProfileDef describes a reconciliation profile known to the scheduler.
type ProfileDef struct {
	ProfileID     string
	TenantID      string
	DomainName    string
	PartnerName   string
	IntervalHours int
	// ToleranceMinorUnits is the variance below which a run still counts as
	// matched, in minor units of CurrencyCode (INT-MON-001).
	ToleranceMinorUnits int64
	CurrencyCode        string
	LastRunAt           *time.Time
}

// ReconciliationRunner executes reconciliation profiles that are due.
type ReconciliationRunner struct {
	mu         sync.Mutex
	profiles   []ProfileDef
	activeRuns map[string]bool // profileID → in-progress guard (idempotency)
	runs       []RunRecord

	interval  time.Duration
	engine    Engine
	store     RunStore
	incidents IncidentRaiser
	source    ProfileSource
	logger    *slog.Logger
	stopCh    chan struct{}
}

// Deps are the collaborators the runner needs. Every one is optional, and the
// runner degrades honestly without each: no engine means ENGINE_UNAVAILABLE, no
// store means the run is logged but not persisted, no incident raiser means it
// is logged at ERROR without a ticket. None of them means a fabricated match.
type Deps struct {
	Engine    Engine
	Store     RunStore
	Incidents IncidentRaiser
	Source    ProfileSource
	Logger    *slog.Logger
}

// NewReconciliationRunner creates a runner that polls on the given interval.
func NewReconciliationRunner(interval time.Duration, deps Deps) *ReconciliationRunner {
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &ReconciliationRunner{
		activeRuns: make(map[string]bool),
		interval:   interval,
		engine:     deps.Engine,
		store:      deps.Store,
		incidents:  deps.Incidents,
		source:     deps.Source,
		logger:     logger,
		stopCh:     make(chan struct{}),
	}
}

// RegisterProfile adds a reconciliation profile to the scheduler. Kept for tests
// and for a profile that has no control-plane row yet; the ProfileSource is the
// production path.
func (r *ReconciliationRunner) RegisterProfile(p ProfileDef) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.profiles = append(r.profiles, p)
}

// Start launches the background runner. It blocks until ctx is cancelled.
func (r *ReconciliationRunner) Start(ctx context.Context) {
	ticker := time.NewTicker(r.interval)
	defer ticker.Stop()

	if r.engine == nil {
		// Said once at startup rather than only per due profile, so the absence is
		// visible before the first profile comes due.
		r.logger.ErrorContext(ctx, "reconciliation runner started with no engine configured — "+
			"due profiles will be recorded ENGINE_UNAVAILABLE and raise incidents, not reconciled (INT-REC-001)")
	}
	r.logger.InfoContext(ctx, "reconciliation runner started",
		slog.Duration("interval", r.interval),
		slog.Bool("engine_configured", r.engine != nil),
		slog.Bool("persistence_configured", r.store != nil))

	for {
		select {
		case <-ctx.Done():
			r.logger.InfoContext(ctx, "reconciliation runner stopping: context cancelled")
			return
		case <-r.stopCh:
			r.logger.InfoContext(ctx, "reconciliation runner stopping: stop signal received")
			return
		case t := <-ticker.C:
			r.tick(ctx, t)
		}
	}
}

// Stop signals the runner to stop.
func (r *ReconciliationRunner) Stop() {
	close(r.stopCh)
}

// tick refreshes profiles from the control plane and triggers those that are due.
func (r *ReconciliationRunner) tick(ctx context.Context, now time.Time) {
	r.refreshProfiles(ctx)

	r.mu.Lock()
	defer r.mu.Unlock()

	for i := range r.profiles {
		p := &r.profiles[i]
		if !r.isDue(p, now) {
			continue
		}
		if r.activeRuns[p.ProfileID] {
			r.logger.DebugContext(ctx, "reconciliation profile already in progress, skipping",
				slog.String("profile_id", p.ProfileID))
			continue
		}

		r.activeRuns[p.ProfileID] = true
		profileCopy := *p
		go r.executeProfile(ctx, profileCopy, now)
	}
}

// refreshProfiles reloads control-plane profiles, preserving the LastRunAt the
// runner has observed in this process so a reload does not re-trigger everything.
func (r *ReconciliationRunner) refreshProfiles(ctx context.Context) {
	if r.source == nil {
		return
	}
	loaded, err := r.source.ListActiveReconciliationProfiles(ctx)
	if err != nil {
		// Keep the profiles already held rather than silently reconciling nothing.
		r.logger.ErrorContext(ctx, "could not refresh reconciliation profiles; continuing with the loaded set",
			slog.String("error", err.Error()))
		return
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	lastRun := make(map[string]*time.Time, len(r.profiles))
	for _, p := range r.profiles {
		lastRun[p.ProfileID] = p.LastRunAt
	}
	for i := range loaded {
		if seen, ok := lastRun[loaded[i].ProfileID]; ok {
			loaded[i].LastRunAt = seen
		}
	}
	r.profiles = loaded
}

// isDue checks if a profile is due to run.
func (r *ReconciliationRunner) isDue(p *ProfileDef, now time.Time) bool {
	if p.LastRunAt == nil {
		return true
	}
	return now.After(p.LastRunAt.Add(time.Duration(p.IntervalHours) * time.Hour))
}

// executeProfile runs one reconciliation for a profile and records the outcome.
func (r *ReconciliationRunner) executeProfile(ctx context.Context, p ProfileDef, now time.Time) {
	defer func() {
		completedAt := time.Now().UTC()
		r.mu.Lock()
		for i := range r.profiles {
			if r.profiles[i].ProfileID == p.ProfileID {
				r.profiles[i].LastRunAt = &completedAt
				break
			}
		}
		r.activeRuns[p.ProfileID] = false
		r.mu.Unlock()
	}()

	periodEnd := now.UTC()
	periodStart := periodEnd.Add(-time.Duration(p.IntervalHours) * time.Hour)

	run := RunRecord{
		RunID:        fmt.Sprintf("auto-rec-%s-%d", p.ProfileID, now.UnixMilli()),
		ProfileID:    p.ProfileID,
		TenantID:     p.TenantID,
		PeriodStart:  periodStart,
		PeriodEnd:    periodEnd,
		Status:       StatusRunning,
		CurrencyCode: p.CurrencyCode,
		ExecutedAt:   periodEnd,
	}

	switch {
	case r.engine == nil:
		run.Status = StatusEngineUnavailable
		run.ErrorMessage = "no reconciliation engine is configured for this service; " +
			"the period was not compared (INT-REC-001)"
		r.logger.ErrorContext(ctx, "reconciliation profile is due but no engine is configured",
			slog.String("run_id", run.RunID),
			slog.String("profile_id", p.ProfileID),
			slog.String("partner", p.PartnerName))

	default:
		result, err := r.engine.RunThreeWay(ctx, p, periodStart, periodEnd)
		if err != nil {
			run.Status = StatusFailed
			run.ErrorMessage = err.Error()
			r.logger.ErrorContext(ctx, "reconciliation run failed",
				slog.String("run_id", run.RunID),
				slog.String("profile_id", p.ProfileID),
				slog.String("error", err.Error()))
			break
		}
		run.TotalRecords = result.TotalRecords
		run.MatchedRecords = result.MatchedRecords
		run.DiscrepancyRecords = result.DiscrepancyRecords
		run.VarianceMinorUnits = result.VarianceMinorUnits
		if result.CurrencyCode != "" {
			run.CurrencyCode = result.CurrencyCode
		}
		run.LegsExpected = result.LegsExpected
		run.LegsCompared = result.LegsCompared

		switch {
		case result.DiscrepancyRecords > 0 || abs64(result.VarianceMinorUnits) > p.ToleranceMinorUnits:
			// Breaks found. Reported as a discrepancy whatever the coverage was:
			// a break is a break, and finding one in two legs does not become
			// less true for not having read the third.
			run.Status = StatusDiscrepancy
		case !result.FullyCovered():
			run.Status = StatusIncompleteCoverage
			run.ErrorMessage = fmt.Sprintf(
				"compared %v of expected %v; nothing wrong was found in what was read, "+
					"but the profile's question is unanswered (INT-REC-001)",
				result.LegsCompared, result.LegsExpected)
		default:
			run.Status = StatusMatched
		}
	}

	completedAt := time.Now().UTC()
	run.CompletedAt = &completedAt

	r.persist(ctx, run, p)
	r.escalate(ctx, run, p)

	r.mu.Lock()
	r.runs = append(r.runs, run)
	r.mu.Unlock()
}

// persist writes the run to the control plane. A run that cannot be persisted is
// logged at ERROR: an exception nobody can see later is not an exception.
func (r *ReconciliationRunner) persist(ctx context.Context, run RunRecord, p ProfileDef) {
	if r.store == nil {
		r.logger.WarnContext(ctx, "reconciliation run not persisted: no store configured",
			slog.String("run_id", run.RunID), slog.String("status", string(run.Status)))
		return
	}
	if err := r.store.RecordReconciliationRun(ctx, run); err != nil {
		r.logger.ErrorContext(ctx, "failed to persist reconciliation run",
			slog.String("run_id", run.RunID),
			slog.String("status", string(run.Status)),
			slog.String("partner", p.PartnerName),
			slog.String("error", err.Error()))
	}
}

// escalate raises an incident for any run that did not produce a clean
// comparison (INT-REC-003). A MATCHED run raises nothing.
func (r *ReconciliationRunner) escalate(ctx context.Context, run RunRecord, p ProfileDef) {
	var severity, title string
	switch run.Status {
	case StatusMatched:
		return
	case StatusDiscrepancy:
		// A break is material by default; Finance Controls decides whether it
		// blocks period close (INT-REC-004).
		severity, title = "P2", "Reconciliation discrepancy: "+p.PartnerName
	case StatusFailed:
		severity, title = "P2", "Reconciliation run failed: "+p.PartnerName
	case StatusIncompleteCoverage:
		// P2 rather than P1: something is measuring this, just not all of it.
		// Still an incident — an unanswered question that nobody is told about
		// becomes an assumed answer.
		severity, title = "P2", "Reconciliation coverage incomplete: "+p.PartnerName
	case StatusEngineUnavailable:
		// P1: a financially significant interface with no reconciliation at all is
		// a worse position than one with a known break, because nothing is
		// measuring it.
		severity, title = "P1", "No reconciliation engine for: "+p.PartnerName
	default:
		return
	}

	description := fmt.Sprintf(
		"run_id=%s profile_id=%s domain=%s period=[%s to %s] status=%s records=%d/%d discrepancies=%d variance=%d %s",
		run.RunID, run.ProfileID, p.DomainName,
		run.PeriodStart.Format(time.RFC3339), run.PeriodEnd.Format(time.RFC3339),
		run.Status, run.MatchedRecords, run.TotalRecords, run.DiscrepancyRecords,
		run.VarianceMinorUnits, run.CurrencyCode)
	if run.ErrorMessage != "" {
		description += " error=" + run.ErrorMessage
	}

	if r.incidents == nil {
		r.logger.ErrorContext(ctx, "reconciliation incident not raised: no incident raiser configured",
			slog.String("severity", severity),
			slog.String("title", title),
			slog.String("detail", description))
		return
	}
	// A condition that persists across runs (a ledger leg never configured, an
	// engine never wired) is one incident, not one every interval: raise it only
	// while none with the same title is open, when the raiser supports that.
	if once, ok := r.incidents.(OnceIncidentRaiser); ok {
		if _, err := once.RaiseIncidentOnce(ctx, run.TenantID, p.PartnerName, severity, title, description); err != nil {
			r.logger.ErrorContext(ctx, "failed to raise reconciliation incident",
				slog.String("title", title), slog.String("error", err.Error()))
		}
		return
	}
	if err := r.incidents.RaiseIncident(ctx, run.TenantID, p.PartnerName, severity, title, description); err != nil {
		r.logger.ErrorContext(ctx, "failed to raise reconciliation incident",
			slog.String("title", title), slog.String("error", err.Error()))
	}
}

// ListRuns returns a snapshot of runs executed by this process. The API reads
// persisted runs, not this; it exists for tests and diagnostics.
func (r *ReconciliationRunner) ListRuns() []RunRecord {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]RunRecord, len(r.runs))
	copy(out, r.runs)
	return out
}

func abs64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}
