package main

import (
	"context"
	"crypto/rand"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"strings"
	"syscall"
	linealertUC "zoikonex/integration-ecosystem/internal/usecase/linealert"
	manualchangeUC "zoikonex/integration-ecosystem/internal/usecase/manualchange"
	oncallUC "zoikonex/integration-ecosystem/internal/usecase/oncall"
	sftpfilesUC "zoikonex/integration-ecosystem/internal/usecase/sftpfiles"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/joho/godotenv"
	googlegrpc "google.golang.org/grpc"

	btadapter "zoikonex/integration-ecosystem/internal/adapter/btwholesale"
	"zoikonex/integration-ecosystem/internal/adapter/claude"
	nexusadapter "zoikonex/integration-ecosystem/internal/adapter/nexus"
	stripeadapter "zoikonex/integration-ecosystem/internal/adapter/stripe"
	transateladapter "zoikonex/integration-ecosystem/internal/adapter/transatel"
	"zoikonex/integration-ecosystem/internal/config"
	grpcDelivery "zoikonex/integration-ecosystem/internal/delivery/grpc"
	httpDelivery "zoikonex/integration-ecosystem/internal/delivery/http"
	domcallback "zoikonex/integration-ecosystem/internal/domain/callback"
	domcred "zoikonex/integration-ecosystem/internal/domain/credential"
	"zoikonex/integration-ecosystem/internal/domain/docproposal"
	"zoikonex/integration-ecosystem/internal/domain/guardrail"
	"zoikonex/integration-ecosystem/internal/domain/providercontract"
	domwh "zoikonex/integration-ecosystem/internal/domain/webhook"
	credstore "zoikonex/integration-ecosystem/internal/repository/credential"
	"zoikonex/integration-ecosystem/internal/repository/customeraccount"
	"zoikonex/integration-ecosystem/internal/repository/egress"
	ledgerrepo "zoikonex/integration-ecosystem/internal/repository/ledger"
	"zoikonex/integration-ecosystem/internal/repository/oauth2cc"
	pgstore "zoikonex/integration-ecosystem/internal/repository/postgres"
	"zoikonex/integration-ecosystem/internal/repository/secretseal"
	callbackUC "zoikonex/integration-ecosystem/internal/usecase/callback"
	capabilityUC "zoikonex/integration-ecosystem/internal/usecase/capability"
	connectorUC "zoikonex/integration-ecosystem/internal/usecase/connector"
	dlqUC "zoikonex/integration-ecosystem/internal/usecase/dlq"
	docproposalUC "zoikonex/integration-ecosystem/internal/usecase/docproposal"
	guardrailUC "zoikonex/integration-ecosystem/internal/usecase/guardrail"
	inboundwebhookUC "zoikonex/integration-ecosystem/internal/usecase/inboundwebhook"
	invocationUC "zoikonex/integration-ecosystem/internal/usecase/invocation"
	onboardingUC "zoikonex/integration-ecosystem/internal/usecase/onboarding"
	providergatewayUC "zoikonex/integration-ecosystem/internal/usecase/providergateway"
	reconciliationUC "zoikonex/integration-ecosystem/internal/usecase/reconciliation"
	resultcodeUC "zoikonex/integration-ecosystem/internal/usecase/resultcode"
	webhookUC "zoikonex/integration-ecosystem/internal/usecase/webhook"

	outboxrelay "github.com/zoiko/zoikonex/packages/platform/outboxrelay"
	"zoikonex/integration-ecosystem/internal/domain/outbox"

	"github.com/zoiko/zoikonex/packages/platform/healthcheck"
	"github.com/zoiko/zoikonex/packages/platform/idempotency"
	"github.com/zoiko/zoikonex/packages/platform/mailer"
	"github.com/zoiko/zoikonex/packages/platform/telemetry"
	"github.com/zoiko/zoikonex/packages/platform/vaulttoken"
	"time"
	"zoikonex/integration-ecosystem/internal/scheduler"
)

