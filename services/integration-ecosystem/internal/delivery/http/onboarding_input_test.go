package http

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	dom "zoikonex/integration-ecosystem/internal/domain/onboarding"
	onboardingUC "zoikonex/integration-ecosystem/internal/usecase/onboarding"
)

// onboardingSpy records what reached the usecase. Methods not overridden panic
// through the nil embedded interface, so a test fails loudly if the handler
// calls something it should not.
type onboardingSpy struct {
	onboardingUC.Usecase
	decisions   []string
	submissions []onboardingUC.SubmitCredentialRequest
}

func (s *onboardingSpy) Approve(_ context.Context, _, _, _, decision, _ string) (*dom.Activation, error) {
	s.decisions = append(s.decisions, decision)
	return &dom.Activation{ActivationID: "a"}, nil
}

func (s *onboardingSpy) SubmitCredential(_ context.Context, req onboardingUC.SubmitCredentialRequest) (*dom.Credential, error) {
	s.submissions = append(s.submissions, req)
	return &dom.Credential{CredentialID: "c"}, nil
}

func onboardingHandler(spy *onboardingSpy) *HTTPHandler {
	return &HTTPHandler{onboardingUsecase: spy, logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
}

// An approval is a signature: it is never inferred from an empty field.
func TestApprovalRequiresAnExplicitDecision(t *testing.T) {
	spy := &onboardingSpy{}
	h := onboardingHandler(spy)
	for body, want := range map[string]int{
		`{"role":"OPERATIONAL"}`:                       http.StatusBadRequest,
		`{"role":"OPERATIONAL","decision":""}`:         http.StatusBadRequest,
		`{"role":"OPERATIONAL","decision":"approved"}`: http.StatusBadRequest,
		`{"role":"OPERATIONAL","decision":"MAYBE"}`:    http.StatusBadRequest,
		`{"role":"OPERATIONAL","decision":"APPROVED"}`: http.StatusOK,
		`{"role":"OPERATIONAL","decision":"REJECTED"}`: http.StatusOK,
	} {
		req := httptest.NewRequest(http.MethodPost, "/v1/activations/a/approvals", strings.NewReader(body))
		req.SetPathValue("id", "a")
		rec := httptest.NewRecorder()
		h.ApproveActivation(rec, req)
		if rec.Code != want {
			t.Errorf("%s: %d, want %d (%s)", body, rec.Code, want, rec.Body.String())
		}
	}
	for _, d := range spy.decisions {
		if d != "APPROVED" && d != "REJECTED" {
			t.Errorf("usecase received decision %q", d)
		}
	}
	if len(spy.decisions) != 2 {
		t.Errorf("usecase reached %d times, want 2: %v", len(spy.decisions), spy.decisions)
	}
}

// Which environment a credential authenticates to is the caller's statement;
// an absent one must not become PRODUCTION.
func TestCredentialRequiresAnEnvironment(t *testing.T) {
	spy := &onboardingSpy{}
	h := onboardingHandler(spy)
	for body, want := range map[string]int{
		`{"credential_type":"API_KEY","value":"k"}`:                            http.StatusBadRequest,
		`{"environment":"  ","credential_type":"API_KEY","value":"k"}`:         http.StatusBadRequest,
		`{"environment":"PRODUCTION","credential_type":"API_KEY","value":"k"}`: http.StatusCreated,
	} {
		req := httptest.NewRequest(http.MethodPost, "/v1/connectors/c/credentials", strings.NewReader(body))
		req.SetPathValue("id", "c")
		rec := httptest.NewRecorder()
		h.SubmitCredential(rec, req)
		if rec.Code != want {
			t.Errorf("%s: %d, want %d (%s)", body, rec.Code, want, rec.Body.String())
		}
	}
	if len(spy.submissions) != 1 {
		t.Errorf("usecase reached %d times, want 1", len(spy.submissions))
	}
}
