package http

import (
	"context"
	_ "embed"
	"fmt"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/zoiko/zoikonex/packages/platform/contextkeys"
	"github.com/zoiko/zoikonex/packages/platform/idempotency"
	"github.com/zoiko/zoikonex/packages/platform/stepup"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/config"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/billing"
	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
)

//go:embed openapi.yaml
var openapiYAML []byte

//go:embed swagger.html
var swaggerHTML []byte

type HTTPServer struct {
	server *http.Server
	logger *slog.Logger
}

// NewHTTPServer builds the REST gateway. All /v1 routes are protected: the JWT is
// verified against identity-tenancy's JWKS and the tenant is taken from its claims
// (architecture rule — never from the X-Tenant-ID header or request body).
func NewHTTPServer(cfg config.Config, logger *slog.Logger, handler *HTTPHandler, monthly *RecurringHandler, verifier *JWTVerifier, health http.Handler, idemStore idempotency.Store) *HTTPServer {
	mux := http.NewServeMux()

	recovery := RecoveryMiddleware(logger)
	logging := LoggingMiddleware(logger)

	standardChain := func(h http.Handler) http.Handler {
		return CorrelationIDMiddleware(recovery(logging(GzipMiddleware(h))))
	}

	// authed = standard + JWT auth + scope gate + tenant assertion. Tenant context
	// is populated by AuthMiddleware from the verified JWT claims.
	authed := func(h http.Handler) http.Handler {
		auth := AuthMiddleware(verifier)
		scope := RequireDomain("billing")
		return standardChain(auth(scope(RequireTenantID(h))))
	}

	// idempotent = authed + P1-4 idempotency enforcement. Applied only to
	// financial mutations: a client-supplied Idempotency-Key is required, and a
	// retried request returns the cached response instead of a duplicate record.
	idemMW := idempotency.Middleware(idemStore, nil, writeErrorReq)
	idempotent := func(h http.HandlerFunc) http.Handler {
		return authed(idemMW(h))
	}

	// acting = authed, but a super admin may name the tenant they act for. Only
	// for routes that ask no other service with the caller's token.
	acting := func(h http.Handler) http.Handler {
		return standardChain(AuthMiddleware(verifier)(ActForTenant(logger)(RequireDomain("billing")(RequireTenantID(h)))))
	}
	// records = acting, for reads that show customers' own bills.
	seesRecords := customerRecords(logger)
	records := func(h http.Handler) http.Handler { return acting(seesRecords(h)) }
	actingOnce := func(h http.HandlerFunc) http.Handler { return acting(idemMW(h)) }

	// ─── Docs (public) ──────────────────────────────────────────────────────────
	mux.Handle("GET /swagger/openapi.yaml", standardChain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-yaml")
		_, _ = w.Write(openapiYAML)
	})))
	mux.Handle("GET /swagger", standardChain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write(swaggerHTML)
	})))

	// ─── Health (public) ──────────────────────────────────────────────────────
	mux.Handle("GET /health", health)

	// ─── Invoices ───────────────────────────────────────────────────────────────
	// Financial mutations require an Idempotency-Key (P1-4); reads do not.
	mux.Handle("POST /v1/invoices", idempotent(handler.CreateInvoice))
	mux.Handle("GET /v1/invoices", records(http.HandlerFunc(handler.ListInvoices)))
	mux.Handle("GET /v1/invoices/{id}", records(http.HandlerFunc(handler.GetInvoice)))
	mux.Handle("POST /v1/invoices/{id}/line-items", idempotent(handler.AddLineItem))
	// Maker-checker: one identity submits, a different identity issues.
	mux.Handle("POST /v1/invoices/{id}/submit", idempotent(handler.SubmitInvoice))
	mux.Handle("POST /v1/invoices/{id}/issue", idempotent(handler.IssueInvoice))
	mux.Handle("POST /v1/invoices/{id}/cancel", idempotent(handler.CancelInvoice))

	// ─── Credit / debit notes ─────────────────────────────────────────────────
	mux.Handle("POST /v1/invoices/{id}/credit-notes", idempotent(handler.CreateCreditNote))
	mux.Handle("GET /v1/invoices/{id}/credit-notes/{note_id}/pdf", records(monthly.NotePDF(billing.Credit)))
	mux.Handle("GET /v1/invoices/{id}/debit-notes/{note_id}/pdf", records(monthly.NotePDF(billing.Debit)))
	mux.Handle("GET /v1/invoices/{id}/credit-notes", records(http.HandlerFunc(handler.ListCreditNotes)))
	mux.Handle("POST /v1/invoices/{id}/debit-notes", idempotent(handler.CreateDebitNote))
	mux.Handle("GET /v1/invoices/{id}/debit-notes", records(http.HandlerFunc(handler.ListDebitNotes)))

	// ─── Bill cycles ────────────────────────────────────────────────────────────
	mux.Handle("POST /v1/bill-cycles", idempotent(handler.OpenBillCycle))
	mux.Handle("GET /v1/bill-cycles", authed(http.HandlerFunc(handler.ListBillCycles)))
	mux.Handle("GET /v1/bill-cycles/{id}", authed(http.HandlerFunc(handler.GetBillCycle)))
	mux.Handle("POST /v1/bill-cycles/{id}/close", idempotent(handler.CloseBillCycle))

	// ─── Monthly billing (backend #227, #224) ─────────────────────────────────
	mux.Handle("GET /v1/signup-quotes", authed(http.HandlerFunc(monthly.SignupQuote)))
	mux.Handle("POST /v1/subscriptions", idempotent(monthly.StartPlan))
	mux.Handle("GET /v1/subscriptions", records(http.HandlerFunc(monthly.ListPlans)))
	mux.Handle("GET /v1/subscriptions/{id}", records(http.HandlerFunc(monthly.GetPlan)))
	mux.Handle("POST /v1/subscriptions/{id}/change-plan", idempotent(monthly.ChangePlan))
	for _, to := range []string{"suspend", "resume", "cancel"} {
		mux.Handle("POST /v1/subscriptions/{id}/"+to, actingOnce(monthly.PlanStatus(to)))
	}
	mux.Handle("POST /v1/subscriptions/{id}/hold", actingOnce(monthly.HoldBilling))
	mux.Handle("POST /v1/subscriptions/{id}/end-hold", actingOnce(monthly.ReleaseBilling))
	mux.Handle("GET /v1/trial-bills", records(http.HandlerFunc(monthly.TrialBills)))
	mux.Handle("POST /v1/subscriptions/{id}/promotions", actingOnce(monthly.Enrol))
	mux.Handle("POST /v1/promotions", actingOnce(monthly.CreatePromotion))
	mux.Handle("GET /v1/promotions", acting(http.HandlerFunc(monthly.ListPromotions)))
	mux.Handle("POST /v1/promotions/{id}/approve", actingOnce(monthly.ApprovePromotion))
	mux.Handle("POST /v1/promotions/{id}/close", actingOnce(monthly.ClosePromotion))
	mux.Handle("GET /v1/billing-settings", acting(http.HandlerFunc(monthly.GetSettings)))
	mux.Handle("POST /v1/billing-settings", actingOnce(monthly.SaveSettings))
	mux.Handle("GET /v1/bill-runs", acting(http.HandlerFunc(monthly.ListRuns)))
	mux.Handle("POST /v1/bill-runs", actingOnce(monthly.RequestRun))
	mux.Handle("GET /v1/bill-runs/{id}", records(http.HandlerFunc(monthly.GetRun)))
	mux.Handle("POST /v1/bill-runs/{id}/approve", actingOnce(monthly.ApproveRun))
	confirmed := requireStepUp(verifier, stepup.WriteOff)
	mux.Handle("POST /v1/invoices/{id}/write-offs", actingOnce(confirmed(monthly.WriteOff)))
	mux.Handle("GET /v1/invoices/{id}/balance", records(http.HandlerFunc(monthly.BillBalance)))
	mux.Handle("GET /v1/write-offs", records(http.HandlerFunc(monthly.ListWriteOffs)))
	mux.Handle("POST /v1/write-offs/{id}/approve", actingOnce(confirmed(monthly.DecideWriteOff(true))))
	mux.Handle("POST /v1/write-offs/{id}/correct", actingOnce(confirmed(monthly.CorrectWriteOff)))
	mux.Handle("POST /v1/write-offs/{id}/reject", actingOnce(monthly.DecideWriteOff(false)))
	mux.Handle("GET /v1/write-off-settings", acting(http.HandlerFunc(monthly.GetWriteOffSettings)))
	mux.Handle("POST /v1/write-off-settings", acting(RequireScope(actionWriteOffPolicy)(idemMW(http.HandlerFunc(monthly.SaveWriteOffSettings)))))

	mux.Handle("GET /v1/fee-rules", acting(http.HandlerFunc(monthly.ListFeeRules)))
	mux.Handle("POST /v1/fee-rules", acting(RequireScope(actionFeeRule)(idemMW(http.HandlerFunc(monthly.DraftFeeRule)))))
	for path, to := range map[string]string{"submit": dom.FeeReview, "publish": dom.FeePublished, "suspend": dom.FeeSuspended, "retire": dom.FeeRetired} {
		mux.Handle("POST /v1/fee-rules/{id}/"+path, acting(RequireScope(actionFeeRule)(idemMW(monthly.MoveFeeRule(to)))))
	}
	mux.Handle("GET /v1/fee-quotes", acting(http.HandlerFunc(monthly.FeeQuotes)))
	mux.Handle("GET /v1/fees", records(http.HandlerFunc(monthly.ListFees)))
	mux.Handle("POST /v1/fees/{id}/waive", actingOnce(monthly.WaiveFee()))
	mux.Handle("POST /v1/fee-events", standardChain(AuthMiddleware(verifier)(RequirePlatformService(ScopeFeeEvent)(http.HandlerFunc(monthly.FeeEvent)))))

	mux.Handle("GET /v1/payment-reversals", records(http.HandlerFunc(monthly.ListReversals)))
	mux.Handle("POST /v1/payment-reversals/{id}/decide", actingOnce(monthly.DecideReversal))

	mux.Handle("GET /v1/billing-figures", acting(http.HandlerFunc(monthly.Figures)))
	mux.Handle("GET /v1/billing-month", standardChain(AuthMiddleware(verifier)(RequirePlatformService(ScopeFigures)(http.HandlerFunc(monthly.Figures)))))
	mux.Handle("GET /v1/bill-details", acting(http.HandlerFunc(monthly.ListBillDetails)))
	mux.Handle("POST /v1/bill-details", acting(RequireScope(actionBillDetails)(idemMW(http.HandlerFunc(monthly.PublishBillDetails)))))
	mux.Handle("GET /v1/invoices/{id}/pdf", records(http.HandlerFunc(monthly.BillPDF)))
	mux.Handle("POST /v1/holder-lookups", standardChain(AuthMiddleware(verifier)(RequirePlatformService(ScopeBillHolder)(http.HandlerFunc(monthly.BillHolder)))))
	mux.Handle("GET /v1/customer-records/{id}", standardChain(AuthMiddleware(verifier)(RequirePlatformService(ScopeCustomerRecord)(http.HandlerFunc(monthly.CustomerRecord)))))
	mux.Handle("POST /v1/line-plans", standardChain(AuthMiddleware(verifier)(RequirePlatformService(ScopeLinePlan)(http.HandlerFunc(monthly.LinePlan)))))
	mux.Handle("GET /v1/issued-bills/{id}/pdf", standardChain(AuthMiddleware(verifier)(RequirePlatformService(ScopeIssuedBill)(http.HandlerFunc(monthly.IssuedBillPDF)))))
	mux.Handle("GET /v1/issued-bills/{id}/credit-notes/{note_id}/pdf", standardChain(AuthMiddleware(verifier)(RequirePlatformService(ScopeIssuedBill)(http.HandlerFunc(monthly.IssuedCreditNotePDF)))))
	mux.Handle("POST /v1/invoices/{id}/email", actingOnce(monthly.EmailBill))

	mux.Handle("GET /v1/refund-policies", acting(http.HandlerFunc(monthly.ListRefundPolicies)))
	mux.Handle("POST /v1/refund-policies", acting(RequireScope(actionRefundPolicy)(idemMW(http.HandlerFunc(monthly.PublishRefundPolicy)))))
	mux.Handle("POST /v1/refund-policies/{id}/withdraw", acting(RequireScope(actionRefundPolicy)(idemMW(http.HandlerFunc(monthly.WithdrawRefundPolicy)))))
	mux.Handle("GET /v1/invoices/{id}/refund-quote", records(http.HandlerFunc(monthly.QuoteRefund)))
	mux.Handle("POST /v1/invoices/{id}/refunds", actingOnce(monthly.RequestRefund))
	mux.Handle("GET /v1/bill-refunds", records(http.HandlerFunc(monthly.ListRefunds)))
	mux.Handle("POST /v1/bill-refunds/{id}/approve", actingOnce(monthly.DecideRefund(true)))
	mux.Handle("POST /v1/bill-refunds/{id}/reject", actingOnce(monthly.DecideRefund(false)))
	mux.Handle("POST /v1/bill-refunds/{id}/send", actingOnce(monthly.SendRefund))

	mux.Handle("GET /v1/unpaid-bills", standardChain(AuthMiddleware(verifier)(RequirePlatformService(ScopeUnpaidBills)(http.HandlerFunc(monthly.UnpaidBills)))))

	srv := &http.Server{
		Addr:         cfg.HTTPAddr,
		Handler:      CORSMiddleware(cfg.AllowedOrigins)(mux),
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 10 * time.Second,
		IdleTimeout:  30 * time.Second,
	}
	return &HTTPServer{server: srv, logger: logger}
}

