package http

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/zoiko/zoikonex/services/rating-charging/internal/config"
)

type HTTPServer struct {
	server *http.Server
	logger *slog.Logger
}

func NewHTTPServer(cfg config.Config, logger *slog.Logger, handler *HTTPHandler) *HTTPServer {
	mux := http.NewServeMux()

	recovery := RecoveryMiddleware(logger)
	logging := LoggingMiddleware(logger)

	standardChain := func(h http.Handler) http.Handler {
		return CorrelationIDMiddleware(recovery(logging(h)))
	}

	tenantChain := func(h http.Handler) http.Handler {
		return standardChain(RequireTenantID(h))
	}

	// ─── Health ───────────────────────────────────────────────────────────────
	mux.Handle("GET /health", standardChain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"healthy","service":"rating-charging"}`))
	})))

	// ─── Development ──────────────────────────────────────────────────────────
	mux.Handle("POST /dev/token", logging(http.HandlerFunc(handler.GenerateDevToken)))

	// ─── API Routes ───────────────────────────────────────────────────────────
	mux.Handle("POST /v1/balance-accounts", tenantChain(http.HandlerFunc(handler.CreateBalanceAccount)))
	mux.Handle("POST /v1/prepaid/reserve", tenantChain(http.HandlerFunc(handler.ReservePrepaid)))
	mux.Handle("POST /v1/prepaid/debit", tenantChain(http.HandlerFunc(handler.DebitPrepaid)))
	mux.Handle("POST /v1/postpaid/rate", tenantChain(http.HandlerFunc(handler.RatePostpaid)))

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

func CorrelationIDMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		corrID := r.Header.Get("X-Correlation-ID")
		if corrID == "" {
			corrID = r.Header.Get("x-correlation-id")
		}
		if corrID == "" {
			corrID = uuid.NewString()
		}
		ctx := context.WithValue(r.Context(), "correlation_id", corrID)
		w.Header().Set("X-Correlation-ID", corrID)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func RequireTenantID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tenantID := r.Header.Get("X-Tenant-ID")
		if tenantID == "" {
			tenantID = r.Header.Get("x-tenant-id")
		}
		// Fallback for dev-tokens: "Bearer dev-token-for-UUID"
		if tenantID == "" {
			auth := r.Header.Get("Authorization")
			if strings.HasPrefix(auth, "Bearer dev-token-for-") {
				tenantID = strings.TrimPrefix(auth, "Bearer dev-token-for-")
			}
		}

		if tenantID == "" {
			writeError(w, http.StatusUnauthorized, "MISSING_TENANT", "X-Tenant-ID header or Bearer dev-token is required.")
			return
		}
		ctx := context.WithValue(r.Context(), "tenant_id", tenantID)
		next.ServeHTTP(w, r.WithContext(ctx))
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
