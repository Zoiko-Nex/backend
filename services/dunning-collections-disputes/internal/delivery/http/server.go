package http

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"time"

	dispUC "zoikonex/dunning-collections-disputes/internal/usecase/dispute"
	dcUC "zoikonex/dunning-collections-disputes/internal/usecase/dunningcase"
	evUC "zoikonex/dunning-collections-disputes/internal/usecase/evidence"
)

type Server struct {
	srv *http.Server
}

func NewServer(addr string, logger *slog.Logger, verifier *JWTVerifier, allowedOrigins []string, dUC dcUC.Usecase, disUC dispUC.Usecase, evU evUC.Usecase, missed *MissedPaymentHandler, health http.Handler) *Server {
	h := NewHandler(logger, dUC, disUC, evU)

	tenantMux := http.NewServeMux()

	// records guards reads that show customers' unpaid bills and disputes.
	seesRecords := customerRecords(logger)
	records := func(h http.HandlerFunc) http.Handler { return seesRecords(h) }

	// ── Dunning Cases ──────────────────────────────────────────────────────────
	tenantMux.HandleFunc("POST /v1/dunning-cases", h.OpenDunningCase)
	tenantMux.Handle("GET /v1/dunning-cases", records(h.ListDunningCases))
	tenantMux.Handle("GET /v1/dunning-cases/{id}", records(h.GetDunningCase))
	tenantMux.HandleFunc("POST /v1/dunning-cases/{id}/grace-period", h.StartGracePeriod)
	tenantMux.HandleFunc("POST /v1/dunning-cases/{id}/warning", h.IssueWarning)
	tenantMux.HandleFunc("POST /v1/dunning-cases/{id}/final-notice", h.SendFinalNotice)
	tenantMux.HandleFunc("POST /v1/dunning-cases/{id}/restrict", h.RestrictService)
	tenantMux.HandleFunc("POST /v1/dunning-cases/{id}/suspend", h.SuspendService)
	tenantMux.HandleFunc("POST /v1/dunning-cases/{id}/collections", h.HandToCollections)
	tenantMux.HandleFunc("POST /v1/dunning-cases/{id}/resolve", h.ResolveDunningCase)
	tenantMux.HandleFunc("POST /v1/dunning-cases/{id}/write-off", h.WriteOffDunningCase)
	tenantMux.HandleFunc("POST /v1/dunning-cases/{id}/retry-payment", h.RetryPayment)

	// ── Disputes ───────────────────────────────────────────────────────────────
	tenantMux.HandleFunc("POST /v1/disputes", h.OpenDispute)
	tenantMux.Handle("GET /v1/disputes", records(h.ListDisputes))
	tenantMux.Handle("GET /v1/disputes/{id}", records(h.GetDispute))
	tenantMux.HandleFunc("POST /v1/disputes/{id}/investigate", h.InvestigateDispute)
	tenantMux.HandleFunc("POST /v1/disputes/{id}/resolve-in-favour", h.ResolveDisputeInFavour)
	tenantMux.HandleFunc("POST /v1/disputes/{id}/resolve-against", h.ResolveDisputeAgainst)
	tenantMux.HandleFunc("POST /v1/disputes/{id}/partially-adjust", h.PartiallyAdjustDispute)
	tenantMux.HandleFunc("POST /v1/disputes/{id}/write-off", h.WriteOffDispute)
	tenantMux.HandleFunc("POST /v1/disputes/{id}/close", h.CloseDispute)

	// ── Missed payments (backend #227) ─────────────────────────────────────────
	missed.routes(tenantMux)

	// ── Evidence Pack ──────────────────────────────────────────────────────────
	tenantMux.HandleFunc("POST /v1/disputes/{id}/evidence", h.AddEvidence)
	tenantMux.Handle("GET /v1/disputes/{id}/evidence", records(h.ListEvidence))

	// Every business route requires a valid identity-tenancy JWT; tenant context
	// is taken from the token claims, then RequireTenantID guards against a token
	// that somehow carries no tenant. The dunning-write scope gates mutations.
	auth := AuthMiddleware(verifier)
	tenantChain := auth(RequireDomain("dunning")(RequireTenantID(tenantMux)))

	root := http.NewServeMux()
	root.Handle("GET /health", health)
	// JWKS endpoint: serves the local dev key when running standalone (dev mode),
	// empty in federation mode where identity-tenancy is the authoritative issuer.
	root.HandleFunc("GET /oauth/v1/jwks", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(verifier.GetJWKS())
	})
	root.Handle("POST /v1/open-dispute-checks", auth(http.HandlerFunc(missed.checkDispute)))
	root.Handle("/", tenantChain)

	chain := RecoveryMiddleware(logger)(
		LoggingMiddleware(logger)(
			CorrelationIDMiddleware(
				CORSMiddleware(allowedOrigins)(root),
			),
		),
	)

	return &Server{
		srv: &http.Server{
			Addr:         addr,
			Handler:      chain,
			ReadTimeout:  15 * time.Second,
			WriteTimeout: 30 * time.Second,
			IdleTimeout:  60 * time.Second,
		},
	}
}

func (s *Server) Start() error { return s.srv.ListenAndServe() }

func (s *Server) Shutdown(ctx context.Context) error { return s.srv.Shutdown(ctx) }
