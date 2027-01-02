package main

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"syscall"
	custodyUC "zoikonex/order-management-provisioning/internal/usecase/custody"
	shipmentUC "zoikonex/order-management-provisioning/internal/usecase/shipment"
	simimportUC "zoikonex/order-management-provisioning/internal/usecase/simimport"
	stockcountUC "zoikonex/order-management-provisioning/internal/usecase/stockcount"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/joho/godotenv"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/worker"
	googlegrpc "google.golang.org/grpc"

	"zoikonex/order-management-provisioning/internal/billing"
	"zoikonex/order-management-provisioning/internal/brandselling"
	"zoikonex/order-management-provisioning/internal/catalogue"
	"zoikonex/order-management-provisioning/internal/config"
	"zoikonex/order-management-provisioning/internal/customeraccount"
	grpcDelivery "zoikonex/order-management-provisioning/internal/delivery/grpc"
	"zoikonex/order-management-provisioning/internal/delivery/grpc/pb"
	httpDelivery "zoikonex/order-management-provisioning/internal/delivery/http"
	"zoikonex/order-management-provisioning/internal/integration/catalogueclient"
	"zoikonex/order-management-provisioning/internal/integration/ieclient"
	"zoikonex/order-management-provisioning/internal/preflight"
	pgstore "zoikonex/order-management-provisioning/internal/repository/postgres"
	activationUC "zoikonex/order-management-provisioning/internal/usecase/activation"
	"zoikonex/order-management-provisioning/internal/usecase/fulfilmentgate"
	lineactionUC "zoikonex/order-management-provisioning/internal/usecase/lineaction"
	lineadoptionUC "zoikonex/order-management-provisioning/internal/usecase/lineadoption"
	lineallocationUC "zoikonex/order-management-provisioning/internal/usecase/lineallocation"
	lineusageUC "zoikonex/order-management-provisioning/internal/usecase/lineusage"
	manualtaskuc "zoikonex/order-management-provisioning/internal/usecase/manualtask"
	orderUC "zoikonex/order-management-provisioning/internal/usecase/order"
	provUC "zoikonex/order-management-provisioning/internal/usecase/provisioning"
	"zoikonex/order-management-provisioning/internal/workflow"

	"github.com/zoiko/zoikonex/packages/platform/evidenceclient"
	"github.com/zoiko/zoikonex/packages/platform/healthcheck"
	"github.com/zoiko/zoikonex/packages/platform/idempotency"
	"github.com/zoiko/zoikonex/packages/platform/outboxrelay"
	"github.com/zoiko/zoikonex/packages/platform/telemetry"
	"time"
)

