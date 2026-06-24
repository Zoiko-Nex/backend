package middleware

import (
	"fmt"
	"net/http"
	"strconv"
)

// PaginationGuardMiddleware prevents "Database DoS" attacks from excessive limit parameters.
// ARCHITECTURE RULE: In production, no single API request may fetch more than 1000
// mediation records. Consumers needing more must use the offset/HasMore pagination loop.
func PaginationGuardMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		limitStr := r.URL.Query().Get("limit")
		if limitStr != "" {
			limit, err := strconv.Atoi(limitStr)
			if err == nil && limit > 1000 {
				http.Error(w, `{"code":"LIMIT_EXCEEDED","message":"Maximum page size is 1000"}`, http.StatusBadRequest)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// SecurityHeadersMiddleware finger-prints the response and prevents illegal caching.
// ARCHITECTURE RULE: High-sensitivity billing usage must never be stored in CDN
// or browser caches. "no-store" is the mandatory default.
func SecurityHeadersMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Remove fingerprinting
		w.Header().Del("X-Powered-By")
		w.Header().Set("Server", "ZoikoNex-Edge")

		// Financial privacy headers
		w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate, proxy-revalidate")
		w.Header().Set("Pragma", "no-cache")
		w.Header().Set("Expires", "0")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("X-XSS-Protection", "1; mode=block")

		next.ServeHTTP(w, r)
	})
}

func CorrelationIDMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get("X-Correlation-Id")
		if id == "" {
			// In production, use the one from the edge gateway if available
			id = fmt.Sprintf("req_%d", r.Context().Value("timestamp")) // Mock UUID for code-only artifact
		}
		w.Header().Set("X-Correlation-Id", id)
		next.ServeHTTP(w, r)
	})
}
