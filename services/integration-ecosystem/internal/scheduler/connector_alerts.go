package scheduler

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"
)

// Connector operational alerts (INT-LCM-004 gate G7, ZN-INT-IDD-001 §9 and
// RUNBOOK §8.6).
//
// The rate policies (§9) keep ZoikoNex inside a provider's limits; these alerts
// say when that protection is being exercised or has failed. Every signal is
// zero-tolerance — any occurrence in the window opens an incident — because each
// one names a specific condition with a specific owner, and a count threshold
// would be a number nobody chose from evidence. One incident stays open per
// connector and signal until someone closes it, so a sustained condition is one
// incident, not one per evaluation.
//
// OUTCOME_UNKNOWN is deliberately absent: reconciliation raises each one as a P1
// exception with its own subject, which is where it is resolved.

// ConnectorSignals is what one connector's calls showed in a window, counted from
// the invocation ledger.
type ConnectorSignals struct {
	TenantID      string
	ConnectorID   string
	ConnectorName string
	ProviderName  string

	// LimiterRefusals: calls our own rate policies refused before dispatch
	// (outcome RATE_LIMITED). Traffic reached the provider's documented limit.
	LimiterRefusals int
	// ProviderThrottled: the provider throttled a call that our policies let
	// through (result class RATE_LIMITED, or HTTP 429). The policies do not match
	// the provider's real limit.
	ProviderThrottled int
	// AuthFailures: the provider refused our credential (result class
	// AUTH_FAILURE, HTTP 401, or the login before the call failed). Presents as
	// every call failing at once.
	AuthFailures int
	// Unmapped: answers the result-code registry could not classify.
	Unmapped int
	// BreakerOpen: calls refused before dispatch because the connector's
	// circuit breaker was open — the provider was failing or timing out.
	BreakerOpen int
	// BulkheadFull: calls refused before dispatch because the connector was at
	// its in-flight limit while the breaker was closed.
	BulkheadFull int
	// RefusedCallbackSources: addresses that presented the callback endpoint's
	// secret in the window and were refused by its allowlist. MVNOC sending from
	// an address we have not allowlisted (every async result lost), or a leaked
	// secret. Read from provider_callback_refusals, not the invocation ledger.
	RefusedCallbackSources []string
}

// ConnectorAlert is one incident to open.
type ConnectorAlert struct {
	TenantID    string
	Partner     string
	Severity    string
	Title       string
	Description string
}

// ConnectorSignalSource counts signals per connector for a window.
type ConnectorSignalSource interface {
	ConnectorSignals(ctx context.Context, from, to time.Time) ([]ConnectorSignals, error)
}

// OnceIncidentRaiser opens an incident unless one with the same tenant, partner
// and title is still open. It reports whether it opened one.
type OnceIncidentRaiser interface {
	RaiseIncidentOnce(ctx context.Context, tenantID, partnerName, severity, title, description string) (bool, error)
}

// ConnectorTitle is an incident title that names the connector. It stays the
// same while the condition lasts, which is what keeps it one incident.
func ConnectorTitle(title, name, connectorID string) string {
	if name == "" {
		name = connectorID
	}
	// incidents.title is VARCHAR(255); the longest fixed part plus an id leaves
	// room for 120 characters of name.
	if r := []rune(name); len(r) > 120 {
		name = string(r[:120])
	}
	return title + " — " + name + " (" + connectorID + ")"
}

