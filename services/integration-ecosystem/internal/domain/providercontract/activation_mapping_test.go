package providercontract

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

// Issue #230 contract tests. Synthetic values only.

func activateWith(plan, billing string) *SIMActivateRequest {
	return &SIMActivateRequest{
		Subscriber: SubscriberRef{ICCID: "8901260123456789012"}, PlanReference: "prod-a", BillingReference: "bill-a",
		IdempotencyKey: "idem-1", ExpectedProviderPlan: plan, ExpectedProviderBillingCode: billing,
	}
}

func codeOf(err error) ErrorCode {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

func TestSIMActivateExpectedCodesValidation(t *testing.T) {
	ok := map[string][2]string{
		"none":                     {"", ""},
		"both":                     {"PLAN-1", "BILL-1"},
		"DXT0003 is not reserved":  {"DXT0003", "BILL-1"},
		"DXT-prefixed value":       {"PLAN-1", "DXT-OTHER"},
		"DXT00010 is not reserved": {"DXT00010", "BILL-1"},
	}
	for name, c := range ok {
		if err := activateWith(c[0], c[1]).Validate(); err != nil {
			t.Errorf("%s: refused: %v", name, err)
		}
	}
	bad := map[string][2]string{
		"plan only":           {"PLAN-1", ""},
		"billing only":        {"", "BILL-1"},
		"DXT0001":             {"DXT0001", "BILL-1"},
		"DXT0002 lower-case":  {"PLAN-1", "dxt0002"},
		"DXT0001 with spaces": {" DXT0001 ", "BILL-1"},
		"blank plan":          {"   ", "BILL-1"},
		"line break":          {"PLAN-1\n", "BILL-1"},
		"surrounding space":   {" PLAN-1", "BILL-1"},
		"too long":            {strings.Repeat("P", 129), "BILL-1"},
	}
	for name, c := range bad {
		if err := activateWith(c[0], c[1]).Validate(); codeOf(err) != ErrCodeInvalidRequest {
			t.Errorf("%s: want INVALID_REQUEST, got %v", name, err)
		}
	}
}

func TestMappingCheckValidation(t *testing.T) {
	valid := SIMActivationMappingCheck{PlanReference: "prod-a", BillingReference: "bill-a", ExpectedProviderPlan: "PLAN-1", ExpectedProviderBillingCode: "BILL-1"}
	if err := valid.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(c *SIMActivationMappingCheck){
		"no plan reference":     func(c *SIMActivationMappingCheck) { c.PlanReference = "" },
		"no billing reference":  func(c *SIMActivationMappingCheck) { c.BillingReference = " " },
		"no expected codes":     func(c *SIMActivationMappingCheck) { c.ExpectedProviderPlan, c.ExpectedProviderBillingCode = "", "" },
		"no expected billing":   func(c *SIMActivationMappingCheck) { c.ExpectedProviderBillingCode = "" },
		"DXT0001 reference":     func(c *SIMActivationMappingCheck) { c.PlanReference = "DXT0001" },
		"DXT0002 expected code": func(c *SIMActivationMappingCheck) { c.ExpectedProviderBillingCode = "DXT0002" },
	} {
		c := valid
		mutate(&c)
		if codeOf(c.Validate()) != ErrCodeInvalidRequest {
			t.Errorf("%s: accepted", name)
		}
	}
	c := valid
	c.PlanReference = "DXT0003"
	if err := c.Validate(); err != nil {
		t.Errorf("DXT0003 is not a reserved SKU: %v", err)
	}
}

func TestCompareExpectedCodes(t *testing.T) {
	nexus := &SIMActivationResolution{ProviderPlan: "PLAN-1", ProviderBillingCode: "BILL-1", BillingCodeProductSpecific: true}
	cases := []struct {
		name, plan, billing string
		res                 *SIMActivationResolution
		want                string
		fields              []string
	}{
		{"match", "PLAN-1", "BILL-1", nexus, MappingMatch, []string{}},
		{"plan", "PLAN-2", "BILL-1", nexus, MappingMismatch, []string{MismatchFieldPlan}},
		{"billing", "PLAN-1", "BILL-2", nexus, MappingMismatch, []string{MismatchFieldBillingCode}},
		{"both", "PLAN-2", "BILL-2", nexus, MappingMismatch, []string{MismatchFieldPlan, MismatchFieldBillingCode}},
		{"nil", "PLAN-1", "BILL-1", nil, MappingUnmapped, []string{}},
		{"transatel match", "PLAN-1", "BILL-1", &SIMActivationResolution{ProviderPlan: "PLAN-1"}, MappingBillingUnverifiable, []string{}},
		{"transatel plan", "PLAN-2", "BILL-1", &SIMActivationResolution{ProviderPlan: "PLAN-1"}, MappingBillingUnverifiable, []string{MismatchFieldPlan}},
	}
	for _, c := range cases {
		got, fields := CompareExpectedCodes(c.res, c.plan, c.billing)
		if got != c.want || !reflect.DeepEqual(fields, c.fields) {
			t.Errorf("%s: got %s %v, want %s %v", c.name, got, fields, c.want, c.fields)
		}
	}
}

func TestVerifyExpectedCodes(t *testing.T) {
	nexus := &SIMActivationResolution{ProviderPlan: "PLAN-1", ProviderBillingCode: "BILL-1", BillingCodeProductSpecific: true}
	if err := VerifyExpectedCodes(nexus, activateWith("", "")); err != nil {
		t.Fatalf("no expected codes: %v", err)
	}
	if err := VerifyExpectedCodes(nexus, activateWith("PLAN-1", "BILL-1")); err != nil {
		t.Fatalf("match: %v", err)
	}
	var e *Error
	if err := VerifyExpectedCodes(nexus, activateWith("PLAN-1", "BILL-9")); !errors.As(err, &e) ||
		e.Code != ErrCodeInvalidRequest || e.Reason != ReasonProviderCodeMismatch || e.Retryable {
		t.Fatalf("mismatch: %v", err)
	}
	if strings.Contains(e.Message, "BILL-1") || strings.Contains(e.Message, "BILL-9") {
		t.Fatalf("refusal names a code: %s", e.Message)
	}
	if err := VerifyExpectedCodes(&SIMActivationResolution{ProviderPlan: "PLAN-1"}, activateWith("PLAN-1", "BILL-1")); !errors.As(err, &e) ||
		e.Reason != ReasonBillingCodeUnverifiable {
		t.Fatalf("not product-specific: %v", err)
	}
}
