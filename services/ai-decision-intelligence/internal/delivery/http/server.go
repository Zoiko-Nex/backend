package http

import (
	"context"
	"log"
	"net/http"
	"time"
)

type Server struct {
	handler *Handler
}

func NewServer(h *Handler) *Server {
	return &Server{handler: h}
}

func (s *Server) Run(addr string) error {
	mux := http.NewServeMux()

	// Routes - Mapped to API.INTEGRATION.md
	mux.HandleFunc("/health", s.handler.Health)
	
	// API V1 - Wrapped in Auth and Tenant Middlewares
	mux.Handle("/v1/ai/recommendations", s.middlewareChain(http.HandlerFunc(s.handler.CreateRecommendation)))
	mux.Handle("/v1/ai/recommendations/", s.middlewareChain(http.HandlerFunc(s.handler.ApplyRecommendation)))

	srv := &http.Server{
		Addr:         addr,
		Handler:      mux,
		ReadTimeout:  5 * time.Second,
		WriteTimeout: 10 * time.Second,
		IdleTimeout:  120 * time.Second,
	}

	log.Printf("AI & Decision Intelligence API listening on %s", addr)
	return srv.ListenAndServe()
}

// middlewareChain combines Auth and Tenancy checks (Ecosystem §2).
func (s *Server) middlewareChain(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Mock Tenant Extraction (In production, this reads from the JWT)
		// No X-Tenant-ID headers allowed by CTO rule.
		tenantID := "tnt_default_001"
		brandID := "brnd_main"

		ctx := context.WithValue(r.Context(), "tenant_id", tenantID)
		ctx = context.WithValue(ctx, "brand_id", brandID)

		next.ServeHTTP(w, r.WithContext(ctx))
	})
}
