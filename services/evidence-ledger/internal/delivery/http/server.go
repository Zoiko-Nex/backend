package http

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"github.com/zoiko/zoikonex/packages/platform/authz"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strings"
	"time"

	"zoikonex/evidence-ledger/internal/config"
)

type contextKey string

const (
	correlationIDKey contextKey = "correlation_id"
	causationIDKey   contextKey = "causation_id"
	tenantIDKey      contextKey = "tenant_id"
	brandIDKey       contextKey = "brand_id"
)

func getCorrelationID(ctx context.Context) string {
	v, _ := ctx.Value(correlationIDKey).(string)
	return v
}

func getCausationID(ctx context.Context) string {
	v, _ := ctx.Value(causationIDKey).(string)
	return v
}

func getTenantID(ctx context.Context) string {
	v, _ := ctx.Value(tenantIDKey).(string)
	return v
}

func getBrandID(ctx context.Context) string {
	v, _ := ctx.Value(brandIDKey).(string)
	return v
}

func newUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

type HTTPServer struct {
	server *http.Server
	logger *slog.Logger
}

func NewHTTPServer(cfg config.Config, logger *slog.Logger, handler *HTTPHandler, verifier *JWTVerifier, health http.Handler) *HTTPServer {
	mux := http.NewServeMux()

	// ── Health & dev/token (no auth required) ──────────────────────────────────
	mux.Handle("GET /health", health)
	mux.HandleFunc("GET /v1/dev/token", func(w http.ResponseWriter, r *http.Request) {
		t, err := verifier.SignToken(JWTClaims{
			TenantID: "10000000-0000-0000-0000-000000000001",
			BrandID:  "20000000-0000-0000-0000-000000000001",
			Sub:      "dev-smoke-test",
			Email:    "dev@zoikonex.local",
			Roles:    []string{"role_tenant_admin"},
			Exp:      time.Now().Add(time.Hour).Unix(),
		})
		if err != nil {
			writeErrorFull(w, r, http.StatusForbidden, "DEV_TOKEN_UNAVAILABLE", err.Error(), false)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"token": t, "expires_in": 3600})
	})

	// ── Authenticated routes ────────────────────────────────────────────────────
	authed := authMiddleware(verifier)
	// Appending evidence needs evidence:write. Services append over gRPC
	// (packages/platform/evidenceclient); this route serves the console.
	// Reads stay open to any user of the tenant: many screens verify evidence.
	mux.Handle("POST /v1/evidence", authed(authz.RequireAction("evidence:write", requestRoles, denyAction)(http.HandlerFunc(handler.Append))))
	mux.Handle("GET /v1/evidence/{id}", authed(http.HandlerFunc(handler.GetByID)))
	mux.Handle("GET /v1/evidence/{id}/verify", authed(http.HandlerFunc(handler.VerifySingle)))
	mux.Handle("GET /v1/evidence/verify-range", authed(http.HandlerFunc(handler.VerifyChainRange)))
	mux.Handle("GET /v1/evidence", authed(http.HandlerFunc(handler.GetByAggregate)))

	// ── Middleware stack ────────────────────────────────────────────────────────
	var root http.Handler = mux
	root = corsMiddleware(cfg.AllowedOrigins)(root)
	root = loggingMiddleware(logger)(root)
	root = recoveryMiddleware(logger)(root)
	root = correlationIDMiddleware(root)

	srv := &http.Server{
		Addr:         cfg.HTTPAddr,
		Handler:      root,
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 10 * time.Second,
		IdleTimeout:  30 * time.Second,
	}
	return &HTTPServer{server: srv, logger: logger}
}

func (s *HTTPServer) Start() error {
	s.logger.Info("Evidence Ledger HTTP Gateway listening", slog.String("addr", s.server.Addr))
	if err := s.server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}

func (s *HTTPServer) Shutdown(ctx context.Context) error {
	s.logger.Info("Stopping Evidence Ledger HTTP Gateway...")
	return s.server.Shutdown(ctx)
}

// ── Middleware ────────────────────────────────────────────────────────────────

func correlationIDMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		corrID := r.Header.Get("X-Correlation-ID")
		if corrID == "" {
			corrID = newUUID()
		}
		ctx := context.WithValue(r.Context(), correlationIDKey, corrID)
		ctx = context.WithValue(ctx, causationIDKey, corrID)
		w.Header().Set("X-Correlation-ID", corrID)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// authMiddleware validates Bearer JWT and injects tenant/brand into context.
// Architecture rule: tenant always comes from the JWT token, never a header.
func authMiddleware(verifier *JWTVerifier) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			authHeader := r.Header.Get("Authorization")
			if authHeader == "" || !strings.HasPrefix(authHeader, "Bearer ") {
				writeErrorFull(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "missing or invalid Bearer token", false)
				return
			}
			claims, err := verifier.VerifyToken(strings.TrimPrefix(authHeader, "Bearer "))
			if err != nil {
				writeErrorFull(w, r, http.StatusUnauthorized, "UNAUTHORIZED", fmt.Sprintf("token validation failed: %s", err.Error()), false)
				return
			}
			ctx := context.WithValue(r.Context(), tenantIDKey, claims.TenantID)
			ctx = context.WithValue(ctx, brandIDKey, claims.BrandID)
			ctx = context.WithValue(ctx, rolesKey{}, claims.Roles)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func recoveryMiddleware(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				if err := recover(); err != nil {
					logger.Error("panic recovered",
						slog.String("error", fmt.Sprintf("%v", err)),
						slog.String("stack", string(debug.Stack())),
					)
					writeErrorFull(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "An unexpected error occurred.", true)
				}
			}()
			next.ServeHTTP(w, r)
		})
	}
}

func loggingMiddleware(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			next.ServeHTTP(w, r)
			logger.Info("HTTP request",
				slog.String("method", r.Method),
				slog.String("path", r.URL.Path),
				slog.Duration("duration", time.Since(start)),
				slog.String("correlation_id", getCorrelationID(r.Context())),
			)
		})
	}
}

func corsMiddleware(allowedOrigins []string) func(http.Handler) http.Handler {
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
			w.Header().Set("Access-Control-Allow-Headers", "Accept, Content-Type, Authorization, X-Correlation-ID")
			w.Header().Set("Access-Control-Max-Age", "86400")
			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// ── JSON helpers ──────────────────────────────────────────────────────────────

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func writeErrorFull(w http.ResponseWriter, r *http.Request, status int, code, message string, retryable bool) {
	corrID := ""
	if r != nil {
		corrID = getCorrelationID(r.Context())
	}
	writeJSON(w, status, map[string]any{
		"code":           code,
		"message":        message,
		"details":        map[string]any{},
		"correlation_id": corrID,
		"retryable":      retryable,
	})
}

// rolesKey carries the verified token's roles claim.
type rolesKey struct{}

func requestRoles(r *http.Request) []string {
	roles, _ := r.Context().Value(rolesKey{}).([]string)
	return roles
}

func denyAction(w http.ResponseWriter, r *http.Request, action string) {
	writeErrorFull(w, r, http.StatusForbidden, "FORBIDDEN", "access denied – missing permission: "+action, false)
}
