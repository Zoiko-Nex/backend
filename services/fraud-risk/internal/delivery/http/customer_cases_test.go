package http

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"zoikonex/fraud-risk/internal/domain/fraudcase"
	fraudcaseUC "zoikonex/fraud-risk/internal/usecase/fraudcase"
)

type customerCases struct{ fraudcaseUC.FraudCaseUsecase }

func (customerCases) ListByCustomer(context.Context, string, string, int) ([]fraudcase.FraudCase, error) {
	return []fraudcase.FraudCase{{ID: "f1", CaseType: "SIM_SWAP_FRAUD", Status: "OPEN", Description: "SUSPICION", RiskLevel: "HIGH"}}, nil
}

func TestCustomerCasesDoNotSayWhatIsSuspected(t *testing.T) {
	w := httptest.NewRecorder()
	(&HTTPHandler{caseUsecase: customerCases{}}).ListCustomerCases(w, httptest.NewRequest("GET", "/v1/customer-records/c/fraud-cases", nil))
	if b := w.Body.String(); w.Code != 200 || !strings.Contains(b, "SIM_SWAP_FRAUD") || strings.Contains(b, "SUSPICION") || strings.Contains(b, "HIGH") {
		t.Errorf("%d %s", w.Code, b)
	}
}
