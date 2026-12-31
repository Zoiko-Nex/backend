package main

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"zoikonex/customer-account/internal/repository/holders"
	"zoikonex/customer-account/internal/usecase/facts"
	lpUC "zoikonex/customer-account/internal/usecase/lineprotection"
	privacyUC "zoikonex/customer-account/internal/usecase/privacy"
	scUC "zoikonex/customer-account/internal/usecase/safeconnections"
	searchUC "zoikonex/customer-account/internal/usecase/search"
	ticketUC "zoikonex/customer-account/internal/usecase/ticket"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/joho/godotenv"
	googlegrpc "google.golang.org/grpc"

	"github.com/zoiko/zoikonex/packages/platform/eventfeed"
	"github.com/zoiko/zoikonex/packages/platform/mailer"
	"github.com/zoiko/zoikonex/packages/platform/piivault"
	"zoikonex/customer-account/internal/config"
	grpcDelivery "zoikonex/customer-account/internal/delivery/grpc"
	"zoikonex/customer-account/internal/delivery/grpc/pb"
	httpDelivery "zoikonex/customer-account/internal/delivery/http"
	kafkaDelivery "zoikonex/customer-account/internal/delivery/kafka"
	"zoikonex/customer-account/internal/domain/outbox"
	"zoikonex/customer-account/internal/repository/bills"
	"zoikonex/customer-account/internal/repository/brandterms"
	kycClient "zoikonex/customer-account/internal/repository/kyc"
	pgstore "zoikonex/customer-account/internal/repository/postgres"
	accountUC "zoikonex/customer-account/internal/usecase/account"
	consentUC "zoikonex/customer-account/internal/usecase/consent"
	contactUC "zoikonex/customer-account/internal/usecase/contact"
	customerUC "zoikonex/customer-account/internal/usecase/customer"
	messageUC "zoikonex/customer-account/internal/usecase/message"
	partyUC "zoikonex/customer-account/internal/usecase/party"

	"github.com/zoiko/zoikonex/packages/platform/evidenceclient"
	"github.com/zoiko/zoikonex/packages/platform/healthcheck"
	"github.com/zoiko/zoikonex/packages/platform/outboxrelay"
	"github.com/zoiko/zoikonex/packages/platform/serviceclient"
	"github.com/zoiko/zoikonex/packages/platform/telemetry"
	"time"
)

