package http

import (
	"errors"
	"log/slog"
	"net/http"
	"os"

	"zoikonex/integration-ecosystem/internal/adapter/nexus"
	domcb "zoikonex/integration-ecosystem/internal/domain/callback"
	domcap "zoikonex/integration-ecosystem/internal/domain/capability"
)

// fixtureDir is where captured provider responses live at runtime.
//
// Overridable because the readiness report counts them, and a deployment that
// ships fixtures somewhere other than the source tree would otherwise report
// zero and mark G1 blocked when it is not.
func fixtureDir(provider string) string {
	if configured := os.Getenv("ADAPTER_FIXTURE_DIR"); configured != "" {
		return configured + "/" + provider
	}
	return "internal/adapter/" + provider + "/testdata"
}

// SetLedgerReadable tells the readiness report whether this deployment can read
// the reconciliation ledger leg (config.LedgerReadable). Deployment state, not
// connector state, so it is set once at startup.
func (h *HTTPHandler) SetLedgerReadable(readable bool) { h.ledgerReadable = readable }

// SetProviderBreakerWired tells the readiness report whether the gateway runs
// provider calls through the circuit breaker and bulkhead. Set at startup.
func (h *HTTPHandler) SetProviderBreakerWired(wired bool) { h.providerBreakerWired = wired }

// CertificationReadiness godoc
// GET /v1/connectors/{id}/certification-readiness
//
// Reports gate G1-G8 status for a connector, computed from the state of the code
// plus the connector's own certification records (INT-LCM-004).
//
// It exists because the alternative is a hand-maintained status list, and those
// drift optimistically — a gate stays marked passed because it passed once, on a
// different version, against a different provider response. Nothing here can
// report a gate as PASSED: passing means a gate was exercised against the
// provider and evidence recorded.
func (h *HTTPHandler) CertificationReadiness(w http.ResponseWriter, r *http.Request) {
	connectorID := r.PathValue("id")
	if connectorID == "" {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "connector ID is required")
		return
	}

	connector, err := h.connectorUsecase.GetConnector(r.Context(), connectorID)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "CertificationReadiness: connector lookup failed",
			slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "could not load the connector")
		return
	}
	if connector == nil {
		respondHTTPError(w, r, http.StatusNotFound, "NOT_FOUND", "no such connector in this tenant")
		return
	}

	if !nexus.IsProvider(connector.ProviderName) {
		respondHTTPError(w, r, http.StatusUnprocessableEntity, "NO_READINESS_REPORT",
			"no readiness assessment is implemented for provider "+connector.ProviderName)
		return
	}
	// Credential state is read and passed in rather than assumed by the report.
	// The report cannot see Vault or the credential table, and a gate that
	// asserted a rotation had or had not happened would be stating something it
	// has no way to know.
	credentialState := nexus.CredentialsUnknown
	if credentials, err := h.onboardingUsecase.ListCredentials(r.Context(), connectorID); err == nil {
		credentialState = nexus.CredentialsAbsent
		for _, credential := range credentials {
			switch credential.Status {
			case "COMPROMISED":
				credentialState = nexus.CredentialsCompromised
			case "ACTIVE":
				if credentialState != nexus.CredentialsCompromised {
					credentialState = nexus.CredentialsActive
				}
			}
		}
	}

	// The result-code registry is the connector's own; an unreadable registry is
	// reported as empty rather than guessed at.
	state := nexus.ConnectorState{UATMode: connector.UATMode, LedgerReadable: h.ledgerReadable,
		ProviderBreakerWired: h.providerBreakerWired}
	if h.guardrails != nil {
		// A failed read is reported as a failure, not as "none configured", which
		// would tell the operator to configure something already there.
		policies, err := h.guardrails.ListRatePolicies(r.Context(), connectorID)
		if err != nil {
			h.logger.ErrorContext(r.Context(), "CertificationReadiness: rate policies read failed", slog.String("error", err.Error()))
			respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "could not read rate policies")
			return
		}
		subs, err := h.guardrails.ListTestSubscribers(r.Context(), connectorID)
		if err != nil {
			h.logger.ErrorContext(r.Context(), "CertificationReadiness: test subscribers read failed", slog.String("error", err.Error()))
			respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "could not read test subscribers")
			return
		}
		state.RatePolicies, state.TestSubscribers = len(policies), len(subs)
	}
	registeredCodes := 0
	if h.resultCodes != nil {
		codes, err := h.resultCodes.List(r.Context(), connectorID)
		if err != nil {
			// Reporting zero would show "no result codes imported", which is a
			// different and wrong instruction to the operator.
			h.logger.ErrorContext(r.Context(), "CertificationReadiness: result-code registry read failed",
				slog.String("error", err.Error()))
			respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "could not read the result-code registry")
			return
		}
		registeredCodes = len(codes)
	}

	state.ResultCodes = registeredCodes
	if h.callbacks != nil {
		ep, err := h.callbacks.ActiveEndpoint(r.Context(), connectorID)
		switch {
		case err == nil:
			state.CallbackEndpoint, state.CallbackSourceCIDRs = true, len(ep.AllowedSourceCIDRs)
			if !ep.EnforceSourceAllowlist {
				state.CallbackSourceCIDRs = -1 // enforcement off: not "no addresses"
			}
		case !errors.Is(err, domcb.ErrEndpointNotFound):
			h.logger.ErrorContext(r.Context(), "CertificationReadiness: callback endpoint read failed", slog.String("error", err.Error()))
			respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "could not read the callback endpoint")
			return
		}
		state.PortOutValidatorWired = h.callbacks.HasPortOutValidator()
		refusals, err := h.callbacks.ListRefusals(r.Context(), connectorID)
		if err != nil {
			h.logger.ErrorContext(r.Context(), "CertificationReadiness: callback refusals read failed", slog.String("error", err.Error()))
			respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "could not read callback refusals")
			return
		}
		state.CallbackRefusedSources = len(refusals)
	}
	// The registered operations are the other half: a gate report that ignored
	// how many operations are actually certified would describe the adapter
	// rather than the connection.
	operations, err := h.capabilityUsecase.List(r.Context(), connectorID)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "CertificationReadiness: operation list failed",
			slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "could not list operations")
		return
	}
	state.WriteOperations, state.WritesWithoutDeadline = writeDeadlineCoverage(operations)
	readiness := nexus.Assess(fixtureDir(nexus.ProviderName), credentialState, state)

	registered, certified := 0, 0
	for _, op := range operations {
		registered++
		if op.CertificationStatus == "CERTIFIED" {
			certified++
		}
	}

	respond(w, http.StatusOK, map[string]any{
		"connector_id":          connectorID,
		"connector_status":      connector.Status,
		"readiness":             readiness,
		"operations_registered": registered,
		"operations_certified":  certified,
		"note": "no gate can be reported PASSED from code. A gate is passed by " +
			"exercising it against the provider and recording evidence against the connection.",
	})
}

// writeDeadlineCoverage counts the registered operations that change Nexus
// state and names those without a completion deadline. An operation the
// catalogue does not know is counted as a write: unknown is not proof it is a
// read, and over-reporting a gap is the safe side.
func writeDeadlineCoverage(ops []domcap.Operation) (writes int, missing []string) {
	for _, op := range ops {
		if entry, ok := nexus.Lookup(op.OperationName); ok && !entry.Mutates() {
			continue
		}
		writes++
		if op.CompletionDeadlineSeconds == nil {
			missing = append(missing, op.OperationName)
		}
	}
	return writes, missing
}
