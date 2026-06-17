package http

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	dcUC "zoikonex/dunning-collections-disputes/internal/usecase/dunningcase"
	dispUC "zoikonex/dunning-collections-disputes/internal/usecase/dispute"
	evUC "zoikonex/dunning-collections-disputes/internal/usecase/evidence"
)

type Server struct {
	srv *http.Server
}

func NewServer(addr string, logger *slog.Logger, dUC dcUC.Usecase, disUC dispUC.Usecase, evU evUC.Usecase) *Server {
	h := NewHandler(logger, dUC, disUC, evU)

	tenantMux := http.NewServeMux()

	// ── Dunning Cases ──────────────────────────────────────────────────────────
	tenantMux.HandleFunc("POST /v1/dunning-cases", h.OpenDunningCase)
	tenantMux.HandleFunc("GET /v1/dunning-cases", h.ListDunningCases)
	tenantMux.HandleFunc("GET /v1/dunning-cases/{id}", h.GetDunningCase)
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
	tenantMux.HandleFunc("GET /v1/disputes", h.ListDisputes)
	tenantMux.HandleFunc("GET /v1/disputes/{id}", h.GetDispute)
	tenantMux.HandleFunc("POST /v1/disputes/{id}/investigate", h.InvestigateDispute)
	tenantMux.HandleFunc("POST /v1/disputes/{id}/resolve-in-favour", h.ResolveDisputeInFavour)
	tenantMux.HandleFunc("POST /v1/disputes/{id}/resolve-against", h.ResolveDisputeAgainst)
	tenantMux.HandleFunc("POST /v1/disputes/{id}/partially-adjust", h.PartiallyAdjustDispute)
	tenantMux.HandleFunc("POST /v1/disputes/{id}/write-off", h.WriteOffDispute)
	tenantMux.HandleFunc("POST /v1/disputes/{id}/close", h.CloseDispute)

	// ── Evidence Pack ──────────────────────────────────────────────────────────
	tenantMux.HandleFunc("POST /v1/disputes/{id}/evidence", h.AddEvidence)
	tenantMux.HandleFunc("GET /v1/disputes/{id}/evidence", h.ListEvidence)

	tenantChain := TenantContextMiddleware(RequireTenantID(tenantMux))

	root := http.NewServeMux()
	root.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintln(w, `{"status":"ok","service":"dunning-collections-disputes"}`)
	})
	root.Handle("/", tenantChain)

	chain := RecoveryMiddleware(logger)(
		LoggingMiddleware(logger)(
			CorrelationIDMiddleware(root),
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
