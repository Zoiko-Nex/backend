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

func NewHTTPServer(cfg config.Config, logger *slog.Logger, handler *HTTPHandler, health http.Handler, verifier *JWTVerifier) *HTTPServer {
	mux := http.NewServeMux()

	// Submitting is public (a prospect has no account). Reading submissions is
	// not: every GET below needs a platform admin or platform:forms:read.
	reader := RequireFormsReader(verifier)
	read := func(h http.HandlerFunc) http.Handler { return reader(h) }

	// ─── Request-a-Demo (submit is public; reads need auth) ─────
	mux.HandleFunc("POST /v1/demo-requests", handler.SubmitDemoRequest)
	mux.Handle("GET /v1/demo-requests", read(handler.ListDemoRequests))
	mux.Handle("GET /v1/demo-requests/{id}", read(handler.GetDemoRequest))

	// ─── Press / Media Inquiry (submit is public; reads need auth) ────────
	mux.HandleFunc("POST /v1/press-media", handler.SubmitPressInquiry)
	mux.Handle("GET /v1/press-media", read(handler.ListPressInquiries))
	mux.Handle("GET /v1/press-media/{id}", read(handler.GetPressInquiry))

	// ─── Contact Us (submit is public; reads need auth) ────────────────
	mux.HandleFunc("POST /v1/contact-us", handler.SubmitContactInquiry)
	mux.Handle("GET /v1/contact-us", read(handler.ListContactInquiries))
	mux.Handle("GET /v1/contact-us/{id}", read(handler.GetContactInquiry))

	// ─── Careers (submit is public; reads need auth) ──────────────────────
	mux.HandleFunc("POST /v1/careers", handler.SubmitCareerApplication)
	mux.Handle("GET /v1/careers", read(handler.ListCareerApplications))
	mux.Handle("GET /v1/careers/{id}", read(handler.GetCareerApplication))
	mux.Handle("GET /v1/careers/{id}/resume", read(handler.DownloadCareerResume))

	// ─── Terms & Services (submit is public; reads need auth) ───────
	mux.HandleFunc("POST /v1/terms-and-services", handler.SubmitTermsRequest)
	mux.Handle("GET /v1/terms-and-services", read(handler.ListTermsRequests))
	mux.Handle("GET /v1/terms-and-services/{id}", read(handler.GetTermsRequest))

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