func main() {
	// `server preflight` is the retail-activation deployment gate (issue
	// #230). It runs before anything else: no telemetry, no database, no
	// listeners.
	if len(os.Args) > 1 && os.Args[1] == "preflight" {
		os.Exit(runPreflight())
	}
	_ = godotenv.Load()

	// Initialize OpenTelemetry (ZN-ADR-012)
	otelCtx, otelCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer otelCancel()
	shutdownTelemetry, err := telemetry.InitTracer(otelCtx, "order-management-provisioning")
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

	logger := telemetry.SetupLogger("order-management-provisioning")
	slog.SetDefault(logger)

	cfg := config.Load()
	if err := cfg.Validate(); err != nil {
		logger.Error("invalid configuration", slog.String("error", err.Error()))
		os.Exit(1)
	}
	logger.Info("configuration loaded",
		slog.String("grpc_addr", cfg.GRPCAddr),
		slog.String("http_addr", cfg.HTTPAddr),
	)

	// ─── PostgreSQL ──────────────────────────────────────────────────────────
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

	// ─── Repositories ────────────────────────────────────────────────────────
	txManager := pgstore.NewTxManager(pool)

	orderRepo := pgstore.NewOrderRepository(pool)
	itemRepo := pgstore.NewOrderItemRepository(pool)
	provRepo := pgstore.NewProvisioningRepository(pool)
	simRepo := pgstore.NewSIMRepository(pool)
	outboxRepo := pgstore.NewOutboxRepository(pool)
	manualTaskRepo := pgstore.NewManualTaskRepository(pool)

	// ─── Evidence Ledger (manual fulfilment completion, issue #68) ───────────
	// Without a ledger, manual completion is refused rather than recorded
	// without evidence. The NoOp client is a local-development opt-in only.
	var evClient evidenceclient.Client
	switch {
	case cfg.EvidenceLedgerGRPCAddr != "":
		c, conn, err := evidenceclient.Dial(cfg.EvidenceLedgerGRPCAddr)
		if err != nil {
			logger.Error("failed to set up evidence ledger client", slog.String("error", err.Error()))
			os.Exit(1)
		}
		defer conn.Close()
		evClient = c
		logger.Info("evidence ledger client initialised", slog.String("addr", cfg.EvidenceLedgerGRPCAddr))
	case cfg.AllowNoopEvidence:
		evClient = &evidenceclient.NoOpClient{}
		logger.Warn("EVIDENCE_LEDGER_GRPC_ADDR not set and ORDERING_ALLOW_NOOP_EVIDENCE=true: manual completions record NO evidence (dev only)")
	default:
		logger.Warn("EVIDENCE_LEDGER_GRPC_ADDR not set: manual fulfilment completion will be refused until it is configured")
	}

	// ─── Use Cases ───────────────────────────────────────────────────────────
	ownershipClient := customeraccount.NewHTTPClient(cfg.CustomerAccountURL, nil)
	manualStore := manualtaskuc.Store{Tasks: manualTaskRepo, Outbox: outboxRepo}
	orderUsecase := orderUC.NewOrderUsecaseWithManualTasks(manualStore, orderRepo, itemRepo, outboxRepo, txManager, ownershipClient)
	provUsecase := provUC.NewProvisioningUsecaseWithManualFulfilment(manualStore, provRepo, simRepo, outboxRepo, txManager, orderRepo)
	// Product-level fulfilment routing (issue #70). Brands enrolled in
	// ordering.fulfilment_routing_enrolments get their route from
	// ordering.product_fulfilment_routes; other brands are unchanged. No API
	// fulfilment client exists yet (the BT canonical gateway is in-process in
	// integration-ecosystem with no supported northbound contract), so API
	// routed products of enrolled brands are refused at START rather than
	// marked provisioned.
	provUsecase = provUC.WithProductRouting(provUsecase, provUC.ProductRouting{
		Policies: pgstore.NewFulfilmentRouteRepository(pool),
		Items:    itemRepo,
		API:      nil,
	})
	logger.Warn("product fulfilment routing: no API fulfilment client configured; API-routed products of enrolled brands cannot be started")
	// Order activation check for brands enrolled in product routing (issue
	// #70): the generic order ACTIVATE and manual task completion both refuse
	// to activate an order until every product is fulfilled.
	fulfilmentGate := &fulfilmentgate.Gate{
		Policies: pgstore.NewFulfilmentRouteRepository(pool),
		Items:    itemRepo,
		Records:  pgstore.NewProvisioningOrderLister(pool),
		Tasks:    manualTaskRepo,
	}
	orderUsecase = orderUC.WithFulfilmentGate(orderUsecase, fulfilmentGate)
	// Catalogue sellability (issue #226): an order item or provisioning record
	// for a product is created only when the catalogue answers that the
	// product is sellable. Fails closed: an unreachable catalogue refuses.
	sellabilityClient := catalogue.NewHTTPClient(cfg.CatalogueURL, nil)
	orderUsecase = orderUC.WithSellability(orderUsecase, sellabilityClient)
	provUsecase = provUC.WithSellability(provUsecase, sellabilityClient)
	// A brand can stop its new sales until its setup is complete (closure item 40).
	brandSelling, err := brandselling.New(cfg.IdentityJWKSURL)
	if err != nil {
		logger.Error("the check that a brand may sell cannot be set up", slog.String("error", err.Error()))
		os.Exit(1)
	}
	orderUsecase = orderUC.WithSellingCheck(orderUsecase, brandSelling)
	manualUsecase := manualtaskuc.New(manualtaskuc.Deps{
		Tasks: manualTaskRepo, Orders: orderRepo, Provisioning: provRepo,
		Outbox: outboxRepo, Tx: txManager, Evidence: evClient,
		Gate: fulfilmentGate,
	})

	// ─── HTTP REST Gateway ───────────────────────────────────────────────────
	jwtVerifier, err := httpDelivery.NewJWTVerifier(cfg.IdentityJWKSURL)
	if err != nil {
		logger.Error("failed to initialize JWT verifier", slog.String("error", err.Error()))
		os.Exit(1)
	}

	// ─── Retail order activation (approved 2026-12-18) ───────────────────────
	// The saga owns the provider call (Integration Ecosystem canonical SIM
	// activation, as each brand's own machine identity) and its confirmation
	// on provider evidence. Without the gateway configuration it refuses every
	// submission before creating anything.
	var creds []ieclient.Credential
	if cfg.ProviderCredentialsFile != "" {
		c, err := ieclient.LoadCredentials(cfg.ProviderCredentialsFile)
		if err != nil {
			logger.Error("invalid provider gateway credentials", slog.String("error", err.Error()))
			os.Exit(1)
		}
		creds = c
	}
	if cfg.IntegrationEcosystemURL == "" || cfg.IdentityTokenURL == "" || len(creds) == 0 {
		logger.Warn("retail order activation: the provider gateway is not configured (ORDERING_INTEGRATION_ECOSYSTEM_URL, ORDERING_IDENTITY_TOKEN_URL, ORDERING_PROVIDER_CREDENTIALS_FILE); submissions are refused")
	}
	// Issue #230: each brand's own catalogue credential reads the product's
	// verified carrier codes before an activation is accepted. It is a separate
	// identity from the gateway's; the same client may not serve both. Without
	// it every submission is refused (503) and accepted activations continue.
	var catalogueCreds []catalogueclient.Credential
	if cfg.CatalogueCredentialsFile != "" {
		c, err := catalogueclient.LoadCredentials(cfg.CatalogueCredentialsFile)
		if err != nil {
			logger.Error("invalid catalogue credentials", slog.String("error", err.Error()))
			os.Exit(1)
		}
		gatewayClients := map[string]bool{}
		for _, g := range creds {
			gatewayClients[g.ClientID] = true
		}
		for _, k := range c {
			if gatewayClients[k.ClientID] {
				logger.Error("a catalogue credential reuses a provider gateway client; each must be its own least-privilege identity")
				os.Exit(1)
			}
		}
		catalogueCreds = c
	}
	if cfg.CatalogueURL == "" || cfg.IdentityTokenURL == "" || len(catalogueCreds) == 0 {
		logger.Warn("retail order activation: carrier-code verification is not configured (CATALOGUE_URL, ORDERING_IDENTITY_TOKEN_URL, ORDERING_CATALOGUE_CREDENTIALS_FILE); new submissions are refused")
	}
	recorder, ok := provUC.AsAPIFulfilmentRecorder(provUsecase)
	if !ok {
		logger.Error("provisioning usecase cannot record API fulfilment")
		os.Exit(1)
	}
	activationRepo := pgstore.NewActivationRepository(pool)
	gateway := ieclient.New(cfg.IntegrationEcosystemURL, cfg.IdentityTokenURL, creds, nil)
	activationUsecase := activationUC.New(activationUC.Deps{
		Repo: activationRepo, Orders: orderUsecase, Provisioning: provUsecase,
		Recorder: recorder, Routes: pgstore.NewFulfilmentRouteRepository(pool), Outbox: outboxRepo, Tx: txManager,
		Gateway: gateway,
		Carrier: catalogueclient.New(cfg.CatalogueURL, cfg.IdentityTokenURL, catalogueCreds, nil),
		Logger:  logger,
	})
	// Changes to lines in service, asked for on the customer page (item 15).
	lineAllocations := pgstore.NewLineAllocationRepository(pool)
	lineActions := lineactionUC.New(lineactionUC.Deps{
		Repo: pgstore.NewLineActionRepository(pool), Allocations: lineAllocations, SIMs: simRepo, Provisioning: provRepo, Stock: activationRepo,
		Plans: activationUsecase, Gateway: gateway, Evidence: evClient, Outbox: outboxRepo, Tx: txManager, Logger: logger,
	})

	// What the carrier counted on each line, once a day, for the usage reports.
	lineUsage := &lineusageUC.Usecase{Repo: pgstore.NewLineUsageRepository(pool), Gateway: gateway, Outbox: outboxRepo, Logger: logger, Now: time.Now}

	// SIM import batches (#192): staged with every row's outcome, published
	// through the SIM import above only on approval.
	simImportUsecase := simimportUC.New(simimportUC.Deps{
		Repo: pgstore.NewSIMImportRepository(pool), Publisher: activationUsecase, Ownership: activationRepo,
		Outbox: outboxRepo, Tx: txManager,
	})

	// Lines live at the carrier before ZoikoNex (#193): read and recorded.
	lineAdoption := lineadoptionUC.New(lineadoptionUC.Deps{Repo: pgstore.NewLineAdoptionRepository(pool), Carrier: gateway,
		Accounts: ownershipClient, Billing: billing.New(cfg.BillingURL), Evidence: evClient, Outbox: outboxRepo, Tx: txManager})

	httpHandler := httpDelivery.NewHTTPHandler(orderUsecase, provUsecase).WithManualTasks(manualUsecase).
		WithActivations(activationUsecase).WithLineActions(lineActions).WithSIMImports(simImportUsecase).WithLineAdoption(lineAdoption).
		WithLineAllocations(lineallocationUC.New(lineallocationUC.Deps{Repo: lineAllocations, Evidence: evClient, Outbox: outboxRepo, Tx: txManager})).
		WithShipments(shipmentUC.New(shipmentUC.Deps{Repo: pgstore.NewShipmentRepository(pool), Custody: pgstore.NewCustodyRepository(pool),
			Evidence: evClient, Outbox: outboxRepo, Tx: txManager})).
		WithCustody(custodyUC.New(pgstore.NewCustodyRepository(pool), outboxRepo, txManager)).
		// Physical stock counts (#192): reconciled in one REPEATABLE READ
		// snapshot; SIMs are only read.
		WithStockCounts(stockcountUC.New(stockcountUC.Deps{Repo: pgstore.NewStockCountRepository(pool),
			Outbox: outboxRepo, Tx: pgstore.NewRepeatableReadTxManager(pool)}))

	// ─── Idempotency store (P1-4) ─────────────────────────────────────────────
	idemStore := pgstore.NewIdempotencyStore(pool)

	// ─── Shared Health Check ──────────────────────────────────────────────────
	healthHandler := healthcheck.New("order-management-provisioning").
		AddCheck("postgres", healthcheck.Hard, func(ctx context.Context) error {
			return pool.Ping(ctx)
		})
	// Retail activation readiness (issue #230), from configuration only.
	// Soft: a missing setting reports the service "degraded" and never stops
	// it. The deployment's preflight (G1/G2) is the hard gate.
	healthHandler.AddCheck("retail_activation", healthcheck.Soft, func(context.Context) error {
		return preflight.ActivationConfigured(cfg.IntegrationEcosystemURL, cfg.IdentityTokenURL, cfg.CatalogueURL,
			len(creds), len(catalogueCreds))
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

	httpServer := httpDelivery.NewHTTPServer(cfg, logger, httpHandler, jwtVerifier, healthHandler, idemStore)

	// ─── gRPC Server ─────────────────────────────────────────────────────────
	interceptorChain := grpcDelivery.ChainUnaryInterceptors(
		grpcDelivery.RecoveryInterceptor(logger),
		grpcDelivery.LoggingInterceptor(logger),
		// The tenant comes from the same identity-tenancy JWT verification and
		// order:read / order:write rule as the HTTP chain, never from bare
		// x-tenant-id metadata. A call without a valid bearer token is refused.
		grpcDelivery.TenantInterceptor(
			func(ctx context.Context, token, headerTenant, headerBrand string) (string, string, error) {
				return httpDelivery.AuthenticateBearer(jwtVerifier, token, grpcDelivery.OrderAction(ctx), headerTenant, headerBrand)
			},
			func(_ context.Context, token string) (string, error) {
				claims, err := jwtVerifier.VerifyToken(token)
				if err != nil {
					return "", err
				}
				return claims.TenantID, nil
			},
		),
		// The verified subject becomes the recorded actor (updated_by), as on HTTP.
		grpcDelivery.ActorInterceptor(func(_ context.Context, token string) (string, error) {
			claims, err := jwtVerifier.VerifyToken(token)
			if err != nil {
				return "", err
			}
			return claims.Sub, nil
		}),
	)

	grpcServer := googlegrpc.NewServer(
		googlegrpc.UnaryInterceptor(interceptorChain),
	)

	pb.RegisterOrderServiceServer(grpcServer, grpcDelivery.NewOrderGRPCServer(orderUsecase, logger))
	pb.RegisterProvisioningServiceServer(grpcServer, grpcDelivery.NewProvisioningGRPCServer(provUsecase, logger))
	pb.RegisterSIMServiceServer(grpcServer, grpcDelivery.NewSIMGRPCServer(provUsecase, logger))

	// ─── Temporal Worker (Order Saga) ────────────────────────────────────────
	// The saga is hosted only once workflow.Ready() reports its activities do
	// their work (issue #113). Until then nothing is registered, so no workflow
	// can report an order fulfilled that was not. Orders are driven by the
	// lifecycle API, the manual fulfilment queue and the retail activation saga.
	// Temporal is optional in dev: if the server is unreachable we log a warning
	// and continue serving HTTP/gRPC without the saga worker.
	if err := workflow.Ready(); err != nil {
		logger.Warn("order fulfilment saga not hosted: its activities are not implemented",
			slog.String("reason", err.Error()),
		)
	} else if temporalClient, err := client.Dial(client.Options{HostPort: cfg.TemporalHostPort}); err != nil {
		logger.Warn("temporal unavailable, order saga worker disabled",
			slog.String("hostport", cfg.TemporalHostPort),
			slog.String("error", err.Error()),
		)
	} else {
		defer temporalClient.Close()

		saga := worker.New(temporalClient, cfg.TemporalTaskQueue, worker.Options{})
		saga.RegisterWorkflow(workflow.OrderFulfilmentSaga)
		saga.RegisterActivity(&workflow.Activities{})

		if err := saga.Start(); err != nil {
			logger.Error("failed to start temporal worker", slog.String("error", err.Error()))
		} else {
			logger.Info("temporal worker started",
				slog.String("hostport", cfg.TemporalHostPort),
				slog.String("task_queue", cfg.TemporalTaskQueue),
			)
			defer saga.Stop()
		}
	}

	// ─── Outbox Relay ─────────────────────────────────────────────────────────
	// The relay claims rows in a transaction (FOR UPDATE SKIP LOCKED, then
	// PUBLISHING), so replicas never publish the same row concurrently; a failed
	// publish is retried with backoff, and a claim left by a stopped process is
	// taken again after the lease (at-least-once; consumers dedupe on event_id).
	relayAdapter := &outboxRelayAdapter{store: pgstore.NewOutboxRelayStore(pool, 0, 0)}
	relay := outboxrelay.New(relayAdapter, cfg.KafkaBrokers, nil, logger)
	relay.SetPollInterval(cfg.OutboxPollInterval)
	relay.SetBatchSize(cfg.OutboxBatchSize)

	outboxCtx, cancelOutbox := context.WithCancel(context.Background())
	defer cancelOutbox()
	go relay.Start(outboxCtx)

	// Prune completed idempotency keys older than the retention window so the
	// table does not grow unbounded (the retry window is far shorter than 72h).
	idemSweeper := idempotency.NewSweeper(idemStore, 72*time.Hour, time.Hour, logger)
	go idemSweeper.Run(outboxCtx)

	// Activation confirmation worker: resumes every unresolved activation from
	// its record — sends what never reached the provider, reads the status of
	// what did, and applies the outcome only on provider evidence. Safe on
	// every replica (claims are SKIP LOCKED with a lease).
	go func() {
		ticker := time.NewTicker(cfg.ActivationWorkerInterval)
		defer ticker.Stop()
		for {
			select {
			case <-outboxCtx.Done():
				return
			case <-ticker.C:
				if _, err := activationUsecase.ProcessDue(outboxCtx, 50); err != nil {
					logger.Error("activation worker tick failed", slog.String("error", err.Error()))
				}
			}
		}
	}()

	go lineActions.Run(outboxCtx, cfg.ActivationWorkerInterval)
	go lineUsage.Start(outboxCtx, time.Hour)

	// ─── Net Listener ────────────────────────────────────────────────────────
	lis, err := net.Listen("tcp", cfg.GRPCAddr)
	if err != nil {
		logger.Error("failed to open TCP listener", slog.String("addr", cfg.GRPCAddr), slog.String("error", err.Error()))
		os.Exit(1)
	}

	// ─── Start + Graceful Shutdown ────────────────────────────────────────────
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)

	go func() {
		logger.Info(fmt.Sprintf("gRPC server listening on %s", cfg.GRPCAddr))
		if err := grpcServer.Serve(lis); err != nil {
			logger.Error("gRPC server terminated", slog.String("error", err.Error()))
		}
	}()

	go func() {
		if err := httpServer.Start(); err != nil {
			logger.Error("HTTP server terminated", slog.String("error", err.Error()))
		}
	}()

	sig := <-quit
	logger.Info("shutdown signal received", slog.String("signal", sig.String()))

	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.GracefulShutdownTimeout)
	defer cancel()

	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		logger.Error("HTTP server shutdown error", slog.String("error", err.Error()))
	}
	grpcServer.GracefulStop()
	logger.Info("order-management-provisioning service stopped gracefully")
}

// outboxRelayAdapter adapts the service's outbox relay store to the platform outbox relay.
type outboxRelayAdapter struct {
	store *pgstore.OutboxRelayStore
}

// GetPending claims the next batch: rows returned here are PUBLISHING and no
// other relay receives them until this one records an outcome or its lease ends.
func (a *outboxRelayAdapter) GetPending(ctx context.Context, limit int) ([]outboxrelay.OutboxMessage, error) {
	msgs, err := a.store.ClaimPending(ctx, limit)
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
	return a.store.MarkProcessed(ctx, id)
}

func (a *outboxRelayAdapter) MarkFailed(ctx context.Context, id string, reason string) error {
	return a.store.MarkFailed(ctx, id, reason)
}
