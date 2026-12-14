package http

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"zoikonex/custmr-lfc-kyc/internal/domain/kyc"
	uckyc "zoikonex/custmr-lfc-kyc/internal/usecase/kyc"
)

// reviewerSpy records the reviewer the handler passes to the usecase. Methods
// it does not override panic through the nil embedded interface, which is the
// point: the decision paths must not reach anything else.
type reviewerSpy struct {
	uckyc.KYCUsecase
	reviewer string
	calls    int
}

func (s *reviewerSpy) ApproveCase(_ context.Context, _, caseID, reviewedBy string, _ int, _ string, _ *time.Time) (*kyc.KYCCase, error) {
	s.calls++
	s.reviewer = reviewedBy
	return &kyc.KYCCase{CaseID: caseID}, nil
}

func (s *reviewerSpy) RejectCase(_ context.Context, _, caseID, reviewedBy, _ string) (*kyc.KYCCase, error) {
	s.calls++
	s.reviewer = reviewedBy
	return &kyc.KYCCase{CaseID: caseID}, nil
}

func (s *reviewerSpy) GetCase(_ context.Context, _, caseID string) (*kyc.KYCCase, error) {
	return &kyc.KYCCase{CaseID: caseID, CreatedAt: time.Now()}, nil
}

func decisionRequest(action string, claims *JWTClaims) *http.Request {
	body := `{"action":"` + action + `","reviewed_by":"compliance_officer_1","risk_score":10,"risk_level":"LOW","reason":"r"}`
	r := httptest.NewRequest(http.MethodPatch, "/v1/kyc/cases/case_1", strings.NewReader(body))
	r.SetPathValue("id", "case_1")
	ctx := context.WithValue(r.Context(), tenantKey{}, "tn_1")
	if claims != nil {
		ctx = context.WithValue(ctx, claimsKey{}, claims)
	}
	return r.WithContext(ctx)
}

func TestKYCDecisionReviewerComesFromTheToken(t *testing.T) {
	for _, action := range []string{"APPROVE", "REJECT"} {
		t.Run(action+" records the token subject, not the body", func(t *testing.T) {
			spy := &reviewerSpy{}
			w := httptest.NewRecorder()
			NewHTTPHandler(spy).UpdateCase(w, decisionRequest(action, &JWTClaims{Sub: "user-42"}))
			if w.Code != http.StatusOK {
				t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
			}
			if spy.reviewer != "user-42" {
				t.Fatalf("expected reviewer from token sub %q, got %q", "user-42", spy.reviewer)
			}
		})
		t.Run(action+" without an authenticated subject is refused", func(t *testing.T) {
			spy := &reviewerSpy{}
			w := httptest.NewRecorder()
			NewHTTPHandler(spy).UpdateCase(w, decisionRequest(action, nil))
			if w.Code != http.StatusUnauthorized {
				t.Fatalf("expected 401, got %d", w.Code)
			}
			if spy.calls != 0 {
				t.Fatalf("decision must not reach the usecase without a reviewer")
			}
		})
	}
}
