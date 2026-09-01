// Package reconciliation implements the §28 engine the scheduler has been
// reporting the absence of.
//
// Migration 000014 made that absence honest: a due profile with no engine records
// ENGINE_UNAVAILABLE and raises a P1, rather than the 1000/1000 match the runner
// used to invent. This is the engine, and its own honesty problem is the mirror
// image — not inventing a number, but presenting a true number as answering a
// question it does not.
//
// INT-REC-001 asks for three legs: ZoikoNex domain state, the provider's own
// account, and the authoritative ledger. This service can reach two. The ledger
// belongs to finance-fabric-ledger and reading it requires that domain to expose
// it, not a cross-schema query from here (P0-3). So a run records which legs it
// compared, and a comparison missing a required leg is INCOMPLETE_COVERAGE, never
// MATCHED.
package reconciliation

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"time"

	"zoikonex/integration-ecosystem/internal/scheduler"
)

// Leg is one side of a reconciliation.
type Leg string

const (
	// LegPlatform is what ZoikoNex believes it did: connector_invocations.
	LegPlatform Leg = "PLATFORM"
	// LegProvider is the provider's own account: inbound_webhook_events, or a
	// statement or report where one exists.
	LegProvider Leg = "PROVIDER"
	// LegLedger is the authoritative ledger. Owned by finance-fabric-ledger; no
	// source in this service supplies it, which is why coverage is recorded.
	LegLedger Leg = "LEDGER"
)

// ExceptionType classifies a break. Each maps to a different remedy, which is
// why they are distinguished rather than lumped into a description.
type ExceptionType string

const (
	// ExceptionUnresolvedOutcome is the one that matters most here. An invocation
	// timed out and nothing since has established what the provider did. Each one
	// is a subscriber whose state nobody knows (INT-API-016).
	ExceptionUnresolvedOutcome ExceptionType = "UNRESOLVED_OUTCOME"
	// ExceptionConflictingOutcome is one idempotency key with two different
	// recorded outcomes.
	ExceptionConflictingOutcome ExceptionType = "CONFLICTING_OUTCOME"
	ExceptionProviderOnly       ExceptionType = "PROVIDER_ONLY"
	ExceptionPlatformOnly       ExceptionType = "PLATFORM_ONLY"
	ExceptionValueMismatch      ExceptionType = "VALUE_MISMATCH"
	ExceptionCountMismatch      ExceptionType = "COUNT_MISMATCH"
)

// Exception is one break.
type Exception struct {
	Type ExceptionType
	// Materiality drives escalation. P1 can block period close under Finance
	// Controls policy (INT-REC-004).
	Materiality string

	SubjectType       string
	SubjectReference  string
	ProviderReference string

	// VarianceMinorUnits is nil where the break is not monetary, which is most of
	// them: an unresolved provisioning outcome has no amount, and recording zero
	// would read as "no difference" rather than "not applicable".
	VarianceMinorUnits *int64
	CurrencyCode       string

	Description string
}

// LegSource supplies one leg of a comparison.
//
// Availability is a method rather than an error from Fetch, because "this leg is
// not reachable in this deployment" and "this leg failed" are different facts
// and only the second is a fault.
type LegSource interface {
	Leg() Leg
	// Available reports whether this source can supply its leg at all. A source
	// for a domain this service cannot read returns false permanently.
	Available(ctx context.Context) bool
	// Fetch returns the leg's records for a period.
	Fetch(ctx context.Context, profile scheduler.ProfileDef, from, to time.Time) (LegData, error)
}

// LegData is one leg's contribution.
type LegData struct {
	// RecordCount is the completeness control (INT-REC-002).
	RecordCount int
	// Exceptions are breaks this leg can identify on its own — an unresolved
	// outcome is visible in the platform leg alone, without anything to compare
	// against.
	Exceptions []Exception
	// Keyed records for cross-leg comparison, by a reference both legs share.
	Records map[string]Record
}

// Record is one reconcilable item.
type Record struct {
	Reference         string
	SubjectType       string
	ProviderReference string
	AmountMinorUnits  *int64
	CurrencyCode      string
	OccurredAt        time.Time
}

