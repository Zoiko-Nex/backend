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
	"zoikonex/payments/internal/config"
)

//go:embed openapi.yaml
var openapiYAML []byte

//go:embed swagger.html
var swaggerHTML []byte

// HTTPServer wraps the standard library HTTP server with ZoikoNex conventions.
type HTTPServer struct {
	server  *http.Server
	logger  *slog.Logger
	handler *HTTPHandler
	cfg     config.Config
}

// NewHTTPServer wires all payments REST routes. Most are behind JWT auth;
// /health and the provider webhook ingress are public (the webhook is
// authenticated by HMAC signature instead — platform-interface-control §7).
func NewHTTPServer(cfg config.Config, logger *slog.Logger, handler *HTTPHandler, verifier *JWTVerifier, health http.Handler, idemStore idempotency.Store) *HTTPServer {
	mux := http.NewServeMux()

	// idem wraps a mutating handler with P1-4 idempotency: an Idempotency-Key is
	// required and a retried request returns the cached response instead of moving
	// money twice. Tenant comes from the verified JWT (getTenantIDFromCtx).
	idemMW := idempotency.Middleware(idemStore, func(r *http.Request) string {
		return getTenantIDFromCtx(r.Context())
	}, writeErrorReq)
	idem := func(h http.HandlerFunc) http.HandlerFunc {
		wrapped := idemMW(h)
		return wrapped.ServeHTTP
	}

	// ─── Health (public) ──────────────────────────────────────────────────────
	mux.Handle("GET /health", health)

	// ─── Swagger UI / OpenAPI (public) ──────────────────────────────────────────
	mux.HandleFunc("GET /swagger/openapi.yaml", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-yaml")
		_, _ = w.Write(openapiYAML)
	})
	swagger := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write(swaggerHTML)
	}
	mux.HandleFunc("GET /swagger", swagger)
	mux.HandleFunc("GET /swagger/", swagger)

	// ─── Provider Webhook Ingress (public, HMAC-verified) ───────────────────────
	mux.HandleFunc("POST /v1/webhooks/{provider}", handler.HandleWebhook)

	// ─── Payment Intents ────────────────────────────────────────────────────────
	// Mutations require an Idempotency-Key (P1-4); reads do not.
	mux.HandleFunc("POST /v1/payment-intents", idem(handler.CreateIntent))
	mux.HandleFunc("GET /v1/payment-intents", handler.ListIntents)
	mux.HandleFunc("GET /v1/payment-intents/dashboard", handler.GetDashboard)
	mux.HandleFunc("GET /v1/payment-intents/{id}", handler.GetIntent)
	mux.HandleFunc("POST /v1/payment-intents/{id}/authorise", idem(handler.AuthoriseIntent))
	mux.HandleFunc("POST /v1/payment-intents/{id}/capture", idem(handler.CaptureIntent))
	mux.HandleFunc("POST /v1/payment-intents/{id}/void", idem(handler.VoidIntent))
	mux.HandleFunc("GET /v1/payment-intents/{id}/events", handler.ListEvents)

	// ─── Refunds ──────────────────────────────────────────────────────────────
	mux.HandleFunc("POST /v1/payment-intents/{id}/refunds", idem(handler.CreateRefund))
	mux.HandleFunc("GET /v1/payment-intents/{id}/refunds", handler.ListRefunds)
	mux.HandleFunc("GET /v1/refunds/{id}", handler.GetRefund)

	// ─── Settlements ────────────────────────────────────────────────────────────
	mux.HandleFunc("POST /v1/payment-intents/{id}/settlements", idem(handler.RecordSettlement))
	mux.HandleFunc("GET /v1/payment-intents/{id}/settlements", handler.ListSettlements)
	mux.HandleFunc("GET /v1/settlements/{id}", handler.GetSettlement)

	// ─── Middleware Chain ────────────────────────────────────────────────────────
	// Tenant/brand come from the verified JWT (architecture rule: never a header).
	// /health, /swagger* and /v1/webhooks/* skip JWT — the webhook authenticates
	// by HMAC and resolves tenant from its signed payload.
	authed := RequireTenantID(mux)
	authed = RequireDomain("payments")(authed)
	authed = AuthMiddleware(verifier)(authed)

	var h http.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isPublicPath(r.URL.Path) {
			mux.ServeHTTP(w, r)
			return
		}
		authed.ServeHTTP(w, r)
	})
	h = forServices(verifier, http.HandlerFunc(handler.CreateBillRefund), http.HandlerFunc(handler.ListIntents), h)
	h = CorrelationIDMiddleware(h)
	h = LoggingMiddleware(logger)(h)
	h = CORSMiddleware(cfg.AllowedOrigins)(h)
	h = RecoveryMiddleware(logger)(h)

	srv := &http.Server{
		Addr:         cfg.HTTPAddr,
		Handler:      h,
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 15 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

	return &HTTPServer{server: srv, logger: logger, handler: handler, cfg: cfg}
}

// isPublicPath reports whether a route bypasses JWT auth: health, the Swagger
// docs, and the HMAC-authenticated provider webhook ingress.
func isPublicPath(path string) bool {
	return path == "/health" ||
		path == "/swagger" ||
		strings.HasPrefix(path, "/swagger/") ||
		strings.HasPrefix(path, "/v1/webhooks/")
}

func (s *HTTPServer) Start() error {
	s.logger.Info(fmt.Sprintf("REST HTTP Gateway listening on %s", s.cfg.HTTPAddr))
	if err := s.server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}

func (s *HTTPServer) Shutdown(ctx context.Context) error {
	s.logger.Info("Stopping REST HTTP Gateway...")
	return s.server.Shutdown(ctx)
}