// ConnectorAlertsFor turns a connector's signals into alerts. Titles carry the
// connector id and no counts, so they stay stable while the condition persists.
func ConnectorAlertsFor(s ConnectorSignals, from, to time.Time) []ConnectorAlert {
	partner := s.ProviderName
	if partner == "" {
		partner = "unknown"
	}
	window := fmt.Sprintf("between %s and %s", from.UTC().Format(time.RFC3339), to.UTC().Format(time.RFC3339))

	var out []ConnectorAlert
	add := func(severity, title, description string) {
		out = append(out, ConnectorAlert{
			TenantID: s.TenantID, Partner: partner, Severity: severity,
			Title: ConnectorTitle(title, s.ConnectorName, s.ConnectorID), Description: description,
		})
	}
	if s.AuthFailures > 0 {
		add("P1", "Provider refused credentials",
			fmt.Sprintf("%d call(s) failed authentication %s (login failed, or the provider refused the "+
				"credential). A credential problem presents as every "+
				"call failing at once: check the connector's credential state and whether it was recently rotated // RUNBOOK §8.1 before anything else.",
				s.AuthFailures, window))
	}
	if s.BreakerOpen > 0 {
		add("P1", "Provider failing: calls suspended by the circuit breaker",
			fmt.Sprintf("%d call(s) refused %s because at least half of the recent calls to %s failed or "+
				"timed out. Nothing was sent; callers were answered 503 PROVIDER_SUSPENDED. "+
				"The breaker probes again after 60 s, backing off to 15 min. Check the provider's status "+
				"and reconcile any OUTCOME_UNKNOWN writes from before it opened.", // ED-2026-08 §8.2; RUNBOOK §8.3
				s.BreakerOpen, window, partner))
	}
	if len(s.RefusedCallbackSources) > 0 {
		add("P1", "Provider callbacks refused: source address not allowlisted",
			fmt.Sprintf("Callbacks carrying this connector's endpoint secret were refused %s because they "+
				"came from address(es) not on the endpoint's allowlist: %s. Either the provider is sending "+
				"from an address it has not given us — every result it sends is lost and async writes stay "+
				"PENDING — or the endpoint secret has leaked. Do NOT add an address because it appears here: "+
				"confirm it with the provider first, and rotate the endpoint secret if it is not theirs "+
				"The refused addresses are listed at GET /v1/connectors/%s/callback-refusals.", // RUNBOOK §8.6
				window, strings.Join(s.RefusedCallbackSources, ", "), s.ConnectorID))
	}
	if s.ProviderThrottled > 0 {
		add("P1", "Provider throttled calls our rate policies allowed",
			fmt.Sprintf("%d call(s) throttled by %s %s although the connector's rate policies let them "+
				"through. The policies do not match the provider's real limit: correct the connector's "+
				"rate policies and confirm the limit with the provider.", // ZN-INT-IDD-001 §9
				s.ProviderThrottled, partner, window))
	}
	if s.LimiterRefusals > 0 {
		add("P3", "Traffic reached the provider's rate limit",
			fmt.Sprintf("%d call(s) refused by the connector's own rate policies %s, before dispatch. "+
				"Nothing reached the provider; callers were answered 429 with Retry-After. Sustained "+
				"refusals mean demand exceeds the provider's documented limit (for Nexus: 4 TPS bulk, "+
				"20 provisioning calls per subscriber per hour, 5 s apart).",
				s.LimiterRefusals, window))
	}
	if s.BulkheadFull > 0 {
		add("P3", "Provider calls reached the concurrency limit",
			fmt.Sprintf("%d call(s) refused %s because the connector already had its maximum calls in "+
				"flight (CONNECTOR_PER_CONNECTOR_CONCURRENCY, per replica). Nothing was sent. Sustained, "+
				"the provider is slow or demand exceeds the limit.", s.BulkheadFull, window))
	}
	if s.Unmapped > 0 {
		add("P3", "Provider answers not in the result-code registry",
			fmt.Sprintf("%d answer(s) %s carried a result code the registry cannot classify. Reads report "+
				"them as UNMAPPED_PROVIDER_ERROR and writes as OUTCOME_UNKNOWN; add the codes to the "+
				"connector's result-code registry.", s.Unmapped, window)) // ZN-INT-IDD-001 §8
	}
	return out
}

// ConnectorAlertRunner evaluates the signals on an interval.
type ConnectorAlertRunner struct {
	interval  time.Duration
	source    ConnectorSignalSource
	incidents OnceIncidentRaiser
	logger    *slog.Logger
	now       func() time.Time
	last      time.Time
}

// NewConnectorAlertRunner builds the runner.
func NewConnectorAlertRunner(interval time.Duration, source ConnectorSignalSource, incidents OnceIncidentRaiser, logger *slog.Logger) *ConnectorAlertRunner {
	return &ConnectorAlertRunner{
		interval: interval, source: source, incidents: incidents, logger: logger, now: time.Now,
	}
}

// Start evaluates once immediately and then on every tick until ctx ends.
func (r *ConnectorAlertRunner) Start(ctx context.Context) {
	r.Evaluate(ctx)
	ticker := time.NewTicker(r.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.Evaluate(ctx)
		}
	}
}

// Evaluate checks the window since the last evaluation (one interval on the
// first), so consecutive evaluations leave no gap between them.
func (r *ConnectorAlertRunner) Evaluate(ctx context.Context) {
	to := r.now()
	from := r.last
	if from.IsZero() {
		from = to.Add(-r.interval)
	}
	signals, err := r.source.ConnectorSignals(ctx, from, to)
	if err != nil {
		// The window is not advanced, so the next evaluation covers it.
		r.logger.ErrorContext(ctx, "connector alerts: read signals", slog.String("error", err.Error()))
		return
	}
	r.last = to
	for _, s := range signals {
		for _, a := range ConnectorAlertsFor(s, from, to) {
			opened, err := r.incidents.RaiseIncidentOnce(ctx, a.TenantID, a.Partner, a.Severity, a.Title, a.Description)
			if err != nil {
				r.logger.ErrorContext(ctx, "connector alerts: raise incident",
					slog.String("title", a.Title), slog.String("error", err.Error()))
				continue
			}
			if opened {
				r.logger.WarnContext(ctx, "connector alert raised",
					slog.String("tenant_id", a.TenantID), slog.String("severity", a.Severity),
					slog.String("title", a.Title))
			}
		}
	}
}