// ExceptionStore persists breaks (INT-REC-003).
type ExceptionStore interface {
	// RecordException upserts a break. The same break found again updates the
	// existing row's occurrence count and last-seen time rather than creating a
	// second, because that is what turns a list of breaks into an aging report.
	RecordException(ctx context.Context, runID, profileID, tenantID string, e Exception) error
}

// Engine performs reconciliation over whichever legs are available.
type Engine struct {
	sources    []LegSource
	exceptions ExceptionStore
	logger     *slog.Logger
}

// New builds the engine. Sources are supplied rather than constructed here so a
// deployment that gains a ledger reader adds one and nothing else changes.
func New(exceptions ExceptionStore, logger *slog.Logger, sources ...LegSource) *Engine {
	if logger == nil {
		logger = slog.Default()
	}
	return &Engine{sources: sources, exceptions: exceptions, logger: logger}
}

// ErrNoSources means the engine was constructed with nothing to read. Reported
// rather than treated as an empty-but-clean comparison.
var ErrNoSources = errors.New("reconciliation engine has no leg sources configured")

// expectedLegs returns the legs a profile's own type requires.
//
// A TWO_WAY profile asks about platform against provider. A THREE_WAY profile
// asks about both against the ledger too, and a run that cannot reach the ledger
// has not answered it.
func expectedLegs(profile scheduler.ProfileDef) []Leg {
	// ProfileDef carries no reconciliation type today, so the conservative
	// reading applies: the profiles this service registers are financial, and
	// INT-REC-001 makes three-way the requirement wherever a ledger effect
	// exists. Claiming TWO_WAY to make coverage look complete would be the
	// failure this whole design is avoiding.
	return []Leg{LegPlatform, LegProvider, LegLedger}
}

// RunThreeWay implements scheduler.Engine.
//
// The name is the scheduler's and is kept for the interface, but what it actually
// performs is a comparison over the legs that are available — and it says so in
// the result rather than in the name.
func (e *Engine) RunThreeWay(ctx context.Context, profile scheduler.ProfileDef, from, to time.Time) (scheduler.Result, error) {
	if len(e.sources) == 0 {
		return scheduler.Result{}, ErrNoSources
	}

	expected := expectedLegs(profile)
	data := map[Leg]LegData{}
	var compared []Leg

	for _, source := range e.sources {
		if !source.Available(ctx) {
			e.logger.InfoContext(ctx, "reconciliation leg unavailable",
				slog.String("profile_id", profile.ProfileID),
				slog.String("leg", string(source.Leg())))
			continue
		}
		fetched, err := source.Fetch(ctx, profile, from, to)
		if err != nil {
			// A leg that should have been readable and was not is a fault, not a
			// coverage gap. Failing the whole run is correct: a comparison missing
			// a leg it expected to have would otherwise look like a coverage
			// decision rather than an error.
			return scheduler.Result{}, fmt.Errorf("fetching %s leg: %w", source.Leg(), err)
		}
		data[source.Leg()] = fetched
		compared = append(compared, source.Leg())
	}

	result := scheduler.Result{CurrencyCode: profile.CurrencyCode}
	var breaks []Exception

	// Single-leg findings first. An unresolved outcome is visible in the platform
	// leg alone; it does not need something to compare against, and waiting for a
	// second leg to report it would mean never reporting it in a poll-only
	// integration.
	for _, leg := range compared {
		breaks = append(breaks, data[leg].Exceptions...)
	}

	// Cross-leg comparison, for each pair actually held.
	if platform, hasPlatform := data[LegPlatform]; hasPlatform {
		result.TotalRecords = platform.RecordCount
		if provider, hasProvider := data[LegProvider]; hasProvider {
			matched, crossBreaks := compare(platform, provider)
			result.MatchedRecords = matched
			breaks = append(breaks, crossBreaks...)
		} else {
			// Nothing to compare against. The records are counted, not matched —
			// reporting them as matched would be asserting agreement with a leg
			// that was never read.
			result.MatchedRecords = 0
		}
	}

	result.DiscrepancyRecords = len(breaks)
	for _, b := range breaks {
		if b.VarianceMinorUnits != nil {
			result.VarianceMinorUnits += *b.VarianceMinorUnits
		}
	}

	e.persist(ctx, profile, breaks)

	// Coverage decides how the runner may describe this. The scheduler owns
	// status, so what the engine returns is the fact — which legs it compared —
	// and the runner refuses to call an incomplete comparison a match.
	result.LegsExpected = legStrings(expected)
	result.LegsCompared = legStrings(compared)

	e.logger.InfoContext(ctx, "reconciliation completed",
		slog.String("profile_id", profile.ProfileID),
		slog.Int("records", result.TotalRecords),
		slog.Int("matched", result.MatchedRecords),
		slog.Int("breaks", result.DiscrepancyRecords),
		slog.Any("legs_compared", result.LegsCompared),
		slog.Any("legs_expected", result.LegsExpected))

	return result, nil
}