func main() {
	_ = godotenv.Load()

	// Initialize OpenTelemetry (ZN-ADR-012)
	otelCtx, otelCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer otelCancel()
	shutdownTelemetry, err := telemetry.InitTracer(otelCtx, "integration-ecosystem")
	if err != nil {
		slog.Error("failed to initialize OpenTelemetry", slog.String("error", err.Error()))
	} else {
		defer func() {
			shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer shutdownCancel()
			if err := shutdownTelemetry(shutdownCtx); err != nil {
				slog.Error("failed to shutdown OpenTelemetry", slog.String("error", err.Error()))
			}
		}()
	}

	// ─── Logger ───────────────────────────────────────────────────────────────
	logger := telemetry.SetupLogger("integration-ecosystem")
	slog.SetDefault(logger)

	// ─── Config ───────────────────────────────────────────────────────────────
	cfg := config.Load()
	if err := cfg.Validate(); err != nil {
		logger.Error("invalid configuration", slog.String("error", err.Error()))
		os.Exit(1)
	}
	logger.Info("configuration loaded",
		slog.String("http_addr", cfg.HTTPAddr),
		slog.String("grpc_addr", cfg.GRPCAddr),
	)

	// ─── PostgreSQL ───────────────────────────────────────────────────────────
	pool, err := pgxpool.New(context.Background(), cfg.PostgresDSN)
	if err != nil {
		logger.Error("failed to create postgres pool", slog.String("error", err.Error()))
		os.Exit(1)
	}
	defer pool.Close()

	if err := pool.Ping(context.Background()); err != nil {
		logger.Error("postgres ping failed", slog.String("error", err.Error()))
		os.Exit(1)
	}
	logger.Info("postgres connected")

	// ─── Repositories ─────────────────────────────────────────────────────────
	txManager := pgstore.NewTxManager(pool)
	connectorRepo := pgstore.NewConnectorRepository(pool)
	dlqRepo := pgstore.NewDLQRepository(pool)
	outboxRepo := pgstore.NewOutboxRepository(pool)
	operationRepo := pgstore.NewOperationRepository(pool)
	invocationRepo := pgstore.NewInvocationRepository(pool)
	subscriptionRepo := pgstore.NewWebhookSubscriptionRepository(pool)
	deliveryRepo := pgstore.NewWebhookDeliveryRepository(pool)
	attemptRepo := pgstore.NewWebhookAttemptRepository(pool)
	credentialRepo := pgstore.NewCredentialRepository(pool)
	activationRepo := pgstore.NewActivationRepository(pool)

	// ─── Idempotency Store ───────────────────────────────────────────────────
	// INT-API-009..013. Durable, fingerprinted, and it records the outcome a
	// retry is answered with. Same shape as the payments store, so a provider
	// call is idempotent on both sides of the boundary or on neither.
	idemStore := pgstore.NewIdempotencyStore(pool)

	// ─── Secret sealing (outbound webhook signing) ────────────────────────────
	// HMAC is symmetric, so the dispatcher must be able to recover the secret it
	// signs with. Sealed under a key held outside the database.
	//
	// Absent key => webhooks disabled, service still serves registry + DLQ. A bad
	// key is still fatal: that is misconfiguration, not absent configuration.
	var sealer *secretseal.Sealer
	if cfg.WebhooksEnabled() {
		sealer, err = secretseal.New(cfg.WebhookSecretEncKey, cfg.WebhookSecretKeyID)
		if err != nil {
			logger.Error("failed to initialise webhook secret sealer", slog.String("error", err.Error()))
			os.Exit(1)
		}
		logger.Info("webhook secret sealer ready", slog.String("key_id", sealer.KeyID()))
	} else {
		logger.Warn("outbound webhooks DISABLED: WEBHOOK_SECRET_ENC_KEY is not set — /v1/hub, /v1/webhooks/* and /v1/events/publish will answer 503")
	}

	// ─── Credential resolver (connector vault paths) ──────────────────────────
	var credResolver domcred.Resolver
	if cfg.GatewayEnabled() {
		credResolver, err = credstore.New(cfg.VaultAddr, cfg.VaultToken, cfg.AllowDevCredentials, nil)
		if err != nil {
			logger.Error("failed to initialise credential resolver", slog.String("error", err.Error()))
			os.Exit(1)
		}
		logger.Info("credential resolver ready", slog.String("backend", credResolver.Name()))
	} else {
		logger.Warn("outbound connector invocation DISABLED: neither VAULT_ADDR nor ALLOW_DEV_CREDENTIALS is set — /v1/connectors/{id}/invoke will answer 503")
	}

	// ─── Egress guard + outbound HTTP clients ─────────────────────────────────
	// ED-2026-08 §9.1: tenant-supplied URLs are untrusted input into a privileged
	// outbound path. The guard refuses blocked address ranges, re-validates the
	// address the transport is about to dial (closing the DNS-rebinding window)
	// and never follows a 3xx (§8.3). Application-level control only — platform
	// egress firewall policy is the independent second barrier.
	egressGuard := egress.NewGuard(egress.Policy{
		AllowInsecureHTTP:     cfg.WebhookAllowInsecure,
		AllowPrivateAddresses: cfg.EgressAllowPrivate,
		ExtraBlockedCIDRs:     cfg.EgressBlockedCIDRs,
	})

	// Webhook egress: hardened, timeout per attempt.
	webhookClient := egressGuard.NewClient(cfg.WebhookRequestTimeout)

	// Provider egress: pooled, no client-level timeout because per-call deadlines
	// come from the connector's timeout_ms via context. Redirects are refused here
	// too — a provider redirect is equally capable of relocating a credentialled
	// request.
	outboundClient := egressGuard.NewClient(0)
	_ = http.DefaultClient

	// ─── Use Cases ────────────────────────────────────────────────────────────
	connectorUsecase := connectorUC.NewConnectorUsecase(connectorRepo, outboxRepo, txManager)
	dlqUsecase := dlqUC.NewDLQUsecase(dlqRepo, pgstore.NewDLQActionRepository(pool), outboxRepo, txManager)
	capabilityUsecase := capabilityUC.NewUsecase(operationRepo, connectorRepo, outboxRepo, txManager, newUUID, pgstore.NewInvocationSuccessFinder(pool))

	// Each subsystem is left nil when its prerequisite secret is absent; the HTTP
	// layer turns that into a 503 on those routes only.
	// The result-code registry (ZN-INT-IDD-001 §8): what each provider code means
	// is data, imported per connector, not compiled in.
	resultCodeRepo := pgstore.NewResultCodeRepository(pool)

	// Subscriber identifiers are kept as a keyed HMAC plus last four digits
	// everywhere this service stores them: test subscribers, per-subscriber
	// rate budgets and provider callbacks.
	var subscriberHasher *guardrail.Hasher
	if cfg.SubscriberHashKey != "" {
		h, err := guardrail.NewHasher([]byte(cfg.SubscriberHashKey))
		if err != nil {
			logger.Error("invalid SUBSCRIBER_HASH_KEY", slog.String("error", err.Error()))
			os.Exit(1)
		}
		subscriberHasher = h
	} else {
		logger.Warn("SUBSCRIBER_HASH_KEY not set: UAT test subscribers and per-subscriber rate limits cannot be checked, so calls that need them are refused and callbacks keep only last four digits")
	}

	// Line protection (D08, backend #196): customer-account decides port-out
	// validations, SIM-change and line cancellation checks. Without its settings every port-out
	// validation is answered with the endpoint's fallback code (never 7A) and
	// every SIM change and Nexus line cancellation is refused.
	var portOutValidator domcallback.PortOutValidator
	var simChanges invocationUC.SIMChangeChecker
	var cancellations invocationUC.CancellationChecker
	var alertContacts linealertUC.ContactFinder
	var alertHolds linealertUC.HoldChecker
	lineProtectionCfg := customeraccount.Config{BaseURL: cfg.CustomerAccountURL, TokenURL: cfg.IdentityTokenURL,
		ClientID: cfg.LineProtectionClientID, ClientSecret: cfg.LineProtectionClientSecret}
	if lineProtectionCfg.Complete() {
		client := customeraccount.New(lineProtectionCfg, nil)
		portOutValidator, simChanges, cancellations, alertContacts, alertHolds = client, client, client, client, client
	} else {
		logger.Warn("line protection DISABLED: set CUSTOMER_ACCOUNT_URL, IDENTITY_TOKEN_URL, LINE_PROTECTION_CLIENT_ID and LINE_PROTECTION_CLIENT_SECRET; until then every port-out is held and every SIM change and US line cancellation is refused")
	}
	// Port-out and SIM-change customer alerts (D08, #196): queued with the
	// request, sent once through the carrier's admin SMS by lineAlertSender.
	lineAlertRepo := pgstore.NewLineAlertRepository(pool)
	lineAlertQueue := linealertUC.NewQueue(lineAlertRepo)
	callbackUsecase := callbackUC.New(pgstore.NewCallbackRepository(pool), resultCodeRepo, nexusadapter.CallbackParser{Hasher: subscriberHasher},
		portOutValidator, outboxRepo, txManager, logger).
		WithProvider(transateladapter.ProviderName, transateladapter.CallbackParser{Hasher: subscriberHasher}).
		WithPortOutAlerts(lineAlertQueue)

	var trustedProxies []netip.Prefix
	for _, cidr := range cfg.CallbackTrustedProxyCIDRs {
		trustedProxies = append(trustedProxies, netip.MustParsePrefix(strings.TrimSpace(cidr)))
	}

	// Pre-dispatch guardrails (ZN-INT-IDD-001 §3, §9, §15): UAT confinement,
	// provider rate limits and sub-brand authorizations, all held as data.
	guardrails := pgstore.NewGuardrailRepository(pool)

	var invocationUsecase invocationUC.Usecase
	// INT-REL-001 / INT-API-019: a failing partner is suspended before it ties
	// up workers or is hammered during an outage. Nil while the gateway is off,
	// and the readiness report reads that rather than assuming it.
	var providerBreakers *domwh.BreakerRegistry
	if cfg.GatewayEnabled() {
		providerBreakers = domwh.NewBreakerRegistry(cfg.ConnectorPerConnectorConcurrency, cfg.ConnectorPerTenantConcurrency)
		nexusTokens := nexusadapter.NewTokenProvider(credResolver, outboundClient, logger)
		btInterpreter := btadapter.NewInterpreter()
		// OAUTH2_CLIENT_CREDENTIALS: provider-neutral, configured entirely by
		// each connector's credential and base_url.
		oauth2Tokens := oauth2cc.NewTokenProvider(credResolver, outboundClient, logger,
			oauth2cc.Options{RefreshMargin: cfg.OAuth2TokenRefreshMargin})
		invocationUsecase = invocationUC.NewUsecase(
			connectorRepo, operationRepo, invocationRepo, credResolver, dlqUsecase,
			invocationUC.NewRateLimiter(), outboundClient, logger,
			invocationUC.Options{
				RequireCertification: cfg.RequireConnectorCertification,
				DefaultTimeout:       cfg.ConnectorDefaultTimeout,
				MaxAttempts:          cfg.ConnectorMaxAttempts,
				// Nexus answers business failures with HTTP 200; without its
				// interpreter a refused activation is recorded as a success.
				Interpreters: map[string]invocationUC.ResponseInterpreter{
					nexusadapter.ProviderName: nexusadapter.NewInterpreter(resultCodeRepo, logger),
					// BT Wholesale: status-only classification that keeps BT error
					// prose (which may echo a site contact) out of the ledger and DLQ,
					// and no automatic retry for anything not auto-retry-safe.
					btadapter.ProviderName: btInterpreter,
					// Transatel: a 201 on a write is accepted, not applied, and its
					// transactionId is kept so the confirming event can complete it.
					transateladapter.ProviderName: transateladapter.NewInterpreter(),
				},
				// BT requires a fresh APIGW-Tracking-Header on every request, and
				// apigw-client-id (from the connector credential) on orders.
				Decorators: map[string]invocationUC.RequestDecorator{
					btadapter.ProviderName: btInterpreter,
				},
				// Broadband writes and qualification are reserved for the
				// canonical gateway on every FIXED_BROADBAND connector, whatever
				// its provider_name; only the catalogue's reads stay invocable
				// on POST /v1/connectors/{id}/invoke.
				CapabilityPolicies: map[string]invocationUC.DispatchPolicy{
					string(providercontract.CapabilityFixedBroadband): btadapter.BroadbandPolicy{},
				},
				Tokens:       nexusadapter.GatewayTokens{Provider: nexusTokens},
				OAuth2Tokens: oauth2cc.GatewayTokens{Provider: oauth2Tokens},
				VaultMount:   cfg.VaultMount,
				// A fast provider can call back before the ledger row exists.
				Completions:   callbackUsecase,
				Keys:          pgstore.NewInvocationKeyStore(pool),
				Breakers:      providerBreakers,
				SIMChanges:    simChanges,
				Cancellations: cancellations,
				LineAlerts:    lineAlertQueue,
				Guardrails: &invocationUC.Guardrails{
					TestSubscribers:     guardrails.TestSubscribers(),
					RatePolicies:        guardrails.RatePolicies(),
					Limiter:             guardrails.Limiter(),
					BrandAuthorizations: guardrails.BrandAuthorizations(),
					Hasher:              subscriberHasher,
					ManualChanges:       pgstore.NewManualChangeRepository(pool),
				},
			},
			newUUID,
		)
	}

	// Onboarding: credential submission (§4.4) + maker-checker activation (§10).
	// Requires a Vault WRITER — §4.4 forbids a competing key hierarchy, so without
	// Vault the routes answer 503 rather than storing secrets somewhere else.
	var onboardingUsecase onboardingUC.Usecase
	if credWriter := credstore.NewWriter(cfg.VaultAddr, cfg.VaultToken, nil); credWriter != nil {
		onboardingUsecase = onboardingUC.NewUsecase(
			credentialRepo, activationRepo, connectorRepo, connectorUsecase,
			credWriter, outboxRepo, txManager, cfg.VaultMount, newUUID,
			guardrails.TestSubscribers(),
		)
		logger.Info("connector onboarding ready", slog.String("vault_mount", cfg.VaultMount))
	} else {
		logger.Warn("connector onboarding DISABLED: VAULT_ADDR/VAULT_TOKEN not set — credential submission and maker-checker activation will answer 503")
	}

	// Adapter registry for the canonical provider contract (§6). Adapters are
	// registered explicitly at startup: a duplicate registration is a hard error,
	// so two adapters for one provider is caught here rather than by a mis-shaped
	// request in production.
	adapterRegistry := providercontract.NewRegistry()
	if err := adapterRegistry.Register(stripeadapter.New()); err != nil {
		logger.Error("failed to register provider adapter", slog.String("error", err.Error()))
		os.Exit(1)
	}
	// Nexus provisioning (ZN-INT-IDD-001). Registered with a mapping factory, not
	// a mapper: the gateway binds it to the resolved connector per call, so plan,
	// feature and status mappings are always that connector's, for the caller's
	// tenant. Only the canonical READS are routed; no provisioning write is.
	if err := adapterRegistry.Register(nexusadapter.NewRegistered(
		nexusadapter.RegistryMappings(pgstore.NewMappingRepository(pool)))); err != nil {
		logger.Error("failed to register provider adapter", slog.String("error", err.Error()))
		os.Exit(1)
	}
	// Transatel provisioning (Zoiko Mobile UK, ZN-INT-MVNO-001 §5C): subscriber
	// reads, plus activation translation the gateway does not yet expose. Bound
	// per connector like Nexus, so status and plan mappings are that connector's.
	if err := adapterRegistry.Register(transateladapter.New(pgstore.NewMappingRepository(pool))); err != nil {
		logger.Error("failed to register provider adapter", slog.String("error", err.Error()))
		os.Exit(1)
	}
	// BT Wholesale fixed broadband (issue #69). Bound per connector, so every
	// BT identifier (CUG, reseller, offerings, billing account) comes from that
	// connector's registered mappings. The gateway dispatches the reads only:
	// broadband writes are not enabled here (no WithBroadbandWrites), and
	// qualification is refused until BT confirms its side effect.
	if err := adapterRegistry.Register(btadapter.New(pgstore.NewMappingRepository(pool))); err != nil {
		logger.Error("failed to register provider adapter", slog.String("error", err.Error()))
		os.Exit(1)
	}
	logger.Info("provider adapters registered",
		slog.String("contract_version", providercontract.ContractVersion),
		slog.Any("payment_providers", adapterRegistry.Providers(providercontract.CapabilityPayment)),
		slog.Any("provisioning_providers", adapterRegistry.Providers(providercontract.CapabilityProvisioning)),
		slog.Any("fixed_broadband_providers", adapterRegistry.Providers(providercontract.CapabilityFixedBroadband)))

	var providerGateway providergatewayUC.Usecase
	if invocationUsecase != nil {
		providerGateway = providergatewayUC.NewUsecase(connectorRepo, adapterRegistry, invocationUsecase, logger,
			// Brand routing (issue #66): a sub-brand reaches a connector it is
			// authorised on, by the same records the write guardrail enforces.
			providergatewayUC.WithBrandAuthorizations(guardrails.BrandAuthorizations()),
			// SIM activation status: what was recorded of an activation by its
			// key, and the provider notification that completed it, tied to the
			// SIM by the ICCID's keyed HMAC.
			providergatewayUC.WithActivationTracking(pgstore.NewInvocationOperationReader(pool), subscriberHasher),
			// Activation readiness (issue #230 deployment gate): Vault token,
			// read permission and secret metadata, never the secret's data.
			providergatewayUC.WithCredentialReadiness(credentialReadiness(cfg.VaultAddr, cfg.VaultToken, cfg.AllowDevCredentials)))
	}

	var webhookUsecase webhookUC.SubscriptionUsecase
	var fanoutUsecase webhookUC.FanoutUsecase
	if cfg.WebhooksEnabled() {
		webhookUsecase = webhookUC.NewSubscriptionUsecase(
			subscriptionRepo, deliveryRepo, outboxRepo, txManager, sealer,
			cfg.WebhookAllowInsecure, newUUID,
		)
		fanoutUsecase = webhookUC.NewFanoutUsecase(subscriptionRepo, deliveryRepo, logger)
	}

	// ─── JWT Verifier ─────────────────────────────────────────────────────────
	jwtVerifier, err := httpDelivery.NewJWTVerifier(cfg.IdentityJWKSURL)
	if err != nil {
		logger.Error("failed to initialize JWT verifier", slog.String("error", err.Error()))
		os.Exit(1)
	}

	// ─── Reconciliation Scheduler ─────────────────────────────────────────────
	// Profiles come from integration.reconciliation_profiles rather than the
	// single hardcoded literal that used to be registered here, and runs and
	// incidents are persisted.
	//
	// No Engine is passed, because none exists in this service. That is the
	// honest position: a due profile is recorded ENGINE_UNAVAILABLE and raises a
	// P1 incident. It previously reported a 1000/1000 match with zero variance
	// for a comparison that was never performed.
	extRepo := pgstore.NewExtRepository(pool)

	// ─── Inbound webhook gateway (§17.1) ──────────────────────────────────────
	// Shares the sealer with outbound signing: both need the plaintext secret
	// back, because HMAC is symmetric in either direction. Nil sealer means nil
	// use case, and the route answers 503 naming the missing variable rather
	// than accepting traffic it cannot verify.
	var inboundWebhookUsecase *inboundwebhookUC.Usecase
	if sealer != nil {
		inboundWebhookUsecase = inboundwebhookUC.New(
			pgstore.NewInboundWebhookRepository(pool), sealer, outboxRepo, logger)
	} else {
		logger.Warn("inbound webhook gateway DISABLED: WEBHOOK_SECRET_ENC_KEY is not set — " +
			"POST /v1/webhooks/inbound/{connection_id} will answer 503")
	}
	// The §28 engine. It reads the two legs this service owns — what ZoikoNex
	// believes it did, and the provider's own account of events — and records
	// which legs it compared.
	//
	// The authoritative ledger is the third leg and belongs to
	// finance-fabric-ledger, so a run here compares two of three. That is why
	// coverage is reported rather than assumed: a two-way comparison is recorded
	// as INCOMPLETE_COVERAGE, never MATCHED. Adding a ledger reader later is one
	// more source in this list and nothing else changes.
	reconciliationLegs := []reconciliationUC.LegSource{
		pgstore.NewPlatformLegSource(pool),
		pgstore.NewProviderLegSource(pool),
	}
	// The third leg. Read over HTTP from finance-fabric-ledger, which owns
	// finance.journal_entries — a cross-schema read from here would make this
	// service a second reader of another domain's source of truth (P0-3).
	//
	// Added unconditionally: the source itself reports unavailability when
	// unconfigured, so the engine sees one consistent set of legs and the coverage
	// it records reflects what was actually readable.
	reconciliationLegs = append(reconciliationLegs, ledgerrepo.New(
		cfg.LedgerURL, cfg.LedgerServiceToken, egressGuard.NewClient(30*time.Second), logger))
	if !cfg.LedgerReadable() {
		logger.Warn("reconciliation ledger leg DISABLED: LEDGER_URL or LEDGER_SERVICE_TOKEN is unset — " +
			"runs will compare two of three legs and record INCOMPLETE_COVERAGE rather than MATCHED")
	}

	reconciliationEngine := reconciliationUC.New(
		pgstore.NewExceptionRepository(pool), logger, reconciliationLegs...)

	recRunner := scheduler.NewReconciliationRunner(15*time.Minute, scheduler.Deps{
		Engine:    reconciliationEngine,
		Store:     extRepo,
		Incidents: extRepo,
		Source:    extRepo,
		Logger:    logger,
	})

	// ─── HTTP REST Gateway ───────────────────────────────────────────────────
	// AI-assisted connector onboarding. Nil analyser when ANTHROPIC_API_KEY is
	// unset, which leaves the routes answering 503 rather than blocking startup:
	// every connector can still be configured by hand, so this is additive.
	docProposalUsecase := docproposalUC.NewUsecase(
		pgstore.NewDocProposalRepository(pool),
		claudeAnalyser(os.Getenv("ANTHROPIC_API_KEY")),
		capabilityUsecase,
		connectorRefs{uc: connectorUsecase},
	)

	httpHandler := httpDelivery.NewHTTPHandler(
		logger, connectorUsecase, dlqUsecase,
		capabilityUsecase, invocationUsecase, webhookUsecase, fanoutUsecase,
		attemptRepo, onboardingUsecase, providerGateway,
		recRunner,
		extRepo,
		inboundWebhookUsecase,
		cfg.IntegrationEnvironment(),
		egressGuard,
		pgstore.NewExternalIDRepository(pool),
		capabilityUC.NewSeeder(capabilityUsecase, logger),
		pgstore.NewMappingRepository(pool),
		docProposalUsecase,
		resultcodeUC.NewUsecase(resultCodeRepo, outboxRepo, txManager),
		guardrailUC.NewUsecase(guardrails.TestSubscribers(), guardrails.RatePolicies(),
			guardrails.BrandAuthorizations(), subscriberHasher, outboxRepo, txManager),
		callbackUsecase,
		httpDelivery.CallbackConfig{PublicBaseURL: cfg.PublicCallbackBaseURL, TrustedProxies: trustedProxies},
	)
	httpHandler.SetLedgerReadable(cfg.LedgerReadable())
	httpHandler.SetProviderBreakerWired(providerBreakers != nil)
	httpHandler.SetSuccessFinder(pgstore.NewInvocationSuccessFinder(pool))
	// Manual provider-portal changes, reconciled through the canonical gateway.
	if providerGateway != nil {
		httpHandler.SetManualChanges(manualchangeUC.New(pgstore.NewManualChangeRepository(pool), connectorRepo,
			subscriberHasher, providerGateway, outboxRepo, txManager))
	}
	// Provider SFTP file servers (#191): read with the connector's own login.
	var sftpFiles *sftpfilesUC.Usecase
	if credResolver != nil {
		sftpFiles = sftpfilesUC.New(connectorRepo, credResolver, cfg.VaultMount, sftpfilesUC.LiveServer())
		httpHandler.SetSFTPFiles(sftpFiles)
	}

	// ─── Shared Health Check ──────────────────────────────────────────────────
	healthHandler := healthcheck.New("integration-ecosystem").
		AddCheck("postgres", healthcheck.Hard, func(ctx context.Context) error {
			return pool.Ping(ctx)
		})

	if len(cfg.KafkaBrokers) > 0 {
		healthHandler.AddCheck("kafka", healthcheck.Soft, func(ctx context.Context) error {
			var dialer net.Dialer
			for _, b := range cfg.KafkaBrokers {
				if b == "" {
					continue
				}
				conn, err := dialer.DialContext(ctx, "tcp", b)
				if err == nil {
					conn.Close()
					return nil
				}
			}
			return fmt.Errorf("failed to connect to any kafka broker")
		})
	}

	// Soft: the registry and callbacks work without it, connector calls do not.
	storeMonitor := credstore.NewStoreMonitor(cfg.VaultAddr, nil, logger)
	if storeMonitor != nil {
		healthHandler.AddCheck("credential_store", healthcheck.Soft, storeMonitor.Check)
	}

	httpServer := httpDelivery.NewHTTPServer(cfg, logger, httpHandler, jwtVerifier, idemStore, healthHandler)

	// ─── gRPC Server ─────────────────────────────────────────────────────────
	interceptorChain := grpcDelivery.ChainUnaryInterceptors(
		grpcDelivery.RecoveryInterceptor(logger),
		grpcDelivery.LoggingInterceptor(logger),
		grpcDelivery.TenantInterceptor(),
	)

	grpcServer := googlegrpc.NewServer(
		googlegrpc.UnaryInterceptor(interceptorChain),
	)

	// NOTE: gRPC service registration will be added when proto definitions
	// are generated. The gRPC server is wired and ready.
	_ = grpcServer

	// ─── Outbox Relay ─────────────────────────────────────────────────────────
	relayAdapter := &outboxRelayAdapter{repo: outboxRepo, pool: pool}
	relay := outboxrelay.New(relayAdapter, cfg.KafkaBrokers, nil, logger)
	relay.SetPollInterval(cfg.OutboxPollInterval)
	relay.SetBatchSize(cfg.OutboxBatchSize)

	outboxCtx, cancelOutbox := context.WithCancel(context.Background())
	defer cancelOutbox()
	go relay.Start(outboxCtx)

	// INT-API-013: keys are retained 30 days, not the 24h the previous store
	// hard-coded. This service brokers payment authorization and provisioning,
	// so the financially material floor is the one that applies to all of it.
	idemSweeper := idempotency.NewSweeper(idemStore, 30*24*time.Hour, time.Hour, logger)
	go idemSweeper.Run(outboxCtx)

	// ─── Reconciliation Runner ────────────────────────────────────────────────
	reconciliationCtx, cancelReconciliation := context.WithCancel(context.Background())
	defer cancelReconciliation()
	go recRunner.Start(reconciliationCtx)

	// ─── Connector Alerts (G7, RUNBOOK §8.6) ──────────────────────────────────
	// Opens an incident when a connector's calls show a credential failure,
	// provider throttling, our own rate policies refusing, or unmapped answers.
	alertRunner := scheduler.NewConnectorAlertRunner(5*time.Minute, extRepo, extRepo, logger)
	go alertRunner.Start(reconciliationCtx)

	// ─── File alarms (#192, RUNBOOK §8.9) ─────────────────────────────────────
	// Opens an incident when MVNO-C's files are missing, late, repeated or
	// unusable, or the file server cannot be read.
	if sftpFiles != nil {
		go sftpfilesUC.NewWatcher(sftpFiles, extRepo, logger).Start(reconciliationCtx, time.Hour)
	}

	// ─── Line alerts (D08, #196) ─────────────────────────────────────────────
	// Sends queued port-out and SIM-change alerts through the carrier, once
	// each. Without the gateway they stay queued and the 60 s incident fires.
	httpHandler.SetLineAlerts(linealertUC.NewSettings(lineAlertRepo))
	if invocationUsecase != nil {
		lineAlertSender := linealertUC.NewSender(lineAlertRepo, invocationUsecase, extRepo, logger)
		// Safe Connections: every alert first asks customer-account whether the
		// line has a hold (same service client, scope platform:line-alert:contact).
		if alertHolds != nil {
			lineAlertSender.WithHoldCheck(alertHolds)
		} else {
			logger.Warn("line alerts are sent WITHOUT the Safe Connections hold check: customer-account is not configured")
		}
		// Email fallback (D08 A3.3) for an SMS alert that was not delivered.
		// Needs SMTP_HOST and SMTP_FROM_ADDRESS, the customer-account lookup
		// (scope platform:line-alert:contact) and the brand's email text.
		if mailCfg, ok := mailer.ConfigFromEnv(); ok && alertContacts != nil {
			lineAlertSender.WithEmailFallback(alertContacts, mailer.New(mailCfg, logger))
		} else {
			logger.Warn("line alert email fallback OFF: set SMTP_HOST and SMTP_FROM_ADDRESS and the customer-account settings; an undelivered SMS alert then opens an incident only")
		}
		go lineAlertSender.Start(reconciliationCtx, 5*time.Second)
	} else {
		logger.Warn("line alerts are queued but NOT sent: the provider gateway is off")
	}

	// ─── On-call alerts (closure item 32) ────────────────────────────────────
	// Tells the person on duty about an incident by text and email until
	// somebody takes it. Off for each tenant until it switches it on.
	onCallRepo := pgstore.NewOnCallRepository(pool)
	var staffTexts oncallUC.Texter
	if providerGateway != nil {
		staffTexts = oncallUC.NewCarrier(onCallRepo, providerGateway, invocationUsecase)
	} else {
		logger.Warn("on-call texts OFF: the provider gateway is off")
	}
	var staffMail oncallUC.Mailer
	if mailCfg, ok := mailer.ConfigFromEnv(); ok {
		staffMail = mailer.New(mailCfg, logger)
	} else {
		logger.Warn("on-call emails OFF: set SMTP_HOST and SMTP_FROM_ADDRESS")
	}
	if cfg.AppBaseURL == "" {
		logger.Warn("on-call messages have no link: set APP_BASE_URL")
	}
	var pulse oncallUC.Pulse
	if cfg.OnCallHeartbeatURL != "" {
		pulse = func(ctx context.Context) error { return oncallUC.Ping(ctx, outboundClient, cfg.OnCallHeartbeatURL) }
	} else {
		logger.Warn("no outside monitor: set ONCALL_HEARTBEAT_URL, or nobody is told when this server itself stops")
	}
	onCall := oncallUC.New(onCallRepo, staffTexts, staffMail)
	httpHandler.SetOnCall(onCall)
	go oncallUC.NewChecker(onCall, extRepo, cfg.AppBaseURL, pulse, logger).Start(reconciliationCtx, 10*time.Second)

	// ─── Webhook Dispatcher ───────────────────────────────────────────────────
	// Separate from the outbox relay on purpose: the relay publishes ZoikoNex's own
	// events to Kafka, this delivers them outward to tenant HTTP endpoints. A slow
	// tenant endpoint must never be able to stall internal event publication.
	dispatcherCtx, cancelDispatcher := context.WithCancel(context.Background())
	defer cancelDispatcher()
	if cfg.WebhooksEnabled() {
		dispatcher := webhookUC.NewDispatcher(
			subscriptionRepo, deliveryRepo, attemptRepo, dlqUsecase, sealer,
			egressGuard, webhookClient, logger,
			webhookUC.DispatcherConfig{
				PollInterval:   cfg.WebhookPollInterval,
				BatchSize:      cfg.WebhookBatchSize,
				Concurrency:    cfg.WebhookConcurrency,
				RequestTimeout: cfg.WebhookRequestTimeout,
				// §8.2 bulkheads. Delivery semantics (24h window, backoff curve,
				// breaker thresholds) are directive constants, deliberately not
				// configurable, so config cannot weaken a P0 control.
				PerEndpointConcurrency: cfg.WebhookPerEndpointConcurrency,
				PerTenantConcurrency:   cfg.WebhookPerTenantConcurrency,
				StaleInFlightAfter:     5 * time.Minute,
				RetentionSweepInterval: time.Hour,
			},
			newUUID,
		)
		go dispatcher.Start(dispatcherCtx)
	}

	// ─── Vault token renewal ──────────────────────────────────────────────────
	// The connector token has a finite TTL (768h under Vault's default max) and
	// is renewable, but nothing was renewing it — so the credential path had a
	// fuse on it. On expiry every Vault read and write starts answering 403,
	// which looks identical to a policy misconfiguration and would arrive with
	// no change on our side to point at.
	//
	// Shares the dispatcher's context so it stops on the same shutdown, and is
	// started only when Vault is configured: NewTokenRenewer returns nil
	// otherwise, so a deployment without Vault stays silent.
	if renewer := vaulttoken.NewTokenRenewer(cfg.VaultAddr, cfg.VaultToken, nil, logger); renewer != nil {
		go renewer.Run(dispatcherCtx)
		logger.Info("vault token renewal started")
	}

	// ─── Credential store monitoring (#220) ───────────────────────────────────
	if storeMonitor != nil {
		go storeMonitor.Run(dispatcherCtx, 5*time.Minute)
	}

	// ─── Net Listener ─────────────────────────────────────────────────────────
	lis, err := net.Listen("tcp", cfg.GRPCAddr)
	if err != nil {
		logger.Error("failed to open TCP listener",
			slog.String("addr", cfg.GRPCAddr),
			slog.String("error", err.Error()),
		)
		os.Exit(1)
	}

	// ─── Start + Graceful Shutdown ────────────────────────────────────────────
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)

	go func() {
		logger.Info(fmt.Sprintf("gRPC server listening on %s", cfg.GRPCAddr))
		if err := grpcServer.Serve(lis); err != nil {
			logger.Error("gRPC server terminated with error", slog.String("error", err.Error()))
		}
	}()

	go func() {
		if err := httpServer.Start(); err != nil && err != http.ErrServerClosed {
			logger.Error("REST HTTP Gateway terminated with error", slog.String("error", err.Error()))
		}
	}()

	sig := <-quit
	logger.Info("shutdown signal received", slog.String("signal", sig.String()))

	// Stop taking new deliveries before the HTTP server drains. Anything already
	// claimed is requeued by the dispatcher rather than attempted with a dying
	// context, and ReleaseStale recovers anything caught mid-flight.
	cancelDispatcher()
	cancelReconciliation()

	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.GracefulShutdownTimeout)
	defer cancel()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		logger.Error("REST HTTP Gateway shutdown error", slog.String("error", err.Error()))
	}
	logger.Info("REST HTTP Gateway stopped gracefully")

	grpcServer.GracefulStop()
	logger.Info("gRPC server stopped gracefully")
}

