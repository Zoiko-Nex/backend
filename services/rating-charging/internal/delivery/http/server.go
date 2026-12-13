package http

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strings"
	"time"

	"github.com/zoiko/zoikonex/services/rating-charging/internal/delivery/http/middleware"
	"github.com/zoiko/zoikonex/services/rating-charging/internal/delivery/http/dto"
	"github.com/zoiko/zoikonex/services/rating-charging/internal/config"
)

type HTTPServer struct {
	server *http.Server
	logger *slog.Logger
}

func NewHTTPServer(cfg config.Config, logger *slog.Logger, handler *HTTPHandler, health http.Handler, verifier *JWTVerifier) *HTTPServer {
	mux := http.NewServeMux()

	// ─── Health ───────────────────────────────────────────────────────────────
	mux.Handle("GET /health", health)

	// ─── Dev token (local dev only — 403s unless ALLOW_DEV_JWT=true; see jwt.go) ─
	mux.HandleFunc("GET /v1/dev/token", func(w http.ResponseWriter, r *http.Request) {
		t, err := verifier.SignToken(JWTClaims{
			TenantID: "10000000-0000-0000-0000-000000000001",
			BrandID:  "20000000-0000-0000-0000-000000000001",
			Sub:      "dev-smoke-test",
			Email:    "dev@zoikonex.local",
			Roles:    []string{"role_tenant_admin"},
			Iat:      time.Now().Unix(),
			Exp:      time.Now().Add(time.Hour).Unix(),
		})
		if err != nil {
			writeError(w, http.StatusForbidden, "DEV_TOKEN_UNAVAILABLE", err.Error())
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"token": t, "expires_in": 3600})
	})

	// ─── API Routes ───────────────────────────────────────────────────────────
	mux.Handle("POST /v1/balance-accounts", requireAction("rating:write", handler.CreateBalanceAccount))
	mux.Handle("POST /v1/prepaid/reserve", requireAction("rating:write", handler.ReservePrepaid))
	mux.Handle("POST /v1/prepaid/debit", requireAction("rating:write", handler.DebitPrepaid))
	mux.Handle("POST /v1/postpaid/rate", requireAction("rating:write", handler.RatePostpaid))

	// Reads. Until these existed the service was write-only over HTTP: a
	// balance could be created and debited with no way to observe the result.
	mux.Handle("GET /v1/balance-accounts/{subscriberID}", requireAction("rating:read", handler.GetBalanceAccount))
	mux.Handle("GET /v1/prepaid/reservations/{id}", requireAction("rating:read", handler.GetReservation))

	// ─── GATED PRODUCTION DELIVERY CHAIN (ZN-ADR-015) ─────────────
	// Order: Recovery -> Logging -> Security -> CorrelationID -> Auth -> TenantGuard -> Gzip -> Handler.
	// AuthMiddleware MUST run before RequireTenantID (it binds the tenant from the
	// verified JWT that the guard then asserts), so RequireTenantID is wrapped first
	// (inner) and AuthMiddleware second (outer/runs first).
	var root http.Handler = mux
	root = middleware.GzipMiddleware(root)
	root = RequireTenantID(root)
	root = AuthMiddleware(verifier)(root)
	root = middleware.CorrelationIDMiddleware(root)
	root = middleware.SecurityHeadersMiddleware(root)
	root = LoggingMiddleware(logger)(root)
	root = RecoveryMiddleware(logger)(root)

	srv := &http.Server{
		Addr:         cfg.HTTPAddr,
		Handler:      CORSMiddleware(cfg.AllowedOrigins)(root),
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 20 * time.Second, // Increased for complex rating calculations
		IdleTimeout:  60 * time.Second,
	}

	return &HTTPServer{server: srv, logger: logger}
}

func (s *HTTPServer) Start() error {
	s.logger.Info("Rating & Charging HTTP Gateway listening", slog.String("addr", s.server.Addr))
	if err := s.server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}

func (s *HTTPServer) Shutdown(ctx context.Context) error {
	s.logger.Info("Stopping Rating & Charging HTTP Gateway...")
	return s.server.Shutdown(ctx)
}

// ─── Middleware ─────────────────────────────────────────────────────────────

// RequireTenantID asserts that AuthMiddleware bound a tenant from the verified
// JWT. Tenant is NEVER taken from a client header (architecture rule).
func RequireTenantID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" || r.URL.Path == "/healthz" || r.URL.Path == "/v1/dev/token" {
			next.ServeHTTP(w, r)
			return
		}
		if getTenantID(r.Context()) == "" {
			writeErrorCtx(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "authenticated tenant context is required")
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
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Accept, Content-Type, Authorization, X-Tenant-ID, X-Correlation-ID")

			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeErrorEnvelope(w, "", status, code, message)
}

// writeErrorCtx emits the error envelope with the correlation id from the request.
func writeErrorCtx(w http.ResponseWriter, r *http.Request, status int, code, message string) {
	writeErrorEnvelope(w, getCorrelationID(r.Context()), status, code, message)
}

// writeErrorEnvelope emits the mandated platform error envelope (CLAUDE.md §9):
// {code, message, details, correlation_id, retryable}.
func writeErrorEnvelope(w http.ResponseWriter, correlationID string, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(dto.ErrorResponse{
		Code:          code,
		Message:       message,
		Details:       map[string]any{},
		CorrelationID: correlationID,
		Retryable:     status >= 500,
		TraceRef:      correlationID,
	})
}
