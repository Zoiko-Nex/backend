package http

import (
	"context"
	_ "embed"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/zoiko/zoikonex/packages/platform/idempotency"

	"zoikonex/integration-ecosystem/internal/config"
)

//go:embed openapi.yaml
var openapiYAML []byte

//go:embed swagger.html
var swaggerHTML []byte

// inboundWebhookPrefix is the one public POST path. It is a constant so the
// router's bypass and the route registration cannot drift apart.
const inboundWebhookPrefix = "/v1/webhooks/inbound/"

// HTTPServer wraps the standard library HTTP server.
type HTTPServer struct {
	server *http.Server
	logger *slog.Logger
	cfg    config.Config
}

func NewHTTPServer(cfg config.Config, logger *slog.Logger, handler *HTTPHandler, verifier *JWTVerifier, idemStore idempotency.Store, health http.Handler) *HTTPServer {
	mux := http.NewServeMux()

	// ─── Routes ───────────────────────────────────────────────────────────────

	// scoped wraps one handler in a scope check. Routes that merely read or manage
	// a tenant's own configuration are left on tenant-admin access; routes that can
	// spend platform credentials or change the production call surface carry an
	// explicit scope so they can be granted to a service account without handing
	// out tenant admin (see scope.go).
	scoped := func(scope string, h http.HandlerFunc) http.Handler {
		return RequireScope(scope)(h)
	}

	// idem enforces INT-API-009: an operation that can produce a duplicate
	// financial, commercial or provisioning effect requires an Idempotency-Key,
	// binds it to a fingerprint of the request, and answers a retry with the
	// recorded outcome rather than re-executing.
	//
	// It is applied per route, not globally, because the standard scopes the
	// requirement to effectful operations — and because the middleware rejects a
	// request that carries no key, which would break every read and every
	// control-plane call.
	//
	// Mounting matters as much as the store: this sits on mux, INSIDE
	// AuthMiddleware + RequireTenantID, so tenant() reads a tenant the JWT has
	// actually established. The previous middleware wrapped the outermost
	// handler, ran before auth, and therefore scoped every key under the zero
	// UUID — one global bucket in which any tenant could 409 any other, and
	// which an unauthenticated caller could write to at will.
	idemMW := idempotency.Middleware(idemStore, func(r *http.Request) string {
		return getTenantIDFromCtx(r.Context())
	}, respondHTTPError)
	idem := func(h http.Handler) http.Handler {
		return idemMW(h)
	}

	// Inbound webhook gateway (§17.1). Registered on the public router below,
	// not here: a provider carries no ZoikoNex JWT, so this route authenticates
	// by the provider's own signature over the raw bytes instead. Every other
	// control the auth chain applies is applied inside the handler.

	// Connectors
	// A retried registration must not leave a second DRAFT connector.
	// Registering a connector is the same authority as changing one.
	mux.Handle("POST /v1/connectors", idem(scoped("integration:connector:write", handler.RegisterConnector)))
	mux.HandleFunc("GET /v1/connectors", handler.ListConnectors)
	mux.HandleFunc("GET /v1/connectors/{id}", handler.GetConnector)
	// The values the connector and activation APIs accept, for the console's
	// option lists. Same authentication as reading connectors.
	mux.HandleFunc("GET /v1/connector-vocabulary", handler.GetConnectorVocabulary)
	// Each supported provider's fixed settings (#172), for the console's
	// provider choices. Same authentication as reading connectors.
	mux.HandleFunc("GET /v1/providers/catalog", handler.GetProviderCatalog)
	// Lifecycle transitions carry scopes. INT-LCM-013 puts a change to the
	// production call surface behind elevated permissions, and these three were
	// bare HandleFuncs — activate in particular used to take a DRAFT connector
	// straight to ACTIVE, skipping the whole §11 certification flow. It cannot
	// now: Activate() only accepts CERTIFIED or SUSPENDED, and only the governed
	// activation flow issues CERTIFIED.
	mux.Handle("POST /v1/connectors/{id}/activate", scoped("integration:connector:activate", handler.ActivateConnector))
	mux.Handle("POST /v1/connectors/{id}/suspend", scoped("integration:connector:write", handler.SuspendConnector))
	// Resuming reopens calls, so it needs the same authority as activating.
	mux.Handle("POST /v1/connectors/{id}/resume", scoped("integration:connector:activate", handler.ResumeConnector))
	mux.Handle("PATCH /v1/connectors/{id}/timeout", scoped("integration:connector:write", handler.SetConnectorTimeout))
	mux.Handle("POST /v1/connectors/{id}/retire", scoped("integration:connector:write", handler.RetireConnector))

	// Capability matrix. Registering an operation is what turns a provider path
	// into something the platform will call with real credentials, and certifying
	// one is the §11 production gate — both are privileged.
	mux.Handle("POST /v1/connectors/{id}/operations", scoped("integration:connector:write", handler.RegisterOperation))
	// Bulk registration of the adapter's whole catalogue. Same scope as
	// registering one: it is the same authority, exercised once instead of
	// forty-nine times. Everything lands UNCERTIFIED.
	mux.Handle("POST /v1/connectors/{id}/operations/seed", scoped("integration:connector:write", handler.SeedCapabilityMatrix))

	// AI-assisted onboarding: paste the provider's documentation, review what it
	// proposes, confirm what is right. Analysis registers nothing — only the
	// apply step writes to the capability matrix, and only the operations the
	// reviewer names.
	// Analysis carries the capability-write scope even though it registers
	// nothing: it spends platform credentials on a model call, which is the
	// same reason the other credential-spending routes are scoped.
	mux.Handle("POST /v1/connectors/{id}/doc-proposals", scoped("integration:capability:write", handler.AnalyseConnectorDocumentation))
	mux.Handle("GET /v1/connectors/{id}/doc-proposals", scoped("integration:capability:write", handler.ListConnectorDocProposals))
	mux.Handle("GET /v1/doc-proposals/{id}", scoped("integration:capability:write", handler.GetDocProposal))
	// Apply is what actually writes the allowlist.
	mux.Handle("POST /v1/doc-proposals/{id}/apply", scoped("integration:capability:write", handler.ApplyDocProposal))
	mux.Handle("POST /v1/doc-proposals/{id}/discard", scoped("integration:capability:write", handler.DiscardDocProposal))
	// Read-only certification report. Left on tenant access rather than scoped:
	// it discloses what is NOT ready, which is the opposite of sensitive, and an
	// operator who cannot see it is an operator who will assert readiness from
	// memory instead.
	mux.HandleFunc("GET /v1/connectors/{id}/certification-readiness", handler.CertificationReadiness)
	mux.HandleFunc("GET /v1/connectors/{id}/operations", handler.ListOperations)
	mux.Handle("POST /v1/operations/{id}/certify", scoped("integration:connector:certify", handler.CertifyOperation))
	mux.Handle("DELETE /v1/operations/{id}", scoped("integration:connector:write", handler.DeleteOperation))
	// When a PENDING write counts as lost (§11). Same authority as registering
	// the operation: it is part of the operation's definition.
	mux.Handle("PUT /v1/operations/{id}/completion-deadline", scoped("integration:connector:write", handler.SetOperationCompletionDeadline))

	// Connector onboarding — ED-2026-08 §4.4 credentials and §10 maker-checker.
	// A tenant admin configures and submits (maker); a different identity holding
	// the checker scope activates. The scopes are separate precisely so one person
	// cannot hold both.
	mux.Handle("POST /v1/connectors/{id}/credentials", scoped("integration:credential:write", handler.SubmitCredential))
	mux.HandleFunc("GET /v1/connectors/{id}/credentials", handler.ListCredentials)
	mux.Handle("DELETE /v1/credentials/{id}", scoped("integration:credential:write", handler.RevokeCredential))

	mux.Handle("PATCH /v1/connectors/{id}/commercial-details", scoped("integration:connector:write", handler.DeclareCommercialDetails))
	mux.Handle("POST /v1/connectors/{id}/activation-requests", idem(scoped("integration:connector:write", handler.RequestActivation)))
	mux.HandleFunc("GET /v1/connectors/{id}/activation-requests", handler.ListActivations)
	mux.Handle("POST /v1/activations/{id}/qualification", scoped("integration:connector:qualify", handler.RecordQualification))
	mux.Handle("POST /v1/activations/{id}/withdraw", scoped("integration:connector:write", handler.WithdrawActivation))
	mux.Handle("POST /v1/activations/{id}/approvals", scoped("integration:connector:approve", handler.ApproveActivation))
	mux.Handle("POST /v1/activations/{id}/activate", scoped("integration:connector:activate", handler.ActivateConnection))

	// ── Canonical provider contract (ED-2026-08 §6 / D-4) ──────────────────────
	// The route a caller should use: canonical JSON in, canonical JSON out, no
	// provider named anywhere. The supplier behind a capability can be replaced
	// without the caller changing. Contrast with /invoke below, which names a
	// connector and carries a provider-shaped payload — §6.2's stopgap for
	// capabilities that have no canonical operation yet.
	mux.Handle("POST /v1/providers/payments/authorize", idem(scoped("integration:provider:invoke", handler.AuthorizePayment)))
	mux.Handle("POST /v1/providers/tax/calculate", idem(scoped("integration:provider:invoke", handler.CalculateTax)))
	// Canonical provisioning reads. No idem wrapper: they have no side effect.
	// POST so subscriber identifiers never appear in a URL.
	mux.Handle("POST /v1/providers/provisioning/subscribers/lookup", scoped("integration:provider:invoke", handler.GetProvisioningSubscriber))
	mux.Handle("POST /v1/providers/provisioning/devices/lookup", scoped("integration:provider:invoke", handler.GetProvisioningDevice))
	mux.Handle("POST /v1/providers/provisioning/subscribers/usage", scoped("integration:provider:invoke", handler.GetProvisioningSubscriberUsage))
	// The one canonical provisioning write: SIM activation (approved
	// 2026-12-18). Sent once per Idempotency-Key; its answer is acceptance only,
	// and the activation-status read is the only confirmation. Changes to a line
	// in service (closure item 15) follow the same rule.
	mux.Handle("POST /v1/providers/provisioning/sims/activate", idem(scoped("integration:provider:invoke", handler.ActivateSIM)))
	mux.Handle("POST /v1/providers/provisioning/sims/activation-status", scoped("integration:provider:invoke", handler.GetSIMActivationStatus))
	mux.Handle("POST /v1/providers/provisioning/esims/code", scoped("integration:provider:invoke", handler.GetESIMCode))
	mux.Handle("POST /v1/providers/provisioning/subscribers/change", idem(scoped("integration:provider:invoke", handler.ChangeLine)))
	mux.Handle("POST /v1/providers/provisioning/subscribers/change-status", scoped("integration:provider:invoke", handler.GetLineChangeStatus))
	// Read-only check of an activation's provider codes (issue #230): no
	// Idempotency-Key, nothing sent, nothing recorded.
	mux.Handle("POST /v1/providers/provisioning/sims/activation-mapping/validate", scoped("integration:provider:invoke", handler.ValidateSIMActivationMapping))
	// Read-only activation readiness for the caller's brand (issue #230
	// deployment gate): connector, adapter, code verification and credential
	// metadata. No body, no Idempotency-Key, nothing sent, nothing recorded.
	mux.Handle("GET /v1/providers/provisioning/sims/activation-readiness", scoped("integration:provider:invoke", handler.GetSIMActivationReadiness))
	// Canonical fixed-broadband reads (issue #69). No idem wrapper: they have no
	// side effect. POST so postcodes and Openreach keys never appear in a URL.
	// Appointment search, qualification and the broadband writes stay unrouted.
	mux.Handle("POST /v1/providers/broadband/addresses/search", scoped("integration:provider:invoke", handler.SearchBroadbandAddresses))
	mux.Handle("POST /v1/providers/broadband/lines/availability", scoped("integration:provider:invoke", handler.CheckBroadbandLineAvailability))

	// Outbound invocation — the low-level passthrough.
	mux.Handle("POST /v1/connectors/{id}/invoke", idem(scoped("integration:connector:invoke", handler.InvokeConnector)))
	mux.HandleFunc("GET /v1/invocations", handler.ListInvocations)
	mux.HandleFunc("GET /v1/sim-change-outcomes", handler.GetSIMChangeOutcomes)

	// Outbound webhooks (TMF688-style hub). A tenant manages its own listeners,
	// so reading them is ordinary tenant access. Adding, changing or removing a
	// listener decides where the tenant's events are sent, so it needs
	// integration:hub:write (tenant admins have it).
	mux.Handle("POST /v1/hub", scoped("integration:hub:write", handler.RegisterHub))
	mux.HandleFunc("GET /v1/hub", handler.ListHub)
	mux.HandleFunc("GET /v1/hub/{id}", handler.GetHub)
	mux.Handle("PATCH /v1/hub/{id}", scoped("integration:hub:write", handler.SetHubStatus))
	mux.Handle("DELETE /v1/hub/{id}", scoped("integration:hub:write", handler.DeleteHub))
	mux.Handle("POST /v1/hub/{id}/rotate-secret", scoped("integration:hub:write", handler.RotateHubSecret))
	mux.HandleFunc("GET /v1/webhooks/deliveries", handler.ListDeliveries)
	// ED-2026-08 §7.2 attempt history: outcome class, breaker state, latency and a
	// bounded response fingerprint per attempt.
	mux.HandleFunc("GET /v1/webhooks/deliveries/{id}/attempts", handler.ListDeliveryAttempts)

	// Event fan-out, called by other ZoikoNex domains. Publishing into a tenant's
	// webhook stream is a platform capability, never self-service.
	mux.Handle("POST /v1/events/publish", idem(scoped("integration:events:publish", handler.PublishEvent)))

	// Dead Letter Queue & Quarantine
	// Putting a record on the DLQ is a write like replaying one.
	mux.Handle("POST /v1/dlq", scoped("integration:dlq:write", handler.EnqueueDLQ))
	mux.HandleFunc("GET /v1/dlq", handler.ListDLQ)
	mux.HandleFunc("GET /v1/dlq/{id}", handler.GetDLQRecord)
	// INT-REL-005/006. Both were bare HandleFuncs — no scope, no reason, no
	// evidence — while every neighbouring mutating route already carried a scope.
	// A write-off now needs a second identity, and the constraint that enforces
	// that lives on the table.
	mux.Handle("POST /v1/dlq/{id}/reprocess", idem(scoped("integration:dlq:replay", handler.ReprocessDLQ)))
	mux.Handle("POST /v1/dlq/{id}/write-off", scoped("integration:dlq:writeoff", handler.RequestDLQWriteOff))
	mux.Handle("POST /v1/dlq/actions/{action_id}/approve", scoped("integration:dlq:approve", handler.ApproveDLQWriteOff))
	mux.HandleFunc("GET /v1/dlq/{id}/actions", handler.ListDLQActions)
	mux.HandleFunc("GET /v1/quarantine", handler.ListQuarantineRecords)

	// Managed File Transfer (MFT) & Reconciliation (§19, §28)
	mux.HandleFunc("GET /v1/mft/profiles", handler.ListMFTProfiles)
	mux.HandleFunc("GET /v1/mft/transfers", handler.ListMFTTransfers)
	// Provider SFTP file servers (#191): read-only listing and preview through
	// the pinned host key; files are never stored, changed or deleted.
	mux.Handle("GET /v1/connectors/{id}/sftp/files", scoped("integration:mft:read", handler.ListSFTPFiles))
	mux.Handle("GET /v1/connectors/{id}/sftp/preview", scoped("integration:mft:read", handler.PreviewSFTPFile))
	mux.Handle("GET /v1/connectors/{id}/sftp/sim-batch", scoped("integration:mft:sim-export", handler.SFTPSIMBatch))
	mux.Handle("GET /v1/connectors/{id}/sftp/lines", scoped("integration:mft:line-export", handler.SFTPLines))
	// Manual provider-portal changes (MVNO-C business flows section 6): an
	// approved exception is recorded; automated writes to the line wait until
	// it is reconciled by re-reading the line from the provider.
	mux.Handle("POST /v1/connectors/{id}/manual-changes", idem(scoped("integration:manual-change:write", handler.RecordManualChange)))
	mux.HandleFunc("GET /v1/manual-changes", handler.ListManualChanges)
	mux.Handle("POST /v1/manual-changes/{id}/reconcile", scoped("integration:manual-change:write", handler.ReconcileManualChange))
	// Port-out and SIM-change customer alerts (D08, #196).
	mux.HandleFunc("GET /v1/connectors/{id}/line-alert-settings", handler.GetLineAlertSettings)
	mux.Handle("PUT /v1/connectors/{id}/line-alert-settings", scoped("integration:connector:write", handler.PutLineAlertSettings))
	mux.HandleFunc("GET /v1/connectors/{id}/line-alert-email-settings", handler.GetLineAlertEmailSettings)
	mux.Handle("PUT /v1/connectors/{id}/line-alert-email-settings", scoped("integration:connector:write", handler.PutLineAlertEmailSettings))
	mux.HandleFunc("GET /v1/line-alerts", handler.ListLineAlerts)
	mux.HandleFunc("GET /v1/reconciliation/profiles", handler.ListReconciliationProfiles)
	mux.HandleFunc("GET /v1/reconciliation/runs", handler.ListReconciliationRuns)
	// INT-REC-003: breaks are worked by a person. Resolving one says what was
	// established about a subscriber's provider state, so it is scoped.
	mux.HandleFunc("GET /v1/reconciliation/exceptions", handler.ListReconciliationExceptions)
	mux.Handle("PATCH /v1/reconciliation/exceptions/{id}", scoped("integration:reconciliation:resolve", handler.TransitionReconciliationException))
	// Connector alerts (RUNBOOK §8.6) and reconciliation escalations.
	mux.HandleFunc("GET /v1/incidents", handler.ListIncidents)
	mux.Handle("PATCH /v1/incidents/{id}", scoped("integration:incident:write", handler.TransitionIncident))
	onCallRoutes(mux, scoped, handler)
	mux.HandleFunc("POST /v1/egress/validate", handler.ValidateEgressTarget)

	// §36 — Connections & Interfaces (INT-ARC-003: kill-switch required)
	mux.HandleFunc("GET /v1/connections", handler.ListConnections)
	mux.Handle("POST /v1/connections", scoped("integration:connector:write", handler.CreateConnection))
	mux.Handle("POST /v1/connections/{id}/kill-switch", scoped("integration:connector:write", handler.KillSwitchConnection))
	mux.HandleFunc("GET /v1/connections/{id}/interfaces", handler.ListInterfaces)
	mux.HandleFunc("GET /v1/connections/{id}/health", handler.GetConnectionHealth)

	// §36 — Schema & Mapping Version Registry (INT-API-006, INT-ARC-012)
	mux.HandleFunc("GET /v1/schema-versions", handler.ListSchemaVersions)
	mux.HandleFunc("GET /v1/mapping-versions", handler.ListMappingVersions)

	// INT-ARC-012 mapping registry. Writes carry integration:mapping:write, the
	// same scope as the external identifier registry: both decide what a provider
	// value means here.
	//
	// Registering a mapping is separately scoped. It is an attestation that the
	// mapping is fit for production, and INT-MON-006 makes a plan mapping a
	// financial one — so the author must not also be the approver, and holding
	// both scopes is what the domain refuses.
	mux.Handle("POST /v1/connectors/{id}/mappings", scoped("integration:mapping:write", handler.CreateMappingDefinition))
	mux.HandleFunc("GET /v1/connectors/{id}/mappings", handler.ListMappingDefinitions)
	mux.Handle("POST /v1/mappings/{id}/entries", scoped("integration:mapping:write", handler.AddMappingEntries))
	mux.HandleFunc("GET /v1/mappings/{id}/entries", handler.ListMappingEntries)
	mux.Handle("POST /v1/mappings/{id}/register", scoped("integration:mapping:approve", handler.RegisterMapping))
	mux.Handle("DELETE /v1/mapping-entries/{id}", scoped("integration:mapping:write", handler.DeactivateMappingEntry))

	// ZN-INT-IDD-001 §8 result-code registry. Same write scope as mappings: both
	// decide what a provider value means here, and a wrong class turns a refused
	// activation into a recorded success.
	mux.HandleFunc("GET /v1/connectors/{id}/result-codes", handler.ListResultCodes)
	mux.Handle("POST /v1/connectors/{id}/result-codes/import", scoped("integration:mapping:write", handler.ImportResultCodes))
	// Applies result codes and rate policies together, so it needs both scopes
	// that guard them separately.
	mux.Handle("POST /v1/connectors/{id}/reference-data/apply",
		RequireScope("integration:connector:write")(scoped("integration:mapping:write", handler.ApplyReferenceData)))

	// ZN-INT-IDD-001 §15 / §9 / §3 pre-dispatch guardrails. Test subscribers and
	// rate policies decide which real subscribers a connector may touch and how
	// fast; a brand authorization records a carrier's approval, so it carries the
	// activation scope rather than plain write.
	mux.HandleFunc("GET /v1/connectors/{id}/test-subscribers", handler.ListTestSubscribers)
	mux.Handle("POST /v1/connectors/{id}/test-subscribers", scoped("integration:connector:write", handler.AddTestSubscriber))
	mux.Handle("DELETE /v1/connectors/{id}/test-subscribers/{subscriber_id}", scoped("integration:connector:write", handler.RemoveTestSubscriber))
	mux.HandleFunc("GET /v1/connectors/{id}/rate-policies", handler.ListRatePolicies)
	mux.Handle("PUT /v1/connectors/{id}/rate-policies", scoped("integration:connector:write", handler.SetRatePolicies))
	mux.Handle("DELETE /v1/connectors/{id}/rate-policies/{policy_id}", scoped("integration:connector:write", handler.RemoveRatePolicy))
	// Provider callback endpoints: creating one hands out a secret URL, so it is
	// an activation-level action.
	// A retried rotation must not rotate twice and kill the URL MVNOC holds.
	mux.Handle("POST /v1/connectors/{id}/callback-endpoints", idem(scoped("integration:connector:activate", handler.CreateCallbackEndpoint)))
	mux.HandleFunc("GET /v1/connectors/{id}/callback-endpoints", handler.GetCallbackEndpoint)
	mux.Handle("PUT /v1/connectors/{id}/callback-endpoints/{endpoint_id}", scoped("integration:connector:activate", handler.UpdateCallbackEndpoint))
	mux.HandleFunc("GET /v1/connectors/{id}/callbacks", handler.ListProviderCallbacks)
	mux.HandleFunc("GET /v1/connectors/{id}/callback-refusals", handler.ListCallbackRefusals)
	mux.HandleFunc("GET /v1/connectors/{id}/brand-authorizations", handler.ListBrandAuthorizations)
	mux.Handle("POST /v1/connectors/{id}/brand-authorizations", scoped("integration:connector:activate", handler.AddBrandAuthorization))
	mux.Handle("DELETE /v1/connectors/{id}/brand-authorizations/{authorization_id}", scoped("integration:connector:activate", handler.RevokeBrandAuthorization))

	// §36 — SLA & Rate Limit Profiles (INT-API-018)
	mux.HandleFunc("GET /v1/sla-profiles", handler.ListSLAProfiles)
	mux.HandleFunc("GET /v1/rate-limit-profiles", handler.ListRateLimitProfiles)

	// §22 — Telecom Gateways (SMPP, SIP, eSIM RSP, Roaming, Number Portability)
	mux.HandleFunc("GET /v1/telecom/gateways", handler.ListTelecomGateways)
	mux.HandleFunc("GET /v1/telecom/gateways/{id}/sessions", handler.GetTelecomGatewaySession)
	mux.HandleFunc("GET /v1/telecom/roaming/batches", handler.ListRoamingBatches)
	mux.HandleFunc("GET /v1/telecom/esim/profiles", handler.ListESIMProfiles)
	mux.HandleFunc("GET /v1/telecom/portability/requests", handler.ListPortabilityRequests)

	// §20 — AS2 / B2B (INT-B2B-001/002/003)
	mux.HandleFunc("GET /v1/b2b/as2/partners", handler.ListAS2Partners)
	mux.HandleFunc("GET /v1/b2b/as2/exchanges", handler.ListAS2Exchanges)
	mux.HandleFunc("GET /v1/b2b/as2/certificates", handler.ListAS2Certificates)

	// §23 — mTLS Security Profiles (ADR-013, INT-SEC-005/006)
	mux.HandleFunc("GET /v1/security/mtls-profiles", handler.ListMTLSProfiles)
	mux.Handle("POST /v1/security/mtls-profiles", scoped("integration:connector:write", handler.CreateMTLSProfile))

	// §11 — IDD (Integration Design Document) Registry
	mux.HandleFunc("GET /v1/idds", handler.ListIDDs)

	// External Identifier Registry (§9). The table has existed since migration
	// 000009 with no Go code referencing it at all, so an external id resolved to
	// a canonical resource nowhere and INT-MAP-004 conflicts could not be
	// detected. Registering a mapping is what binds a provider's identifier to
	// one of ours, so it carries a scope; resolution is an ordinary tenant read.
	mux.Handle("POST /v1/external-identifiers", scoped("integration:mapping:write", handler.RegisterExternalIdentifier))
	mux.HandleFunc("GET /v1/external-identifiers", handler.ListExternalIdentifiers)
	mux.HandleFunc("GET /v1/external-identifiers/resolve", handler.ResolveExternalIdentifier)
	mux.Handle("POST /v1/external-identifiers/{id}/tombstone", scoped("integration:mapping:write", handler.TombstoneExternalIdentifier))

	// ── Middleware Chain ────────────────────────────────────────────────────────
	// Tenant/brand come from the verified JWT (architecture rule: never a header).
	// /health stays public — auth + tenant guard are skipped for it.
	authed := RequireTenantID(mux)
	authed = AuthMiddleware(verifier, logger)(authed)

	// The inbound gateway needs its own mux so it can use a path parameter while
	// staying outside the JWT chain. Keeping it off the authed mux is deliberate:
	// a route that must be reachable without a token should not be one line away
	// from routes that must not be.
	inboundMux := http.NewServeMux()
	inboundMux.HandleFunc("POST "+inboundWebhookPrefix+"{connection_id}", handler.ReceiveInboundWebhook)
	// Provider callbacks (ZN-INT-IDD-001 §7; Transatel events, #178): public,
	// authenticated inside the handler by the URL secret, the endpoint's source
	// allowlist and, where the provider signs, the signature.
	inboundMux.HandleFunc("POST "+providerCallbackPrefix+"{provider}/{endpoint_id}/{token}", handler.ReceiveProviderCallback)

	var root http.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Public routes — no auth. Everything else falls through to the JWT chain.
		switch r.URL.Path {
		case "/health", "/healthz":
			health.ServeHTTP(w, r)
			return
		case "/swagger":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write(swaggerHTML)
			return
		case "/swagger/openapi.yaml":
			w.Header().Set("Content-Type", "application/x-yaml")
			_, _ = w.Write(openapiYAML)
			return
		}
		if r.Method == http.MethodPost && (strings.HasPrefix(r.URL.Path, inboundWebhookPrefix) ||
			strings.HasPrefix(r.URL.Path, providerCallbackPrefix)) {
			inboundMux.ServeHTTP(w, r)
			return
		}
		authed.ServeHTTP(w, r)
	})

	root = CorrelationIDMiddleware(root)
	root = LoggingMiddleware(logger)(root)
	root = CORSMiddleware(cfg.AllowedOrigins)(root)
	root = RecoveryMiddleware(logger)(root)

	srv := &http.Server{
		Addr:        cfg.HTTPAddr,
		Handler:     root,
		ReadTimeout: 15 * time.Second,
		// Longer than the largest provider time limit (50 s) plus a provider login
		// (15 s): a shorter value drops the answer of a call that did complete.
		WriteTimeout: 70 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

	return &HTTPServer{server: srv, logger: logger, cfg: cfg}
}

func (s *HTTPServer) Start() error {
	s.logger.Info(fmt.Sprintf("REST HTTP Gateway listening on %s", s.cfg.HTTPAddr))
	if err := s.server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}

func (s *HTTPServer) Shutdown(ctx context.Context) error {
	s.logger.Info("stopping REST HTTP Gateway")
	return s.server.Shutdown(ctx)
}