// newUUID mints identifiers for the aggregates created outside a request context
// (invocation records, DLQ rows raised by the dispatcher). Matches the v4 layout
// the delivery layer already uses.
// credentialReadiness picks the readiness checker matching the credential
// resolver: Vault when VAULT_ADDR is set, the development answer (which never
// passes) when only ALLOW_DEV_CREDENTIALS is, otherwise none.
func credentialReadiness(vaultAddr, vaultToken string, allowDev bool) domcred.ReadinessChecker {
	if vaultAddr != "" {
		if c := credstore.NewReadinessChecker(vaultAddr, vaultToken, nil); c != nil {
			return c
		}
		return nil
	}
	if allowDev {
		return devCredentialReadiness{}
	}
	return nil
}

// devCredentialReadiness answers for the environment-variable resolver.
type devCredentialReadiness struct{}

func (devCredentialReadiness) CheckReadiness(context.Context, string) domcred.StoreReadiness {
	return domcred.DevReadiness()
}

func newUUID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		// crypto/rand failing is not recoverable and must not silently degrade to a
		// predictable id — these end up as primary keys and DLQ handles.
		panic("crypto/rand unavailable: " + err.Error())
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// outboxRelayAdapter adapts the service's outbox repository to the platform outbox relay.
type outboxRelayAdapter struct {
	repo outbox.OutboxRepository
	pool *pgxpool.Pool
}