func (s *HTTPServer) Start() error {
	s.logger.Info("Billing & Invoice HTTP Gateway listening", slog.String("addr", s.server.Addr))
	if err := s.server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}

func (s *HTTPServer) Shutdown(ctx context.Context) error {
	s.logger.Info("Stopping Billing & Invoice HTTP Gateway...")
	return s.server.Shutdown(ctx)
}

// ─── Middleware ─────────────────────────────────────────────────────────────

func CorrelationIDMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		corrID := r.Header.Get("X-Correlation-ID")
		if corrID == "" {
			corrID = r.Header.Get("x-correlation-id")
		}
		if corrID == "" {
			corrID = uuid.NewString()
		}
		ctx := contextkeys.WithCorrelationID(r.Context(), corrID)
		w.Header().Set("X-Correlation-ID", corrID)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// RequireTenantID asserts AuthMiddleware populated a tenant from the JWT claims.
func RequireTenantID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := contextkeys.TenantID(r.Context()); !ok {
			writeError(w, http.StatusUnauthorized, "MISSING_TENANT", "tenant could not be derived from the token")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func RecoveryMiddleware(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				if err := recover(); err != nil {
					logger.Error("panic recovered",
						slog.String("error", fmt.Sprintf("%v", err)),
						slog.String("stack", string(debug.Stack())),
					)
					writeError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "An unexpected error occurred.")
				}
			}()
			next.ServeHTTP(w, r)
		})
	}
}

func LoggingMiddleware(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			next.ServeHTTP(w, r)
			logger.Info("request processed",
				slog.String("method", r.Method),
				slog.String("path", r.URL.Path),
				slog.Duration("duration", time.Since(start)),
			)
		})
	}
}

func CORSMiddleware(allowedOrigins []string) func(http.Handler) http.Handler {
	originMap := make(map[string]bool)
	for _, o := range allowedOrigins {
		originMap[strings.TrimSpace(o)] = true
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			origin := r.Header.Get("Origin")
			if origin != "" && (originMap["*"] || originMap[origin]) {
				w.Header().Set("Access-Control-Allow-Origin", origin)
			}
			w.Header().Set("Access-Control-Allow-Credentials", "true")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PATCH, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Accept, Content-Type, Authorization, X-Tenant-ID, X-Brand-ID, X-Correlation-ID, Idempotency-Key, "+stepup.Header)

			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
