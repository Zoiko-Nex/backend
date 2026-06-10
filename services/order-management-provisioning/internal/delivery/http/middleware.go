package http

import (
	"context"
	"crypto/rand"
	"fmt"
	"log/slog"
	"net/http"
	"runtime/debug"
	"time"

	pgstore "zoikonex/order-management-provisioning/internal/repository/postgres"
)

func newUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func GetTenantID(ctx context.Context) string {
	v, _ := ctx.Value(pgstore.TenantIDKey).(string)
	return v
}

func GetBrandID(ctx context.Context) string {
	v, _ := ctx.Value(pgstore.BrandIDKey).(string)
	return v
}

func GetCorrelationID(ctx context.Context) string {
	v, _ := ctx.Value(pgstore.CorrelationIDKey).(string)
	return v
}

func CorrelationIDMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		corrID := r.Header.Get("X-Correlation-ID")
		if corrID == "" {
			corrID = newUUID()
		}
		ctx := context.WithValue(r.Context(), pgstore.CorrelationIDKey, corrID)
		w.Header().Set("X-Correlation-ID", corrID)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func TenantContextMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tenantID := r.Header.Get("X-Tenant-ID")
		brandID := r.Header.Get("X-Brand-ID")
		ctx := context.WithValue(r.Context(), pgstore.TenantIDKey, tenantID)
		ctx = context.WithValue(ctx, pgstore.BrandIDKey, brandID)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func RequireTenantID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if GetTenantID(r.Context()) == "" {
			respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Missing X-Tenant-ID header.")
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
					logger.ErrorContext(r.Context(), "HTTP handler panic recovered",
						slog.String("panic", fmt.Sprintf("%v", err)),
						slog.String("stack", string(debug.Stack())),
					)
					respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "An unexpected error occurred.")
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
			logger.InfoContext(r.Context(), "HTTP request",
				slog.String("method", r.Method),
				slog.String("path", r.URL.Path),
				slog.Duration("duration", time.Since(start)),
				slog.String("tenant_id", GetTenantID(r.Context())),
				slog.String("correlation_id", GetCorrelationID(r.Context())),
			)
		})
	}
}
