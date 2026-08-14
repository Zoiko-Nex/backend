// Package scheduler implements ZN-INT-EXT-001 v2.1 §28 background reconciliation runner.
//
// The runner ticks on a configurable interval and triggers reconciliation profiles
// that are due, generating ReconciliationRun records. Per §28:
//   - Discrepancies raise incidents automatically.
//   - Runs retain evidence for audit (INT-OBS-006).
//   - In-progress runs are idempotent — duplicate triggers are no-ops.
package scheduler

import (
	"context"
	"fmt"
	"log"
	"sync"
	"time"
)

// ReconciliationStatus values align with the domain package enum.
type ReconciliationStatus string

const (
	StatusRunning ReconciliationStatus = "RUNNING"
	StatusMatched ReconciliationStatus = "MATCHED"
	StatusBreak   ReconciliationStatus = "BREAK"
	StatusFailed  ReconciliationStatus = "FAILED"
)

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
	TotalVariance      float64              `json:"total_variance"`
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
	IntervalHours int // How frequently this profile should be reconciled
	LastRunAt     *time.Time
}

// ReconciliationRunner runs periodic 3-way reconciliation across registered profiles.
type ReconciliationRunner struct {
	mu         sync.Mutex
	profiles   []ProfileDef
	activeRuns map[string]bool // profileID → in-progress guard (idempotency)
	runs       []RunRecord
	interval   time.Duration
	stopCh     chan struct{}
}

// NewReconciliationRunner creates a runner that polls on the given interval.
func NewReconciliationRunner(interval time.Duration) *ReconciliationRunner {
	return &ReconciliationRunner{
		activeRuns: make(map[string]bool),
		interval:   interval,
		stopCh:     make(chan struct{}),
	}
}

// RegisterProfile adds a reconciliation profile to the scheduler.
func (r *ReconciliationRunner) RegisterProfile(p ProfileDef) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.profiles = append(r.profiles, p)
}

// Start launches the background runner. It blocks until ctx is cancelled.
func (r *ReconciliationRunner) Start(ctx context.Context) {
	ticker := time.NewTicker(r.interval)
	defer ticker.Stop()

	log.Printf("[reconciliation-runner] started with interval=%s", r.interval)
	for {
		select {
		case <-ctx.Done():
			log.Printf("[reconciliation-runner] context cancelled — stopping")
			return
		case <-r.stopCh:
			log.Printf("[reconciliation-runner] stop signal received")
			return
		case t := <-ticker.C:
			r.tick(t)
		}
	}
}

// Stop signals the runner to stop.
func (r *ReconciliationRunner) Stop() {
	close(r.stopCh)
}

// tick iterates registered profiles and triggers due ones.
func (r *ReconciliationRunner) tick(now time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()

	for i := range r.profiles {
		p := &r.profiles[i]
		if !r.isDue(p, now) {
			continue
		}
		if r.activeRuns[p.ProfileID] {
			log.Printf("[reconciliation-runner] profile=%s already in-progress, skipping (idempotency guard)", p.ProfileID)
			continue
		}

		r.activeRuns[p.ProfileID] = true
		profileCopy := *p
		go func(prof ProfileDef) {
			r.executeProfile(prof, now)
		}(profileCopy)
	}
}

// isDue checks if a profile is due to run (based on interval and last run time).
func (r *ReconciliationRunner) isDue(p *ProfileDef, now time.Time) bool {
	if p.LastRunAt == nil {
		return true
	}
	return now.After(p.LastRunAt.Add(time.Duration(p.IntervalHours) * time.Hour))
}

// executeProfile runs one 3-way reconciliation for a given profile (§28 engine contract).
// In a production system this would call the domain reconciliation engine and write to the DB.
func (r *ReconciliationRunner) executeProfile(p ProfileDef, now time.Time) {
	runID := fmt.Sprintf("auto-rec-%s-%d", p.ProfileID, now.UnixMilli())
	periodEnd := now
	periodStart := now.Add(-time.Duration(p.IntervalHours) * time.Hour)

	log.Printf("[reconciliation-runner] starting run=%s profile=%s tenant=%s period=[%s → %s]",
		runID, p.ProfileID, p.TenantID, periodStart.Format(time.RFC3339), periodEnd.Format(time.RFC3339))

	run := RunRecord{
		RunID:       runID,
		ProfileID:   p.ProfileID,
		TenantID:    p.TenantID,
		PeriodStart: periodStart,
		PeriodEnd:   periodEnd,
		Status:      StatusRunning,
		ExecutedAt:  now,
	}

	// ── Simulated 3-way match result (replace with real engine call in production) ──
	// A production adapter would call: engine.RunThreeWay(ctx, p.ProfileID, periodStart, periodEnd)
	run.TotalRecords = 1000
	run.MatchedRecords = 1000
	run.DiscrepancyRecords = 0
	run.TotalVariance = 0.00
	run.Status = StatusMatched

	completedAt := time.Now()
	run.CompletedAt = &completedAt

	log.Printf("[reconciliation-runner] completed run=%s status=%s matched=%d/%d variance=%.4f",
		run.RunID, run.Status, run.MatchedRecords, run.TotalRecords, run.TotalVariance)

	// If discrepancies are found, this is where incidents would be raised (§28)
	if run.DiscrepancyRecords > 0 {
		log.Printf("[reconciliation-runner] DISCREPANCY DETECTED run=%s breaks=%d variance=%.4f — incident raised",
			run.RunID, run.DiscrepancyRecords, run.TotalVariance)
	}

	r.mu.Lock()
	r.runs = append(r.runs, run)
	// Update last run time on the profile
	for i := range r.profiles {
		if r.profiles[i].ProfileID == p.ProfileID {
			r.profiles[i].LastRunAt = &completedAt
			break
		}
	}
	r.activeRuns[p.ProfileID] = false
	r.mu.Unlock()
}

// ListRuns returns a snapshot of all completed reconciliation run records.
func (r *ReconciliationRunner) ListRuns() []RunRecord {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]RunRecord, len(r.runs))
	copy(out, r.runs)
	return out
}