func (a *outboxRelayAdapter) GetPending(ctx context.Context, limit int) ([]outboxrelay.OutboxMessage, error) {
	msgs, err := a.repo.GetPending(ctx, limit)
	if err != nil {
		return nil, err
	}
	res := make([]outboxrelay.OutboxMessage, len(msgs))
	for i, m := range msgs {
		res[i] = outboxrelay.OutboxMessage{
			ID:            m.ID,
			AggregateType: m.AggregateType,
			AggregateID:   m.AggregateID,
			EventType:     m.EventType,
			PayloadJSON:   []byte(m.PayloadJSON),
		}
	}
	return res, nil
}

func (a *outboxRelayAdapter) MarkProcessed(ctx context.Context, id string) error {
	return a.repo.MarkProcessed(ctx, id)
}

// MarkFailed parks an event the relay could not publish.
//
// The reason was previously accepted and thrown away, which left a parked event
// with no record of why — diagnosable only from logs that have usually rotated
// by the time anyone looks. Migration 000012 added last_error, retry_count and
// failed_at, and also added 'FAILED' to the status check constraint, without
// which this UPDATE was rejected outright and the row stayed PENDING for the
// next poll to pick up again, forever.
func (a *outboxRelayAdapter) MarkFailed(ctx context.Context, id string, reason string) error {
	_, err := a.pool.Exec(ctx, `
		UPDATE integration.outbox
		   SET status      = 'FAILED',
		       last_error  = $2,
		       retry_count = retry_count + 1,
		       failed_at   = NOW()
		 WHERE id = $1::uuid`, id, reason)
	return err
}

// connectorRefs adapts the connector usecase to the narrow view the
// documentation-proposal usecase needs, so that package does not depend on the
// whole connector surface to read four fields.
type connectorRefs struct{ uc connectorUC.ConnectorUsecase }

func (c connectorRefs) GetConnector(ctx context.Context, id string) (*docproposalUC.ConnectorRef, error) {
	conn, err := c.uc.GetConnector(ctx, id)
	if err != nil || conn == nil {
		return nil, err
	}
	return &docproposalUC.ConnectorRef{
		ConnectorID:  conn.ConnectorID,
		TenantID:     conn.TenantID,
		ProviderName: conn.ProviderName,
		BaseURL:      conn.BaseURL,
	}, nil
}

// claudeAnalyser returns nil when no key is configured. A nil Analyser is a
// supported state, not a failure: the usecase reports ErrAnalyserDisabled and
// the routes answer 503 naming the variable to set.
func claudeAnalyser(apiKey string) docproposal.Analyser {
	a := claude.New(apiKey)
	if a == nil {
		return nil
	}
	return a
}
