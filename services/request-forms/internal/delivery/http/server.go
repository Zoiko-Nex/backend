package http

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"zoikonex/request-forms/internal/config"
)

// HTTPServer wraps the standard library HTTP server.
type HTTPServer struct {
	server *http.Server
	logger *slog.Logger
	cfg    config.Config
}

func NewHTTPServer(cfg config.Config, logger *slog.Logger, handler *HTTPHandler, health http.Handler) *HTTPServer {
	mux := http.NewServeMux()

	// ─── Request-a-Demo (public — no auth, this is a marketing lead form) ─────
	mux.HandleFunc("POST /v1/demo-requests", handler.SubmitDemoRequest)
	mux.HandleFunc("GET /v1/demo-requests", handler.ListDemoRequests)
	mux.HandleFunc("GET /v1/demo-requests/{id}", handler.GetDemoRequest)

	// ─── Press / Media Inquiry (public — no auth, marketing lead form) ────────
	mux.HandleFunc("POST /v1/press-media", handler.SubmitPressInquiry)
	mux.HandleFunc("GET /v1/press-media", handler.ListPressInquiries)
	mux.HandleFunc("GET /v1/press-media/{id}", handler.GetPressInquiry)

	// ─── Contact Us (public — no auth, marketing contact form) ────────────────
	mux.HandleFunc("POST /v1/contact-us", handler.SubmitContactInquiry)
	mux.HandleFunc("GET /v1/contact-us", handler.ListContactInquiries)
	mux.HandleFunc("GET /v1/contact-us/{id}", handler.GetContactInquiry)

	// ─── Careers (public — no auth, job application form) ──────────────────────
	mux.HandleFunc("POST /v1/careers", handler.SubmitCareerApplication)
	mux.HandleFunc("GET /v1/careers", handler.ListCareerApplications)
	mux.HandleFunc("GET /v1/careers/{id}", handler.GetCareerApplication)
	mux.HandleFunc("GET /v1/careers/{id}/resume", handler.DownloadCareerResume)

	// ─── Terms & Services (public — no auth, legal review request form) ───────
	mux.HandleFunc("POST /v1/terms-and-services", handler.SubmitTermsRequest)
	mux.HandleFunc("GET /v1/terms-and-services", handler.ListTermsRequests)
	mux.HandleFunc("GET /v1/terms-and-services/{id}", handler.GetTermsRequest)

	var root http.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health", "/healthz":
			health.ServeHTTP(w, r)
			return
		}
		mux.ServeHTTP(w, r)
	})

	// Middleware applied last is outermost:
	// Recovery → CORS → Logging → Correlation → routes.
	root = CorrelationIDMiddleware(root)
	root = LoggingMiddleware(logger)(root)
	root = CORSMiddleware(cfg.AllowedOrigins)(root)
	root = RecoveryMiddleware(logger)(root)

	srv := &http.Server{
		Addr:    cfg.HTTPAddr,
		Handler: root,
		// WriteTimeout comfortably exceeds the 15s mail-send bound so a slow
		// relay can't trip an early write deadline mid-request.
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 30 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

	return &HTTPServer{server: srv, logger: logger, cfg: cfg}
}

func (s *HTTPServer) Start() error {
	s.logger.Info(fmt.Sprintf("REST HTTP Gateway listening on %s", s.cfg.HTTPAddr))
	if err := s.server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}

func (s *HTTPServer) Shutdown(ctx context.Context) error {
	s.logger.Info("stopping REST HTTP Gateway")
	return s.server.Shutdown(ctx)
}