func main() {
	_ = godotenv.Load()

	// Initialize OpenTelemetry (ZN-ADR-012)
	otelCtx, otelCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer otelCancel()
	shutdownTelemetry, err := telemetry.InitTracer(otelCtx, "customer-account")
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

	logger := telemetry.SetupLogger("customer-account")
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

	partyRepo := pgstore.NewPartyRepository(pool)
	customerRepo := pgstore.NewCustomerRepository(pool)
	accountRepo := pgstore.NewAccountRepository(pool)
	outboxRepo := pgstore.NewOutboxRepository(pool)

	// Secondary aggregate repos — wired for future usecase expansion
	_ = pgstore.NewRelationshipRepository(pool)
	_ = pgstore.NewPreferenceRepository(pool)

	// ─── Use Cases ───────────────────────────────────────────────────────────
	// Activation is gated on an approved KYC case (audit B9). Without KYC_URL
	// the service still runs, but every activation is refused with 503.
	var customerOpts []customerUC.Option
	if strings.TrimSpace(cfg.KYCURL) != "" {
		customerOpts = append(customerOpts, customerUC.WithKYCReader(kycClient.NewClient(cfg.KYCURL)))
	} else {
		logger.Warn("KYC_URL not set: customer activation will be refused until it is configured")
	}
	// Line protection writes go to the Evidence Ledger (D08 A6). Not fatal when
	// unset, because the VM keeps its own compose copy (backend #116); every
	// port-out is then held and every SIM change and lock change refused.
	var lineEvidence evidenceclient.Client
	if addr := strings.TrimSpace(cfg.EvidenceLedgerGRPCAddr); addr != "" {
		c, conn, err := evidenceclient.Dial(addr)
		if err != nil {
			logger.Error("failed to set up evidence ledger client", slog.String("error", err.Error()))
			os.Exit(1)
		}
		defer conn.Close()
		lineEvidence = c
	} else {
		logger.Error("EVIDENCE_LEDGER_GRPC_ADDR not set: line protection writes are REFUSED (every port-out held, every SIM change refused); set it to evidence-ledger:50056")
	}
	// Personal details are in identity-tenancy's vault (ZN-ADR-013).
	var vault contactUC.Vault
	var details lpUC.DetailReader
	var finder searchUC.Vault
	var held searchUC.Holders
	var elsewhere contactUC.Elsewhere
	var lines contactUC.Lines
	var shipments contactUC.Shipments
	var terms consentUC.Terms
	messageDeps := messageUC.Deps{Repo: pgstore.NewMessageRepository(pool), Evidence: lineEvidence, Outbox: outboxRepo, Tx: txManager}
	if cfg.Vault.Complete() {
		c := piivault.New(cfg.Vault, nil)
		vault, details, finder, messageDeps.Vault = c, c, c, c
		waiting := func(url string, client *http.Client) *serviceclient.Client {
			account := cfg.Vault
			account.BaseURL = url
			return serviceclient.New(account, client)
		}
		at := func(url string) *serviceclient.Client { return waiting(url, nil) }
		others := holders.Client{Orders: at(cfg.OrderingURL), Billing: at(cfg.BillingURL), Payments: at(cfg.PaymentsURL), Fraud: at(cfg.FraudRiskURL),
			Carrier: waiting(cfg.OrderingURL, &http.Client{Timeout: 9 * time.Second})}
		messageDeps.Bills = bills.Client{Service: others.Billing}
		held, elsewhere, lines, shipments = others, others, others, others
		terms = brandterms.Client{Service: at(cfg.Vault.BaseURL)}
	} else {
		logger.Warn("personal data vault OFF: set IDENTITY_URL, IDENTITY_TOKEN_URL, PII_CLIENT_ID and PII_CLIENT_SECRET; until then contact details cannot be stored, no alert email is found, customers are found by account only and erasure is REFUSED")
	}
	var mail mailer.Mailer
	if mailCfg, ok := mailer.ConfigFromEnv(); ok {
		mail, messageDeps.Mail = mailer.New(mailCfg, logger), mailer.NewSender(mailCfg, logger)
	} else {
		logger.Warn("email OFF: set SMTP_HOST and SMTP_FROM_ADDRESS; until then no code and no customer message is sent")
	}
	messages := messageUC.New(messageDeps)
	partyUsecase := partyUC.NewPartyUsecase(partyRepo, outboxRepo, txManager, partyUC.WithVault(vault))
	contacts := contactUC.New(pgstore.NewContactRepository(pool), vault, lineEvidence, mail, outboxRepo, txManager)
	customerOpts = append(customerOpts, customerUC.WithDetailsEraser(contacts))
	customerUsecase := customerUC.NewCustomerUsecase(customerRepo, outboxRepo, txManager, customerOpts...)
	lineProtectionRepo := pgstore.NewLineProtectionRepository(pool)
	accountUsecase := accountUC.NewAccountUsecase(accountRepo, outboxRepo, txManager, customerRepo, partyRepo, lineProtectionRepo)
	lineProtectionUsecase := lpUC.New(lineProtectionRepo, accountRepo, outboxRepo, txManager, lineEvidence, details)

	// ─── HTTP REST Gateway ───────────────────────────────────────────────────
	jwtVerifier, err := httpDelivery.NewJWTVerifier(cfg.IdentityJWKSURL)
	if err != nil {
		logger.Error("failed to initialize JWT verifier", slog.String("error", err.Error()))
		os.Exit(1)
	}

	httpHandler := httpDelivery.NewHTTPHandler(logger, partyUsecase, customerUsecase, accountUsecase, lineProtectionUsecase)
	// Safe Connections cases (47 CFR Part 64 Subpart II). Writes need the
	// Evidence Ledger like line protection; submitted detail is disposed of
	// 90 days after receipt by the hourly sweep below.
	safeConnections := scUC.New(pgstore.NewSafeConnectionsRepository(pool), lineProtectionUsecase, txManager, lineEvidence)
	httpHandler.SetSafeConnections(safeConnections)
	httpHandler.SetContacts(contacts)
	httpHandler.SetMessages(messages)
	recorder := facts.Recorder{Evidence: lineEvidence, Outbox: outboxRepo, Now: time.Now}
	httpHandler.SetConsents(consentUC.New(pgstore.NewConsentRepository(pool), pgstore.NewContactRepository(pool), terms, recorder, txManager))
	identity := contactUC.NewIdentity(contacts, pgstore.NewRecordRepository(pool), elsewhere)
	identity.SetLines(lines)
	identity.SetShipments(shipments)
	httpHandler.SetIdentity(identity)
	tickets := ticketUC.New(ticketUC.Deps{Repo: pgstore.NewTicketRepository(pool), Checks: pgstore.NewRecordRepository(pool), Messages: messages,
		Elsewhere: elsewhere, Facts: recorder, Tx: txManager})
	httpHandler.SetTickets(tickets)
	httpHandler.SetPrivacy(privacyUC.New(privacyUC.Deps{Repo: pgstore.NewPrivacyRepository(pool), Customers: pgstore.NewContactRepository(pool),
		Checks: pgstore.NewRecordRepository(pool), Accounts: accountRepo, Consents: pgstore.NewConsentRepository(pool), Tickets: pgstore.NewTicketRepository(pool),
		Eraser: customerUsecase, Vault: vault, Elsewhere: elsewhere, Facts: recorder, Tx: txManager}))
	httpHandler.SetSearch(searchUC.New(pgstore.NewSearchRepository(pool), finder, held))

	// ─── Shared Health Check ──────────────────────────────────────────────────
	healthHandler := healthcheck.New("customer-account").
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

	httpServer := httpDelivery.NewHTTPServer(cfg, logger, httpHandler, jwtVerifier, healthHandler)

	// ─── gRPC Server ─────────────────────────────────────────────────────────
	interceptorChain := grpcDelivery.ChainUnaryInterceptors(
		grpcDelivery.RecoveryInterceptor(logger),
		grpcDelivery.LoggingInterceptor(logger),
		grpcDelivery.TenantInterceptor(),
	)

	grpcServer := googlegrpc.NewServer(
		googlegrpc.UnaryInterceptor(interceptorChain),
	)

	pb.RegisterPartyServiceServer(grpcServer, grpcDelivery.NewPartyServer(partyUsecase))
	pb.RegisterCustomerServiceServer(grpcServer, grpcDelivery.NewCustomerServer(customerUsecase))
	pb.RegisterAccountServiceServer(grpcServer, grpcDelivery.NewAccountServer(accountUsecase))

	// ─── Outbox Relay ─────────────────────────────────────────────────────────
	relayAdapter := &outboxRelayAdapter{repo: outboxRepo, pool: pool}
	relay := outboxrelay.New(relayAdapter, cfg.KafkaBrokers, nil, logger)
	relay.SetPollInterval(cfg.OutboxPollInterval)
	relay.SetBatchSize(cfg.OutboxBatchSize)

	outboxCtx, cancelOutbox := context.WithCancel(context.Background())
	defer cancelOutbox()
	go relay.Start(outboxCtx)
	if messages.Ready() {
		go messages.Start(outboxCtx, 15*time.Second, logger)
	}
	if len(cfg.KafkaBrokers) > 0 {
		go eventfeed.Run(outboxCtx, cfg.KafkaBrokers, kafkaDelivery.NumberChanges(lineProtectionUsecase), logger)
	}
	go tickets.Start(outboxCtx, time.Minute, logger)
	// 64.6401(d): submitted detail is disposed of within 90 days of receipt.
	go func() {
		t := time.NewTicker(time.Hour)
		defer t.Stop()
		for {
			n, err := safeConnections.DisposeDue(outboxCtx)
			if err != nil {
				logger.Error("safe connections disposal: some cases not disposed or not recorded", slog.Int("disposed", n), slog.String("error", err.Error()))
			}
			if n > 0 {
				logger.Info("safe connections case detail disposed", slog.Int("cases", n))
			}
			// 64.6402(a), (e): raised every hour until the case is closed.
			// Names the case only, never a number.
			atRisk, err := safeConnections.AtRisk(outboxCtx)
			if err != nil && outboxCtx.Err() == nil {
				logger.Error("safe connections deadline check failed; cases at risk may be unreported",
					slog.String("severity", "P1"), slog.String("alert", scUC.DeadlineAlert), slog.String("error", err.Error()))
			}
			for _, c := range atRisk {
				logger.Error("safe connections case close to or past its legal deadline",
					slog.String("severity", "P1"), slog.String("alert", scUC.DeadlineAlert), slog.String("tenant_id", c.TenantID),
					slog.String("case_id", c.CaseID), slog.Time("due_at", c.DueAt), slog.Bool("overdue", c.Overdue))
			}
			select {
			case <-outboxCtx.Done():
				return
			case <-t.C:
			}
		}
	}()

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
	logger.Info("customer-account service stopped gracefully")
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

func (a *outboxRelayAdapter) MarkFailed(ctx context.Context, id string, reason string) error {
	_, err := a.pool.Exec(ctx, `UPDATE customer.outbox SET status = 'FAILED' WHERE id = $1::uuid`, id)
	return err
}
