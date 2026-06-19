package http

import (
	"log/slog"
	"net/http"
)

func NewHTTPServer(addr string, allowedOrigins []string, h *HTTPHandler, logger *slog.Logger) *http.Server {
	mux := http.NewServeMux()

	standard := func(handler http.Handler) http.Handler {
		return CorrelationIDMiddleware(
			LoggingMiddleware(logger)(
				RecoveryMiddleware(logger)(handler),
			),
		)
	}

	tenant := func(handler http.Handler) http.Handler {
		return standard(TenantContextMiddleware(RequireTenantID(handler)))
	}

	mux.Handle("GET /health", standard(http.HandlerFunc(h.Health)))

	// Development
	mux.Handle("POST /dev/token", LoggingMiddleware(logger)(http.HandlerFunc(h.GenerateDevToken)))

	// KYC Cases
	mux.Handle("POST /v1/kyc/cases", tenant(http.HandlerFunc(h.CreateCase)))
	mux.Handle("GET /v1/kyc/cases", tenant(http.HandlerFunc(h.ListCases)))
	mux.Handle("GET /v1/kyc/cases/{id}", tenant(http.HandlerFunc(h.GetCase)))
	mux.Handle("PATCH /v1/kyc/cases/{id}", tenant(http.HandlerFunc(h.UpdateCase)))
	mux.Handle("GET /v1/kyc/customers/{customer_id}/case", tenant(http.HandlerFunc(h.GetCaseByCustomer)))

	// Documents
	mux.Handle("POST /v1/kyc/documents", tenant(http.HandlerFunc(h.UploadDocument)))
	mux.Handle("GET /v1/kyc/documents/{id}", tenant(http.HandlerFunc(h.GetDocument)))
	mux.Handle("PATCH /v1/kyc/documents/{id}", tenant(http.HandlerFunc(h.UpdateDocument)))
	mux.Handle("GET /v1/kyc/cases/{case_id}/documents", tenant(http.HandlerFunc(h.ListDocumentsByCase)))

	// Lifecycle events
	mux.Handle("GET /v1/kyc/customers/{customer_id}/lifecycle", tenant(http.HandlerFunc(h.ListLifecycleEvents)))

	return &http.Server{
		Addr:    addr,
		Handler: CORSMiddleware(allowedOrigins)(mux),
	}
}