// compare matches two legs on their shared reference.
func compare(platform, provider LegData) (matched int, breaks []Exception) {
	for reference, platformRecord := range platform.Records {
		providerRecord, present := provider.Records[reference]
		if !present {
			breaks = append(breaks, Exception{
				Type:              ExceptionPlatformOnly,
				Materiality:       "P2",
				SubjectType:       platformRecord.SubjectType,
				SubjectReference:  reference,
				ProviderReference: platformRecord.ProviderReference,
				Description: "the platform recorded this and the provider never confirmed it; " +
					"service may be running unbilled or billed without running",
			})
			continue
		}
		if variance, differs := amountDiffers(platformRecord, providerRecord); differs {
			breaks = append(breaks, Exception{
				Type:               ExceptionValueMismatch,
				Materiality:        "P1",
				SubjectType:        platformRecord.SubjectType,
				SubjectReference:   reference,
				ProviderReference:  providerRecord.ProviderReference,
				VarianceMinorUnits: &variance,
				CurrencyCode:       platformRecord.CurrencyCode,
				Description:        "platform and provider disagree on the amount",
			})
			continue
		}
		matched++
	}

	for reference, providerRecord := range provider.Records {
		if _, present := platform.Records[reference]; present {
			continue
		}
		breaks = append(breaks, Exception{
			Type:              ExceptionProviderOnly,
			Materiality:       "P1",
			SubjectType:       providerRecord.SubjectType,
			SubjectReference:  reference,
			ProviderReference: providerRecord.ProviderReference,
			Description: "the provider reported this and the platform has no record of it; " +
				"an effect happened that ZoikoNex did not ask for or did not record",
		})
	}
	return matched, breaks
}

// amountDiffers compares amounts in native currency first (INT-REC-005).
//
// A difference in currency is not a value mismatch to be netted — it is a
// different question, and reporting it as a variance would produce a number in no
// currency at all.
func amountDiffers(platform, provider Record) (int64, bool) {
	if platform.AmountMinorUnits == nil || provider.AmountMinorUnits == nil {
		return 0, false
	}
	if platform.CurrencyCode != provider.CurrencyCode {
		return 0, false
	}
	if *platform.AmountMinorUnits == *provider.AmountMinorUnits {
		return 0, false
	}
	return *platform.AmountMinorUnits - *provider.AmountMinorUnits, true
}

// persist records breaks. A break that cannot be persisted is logged at ERROR:
// an exception nobody can see later is not an exception.
func (e *Engine) persist(ctx context.Context, profile scheduler.ProfileDef, breaks []Exception) {
	if e.exceptions == nil {
		if len(breaks) > 0 {
			e.logger.ErrorContext(ctx, "reconciliation breaks not persisted: no exception store configured",
				slog.String("profile_id", profile.ProfileID), slog.Int("breaks", len(breaks)))
		}
		return
	}
	for _, b := range breaks {
		if err := e.exceptions.RecordException(ctx, "", profile.ProfileID, profile.TenantID, b); err != nil {
			e.logger.ErrorContext(ctx, "could not persist a reconciliation exception",
				slog.String("profile_id", profile.ProfileID),
				slog.String("type", string(b.Type)),
				slog.String("error", err.Error()))
		}
	}
}

func legStrings(legs []Leg) []string {
	out := make([]string, 0, len(legs))
	for _, leg := range legs {
		out = append(out, string(leg))
	}
	sort.Strings(out)
	return out
}
