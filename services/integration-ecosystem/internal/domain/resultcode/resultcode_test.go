package resultcode

import (
	"errors"
	"testing"
)

func boolPtr(b bool) *bool { return &b }

// registry is a small slice of the real MVNOC/T-Mobile taxonomy, enough to cover
// every class and the message-match case.
func registry() map[string][]Entry {
	rows := []Entry{
		{Code: "100", CodeFamily: "NEXUS", Severity: SeverityInfo, Class: ClassSuccess, Message: "Success"},
		{Code: "105", CodeFamily: "NEXUS", Severity: SeverityError, Class: ClassBusinessRejection, Message: "subscriber is not valid"},
		{Code: "GENS-0013", CodeFamily: "CARRIER", Severity: SeverityError, Class: ClassBusinessRejection,
			Message: "Invalid MSISDN", ActionToFix: "Verify the MSISDN", ProviderResubmittable: boolPtr(true)},
		{Code: "GENS-0250", CodeFamily: "CARRIER", Severity: SeverityError, Class: ClassNotFound, Message: "Subscriber not found"},
		{Code: "GENS-0054", CodeFamily: "CARRIER", Severity: SeverityError, Class: ClassInProgressConflict,
			Message: "Already a transaction is in progress for the SIM/MSISDN"},
		{Code: "GENS-0456", CodeFamily: "CARRIER", Severity: SeverityError, Class: ClassRateLimited,
			Message: "Due to high volume, please wait a few minutes and try again."},
		{Code: "GENS-0403", CodeFamily: "CARRIER", Severity: SeverityError, Class: ClassTransient, Message: "T-Mobile System Timed out. Please Retry"},
		{Code: "GENS-0292", CodeFamily: "CARRIER", Severity: SeverityError, Class: ClassProviderFault,
			Message: "Error provisioning to IN", RequiresEscalation: true},
		{Code: "GENS-0268", CodeFamily: "CARRIER", Severity: SeverityWarning, Class: ClassSuccess,
			Message: "Valid Brand value is not provided, Default brand is set to subscriber"},
		// GENS-0322: one code, two meanings, told apart by message.
		{Code: "GENS-0322", CodeFamily: "CARRIER", Severity: SeverityError, Class: ClassBusinessRejection,
			Message: "Product cannot be added as it is not compatible with the base product"},
		{Code: "GENS-0322", MessageMatch: "is auto added", CodeFamily: "CARRIER", Severity: SeverityWarning, Class: ClassSuccess,
			Message: "SLO is auto added"},
	}
	out := map[string][]Entry{}
	for _, r := range rows {
		r.IsActive = true
		r.SourceDocument = "test"
		out[r.Code] = append(out[r.Code], r)
	}
	return out
}

func lookupFrom(reg map[string][]Entry) Lookup {
	return func(code string) ([]Entry, error) { return reg[code], nil }
}

func TestInterpret(t *testing.T) {
	reg := registry()
	lookup := lookupFrom(reg)

	cases := []struct {
		name      string
		status    int
		results   []Result
		mutates   bool
		outcome   string
		class     Class
		code      string
		retryable bool
		warnings  int
	}{
		{"100 success on a write", 200, []Result{{Code: "100"}}, true, OutcomeSuccess, ClassSuccess, "100", false, 0},
		{"100 in progress is pending, not success", 200, []Result{{Code: "100", Pending: true}}, true, OutcomePending, ClassPending, "100", false, 0},
		{"200 carrying a GENS refusal is a rejection", 200, []Result{{Code: "GENS-0013", Message: "Invalid MSISDN"}}, true,
			OutcomeProviderRejected, ClassBusinessRejection, "GENS-0013", false, 0},
		{"the observed 105", 200, []Result{{Code: "105"}}, false, OutcomeProviderRejected, ClassBusinessRejection, "105", false, 0},
		{"not found", 200, []Result{{Code: "GENS-0250"}}, false, OutcomeProviderRejected, ClassNotFound, "GENS-0250", false, 0},
		{"warning only is success with a warning", 200,
			[]Result{{Code: "100"}, {Code: "GENS-0268", Message: "Valid Brand value is not provided"}}, true,
			OutcomeSuccess, ClassSuccess, "100", false, 1},
		{"a warning never masks a refusal", 200,
			[]Result{{Code: "GENS-0268"}, {Code: "GENS-0013"}}, true,
			OutcomeProviderRejected, ClassBusinessRejection, "GENS-0013", false, 1},
		{"GENS-0322 auto-add message is a warning", 200,
			[]Result{{Code: "GENS-0322", Message: "SLO is auto added for WFC"}}, true, OutcomeSuccess, ClassSuccess, "GENS-0322", false, 1},
		{"GENS-0322 incompatible product is an error", 200,
			[]Result{{Code: "GENS-0322", Message: "Product cannot be added as it is not compatible with the base product"}}, true,
			OutcomeProviderRejected, ClassBusinessRejection, "GENS-0322", false, 0},
		{"unmapped code on a write is outcome unknown", 200, []Result{{Code: "GENS-9999"}}, true, OutcomeOutcomeUnknown, ClassUnmapped, "GENS-9999", false, 0},
		{"unmapped code on a read is a provider error", 200, []Result{{Code: "GENS-9999"}}, false, OutcomeProviderError, ClassUnmapped, "GENS-9999", false, 0},
		{"provider timeout on a write is outcome unknown", 200, []Result{{Code: "GENS-0403"}}, true, OutcomeOutcomeUnknown, ClassTransient, "GENS-0403", false, 0},
		{"provider timeout on a read is retryable", 200, []Result{{Code: "GENS-0403"}}, false, OutcomeProviderError, ClassTransient, "GENS-0403", true, 0},
		{"in-progress conflict on a write is refused, not retried", 200, []Result{{Code: "GENS-0054"}}, true,
			OutcomeProviderRejected, ClassInProgressConflict, "GENS-0054", false, 0},
		{"quota on a read is retryable", 200, []Result{{Code: "GENS-0456"}}, false, OutcomeProviderRejected, ClassRateLimited, "GENS-0456", true, 0},
		{"provider fault on a write is outcome unknown", 200, []Result{{Code: "GENS-0292"}}, true, OutcomeOutcomeUnknown, ClassProviderFault, "GENS-0292", false, 0},
		{"5xx on a write is outcome unknown", 502, nil, true, OutcomeOutcomeUnknown, ClassTransient, "", false, 0},
		{"5xx on a read is retryable", 503, nil, false, OutcomeProviderError, ClassTransient, "", true, 0},
		{"401 is an auth failure, never retried", 401, nil, false, OutcomeProviderRejected, ClassAuthFailure, "", false, 0},
		{"2xx with no result is success (documented assumption)", 200, nil, true, OutcomeSuccess, ClassSuccess, "", false, 0},
		{"4xx with no result is a rejection", 400, nil, true, OutcomeProviderRejected, ClassBusinessRejection, "", false, 0},
		{"empty code element is unmapped", 200, []Result{{Code: " "}}, true, OutcomeOutcomeUnknown, ClassUnmapped, "", false, 0},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Interpret(tc.status, tc.results, tc.mutates, lookup)
			if got.Outcome != tc.outcome || got.Class != tc.class || got.Code != tc.code ||
				got.Retryable != tc.retryable || len(got.WarningCodes) != tc.warnings {
				t.Fatalf("got outcome=%s class=%s code=%q retryable=%v warnings=%v; want %s %s %q %v %d",
					got.Outcome, got.Class, got.Code, got.Retryable, got.WarningCodes,
					tc.outcome, tc.class, tc.code, tc.retryable, tc.warnings)
			}
		})
	}
}

func TestInterpretCarriesOperatorGuidance(t *testing.T) {
	got := Interpret(200, []Result{{Code: "GENS-0013"}}, true, lookupFrom(registry()))
	if got.ActionToFix != "Verify the MSISDN" {
		t.Fatalf("action to fix = %q", got.ActionToFix)
	}
	if got.Message != "Invalid MSISDN" {
		t.Fatalf("message should fall back to the registry's when the provider sent none, got %q", got.Message)
	}

	got = Interpret(200, []Result{{Code: "GENS-0292"}}, true, lookupFrom(registry()))
	if !got.RequiresEscalation {
		t.Fatal("a provider fault the carrier says to escalate must be flagged")
	}
}

func TestInterpretLookupErrorIsUnmapped(t *testing.T) {
	failing := func(string) ([]Entry, error) { return nil, errors.New("db down") }
	got := Interpret(200, []Result{{Code: "100"}}, true, failing)
	if got.Outcome != OutcomeOutcomeUnknown {
		t.Fatalf("a write whose code cannot be looked up must be OUTCOME_UNKNOWN, got %s", got.Outcome)
	}
}

func TestInactiveRowsAreIgnored(t *testing.T) {
	rows := []Entry{{Code: "105", Class: ClassBusinessRejection, IsActive: false}}
	if Select(rows, "") != nil {
		t.Fatal("an inactive row must not classify anything")
	}
}

func TestValidateBatch(t *testing.T) {
	valid := Entry{Code: "GENS-0013", CodeFamily: "carrier", Severity: "error", Class: "business_rejection",
		Message: "Invalid MSISDN", SourceDocument: "MVNOC GENS table"}

	if err := ValidateBatch([]Entry{valid}); err != nil {
		t.Fatalf("valid row refused: %v", err)
	}

	cases := map[string]struct {
		mutate func(*Entry)
		want   error
	}{
		"missing message":            {func(e *Entry) { e.Message = "" }, ErrIncomplete},
		"missing source":             {func(e *Entry) { e.SourceDocument = "" }, ErrIncomplete},
		"unknown class":              {func(e *Entry) { e.Class = "MAYBE" }, ErrInvalidClass},
		"derived class not storable": {func(e *Entry) { e.Class = ClassUnmapped }, ErrInvalidClass},
		"bad severity":               {func(e *Entry) { e.Severity = "FATAL" }, ErrInvalidSeverity},
		"warning that refuses":       {func(e *Entry) { e.Severity = SeverityWarning }, ErrWarningNotSuccess},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			e := valid
			tc.mutate(&e)
			err := ValidateBatch([]Entry{e})
			if !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
			var rowErr *RowError
			if !errors.As(err, &rowErr) || rowErr.Index != 0 {
				t.Fatalf("error should locate the row: %v", err)
			}
		})
	}

	if err := ValidateBatch(nil); !errors.Is(err, ErrEmptyImport) {
		t.Fatalf("empty import: got %v", err)
	}

	dup := valid
	dup.Code = " GENS-0013 " // normalises to the same key
	if err := ValidateBatch([]Entry{valid, dup}); !errors.Is(err, ErrDuplicateInBatch) {
		t.Fatalf("duplicate: got %v", err)
	}

	withMatch := valid
	withMatch.MessageMatch = "auto added"
	withMatch.Severity = SeverityWarning
	withMatch.Class = ClassSuccess
	if err := ValidateBatch([]Entry{valid, withMatch}); err != nil {
		t.Fatalf("a message-specific row beside the default must be allowed: %v", err)
	}
}

func TestErrorStatusIsNeverSuccess(t *testing.T) {
	ok := func(string) ([]Entry, error) {
		return []Entry{{Code: "00", Class: ClassSuccess, Severity: SeverityInfo, IsActive: true}}, nil
	}
	if got := Interpret(400, []Result{{Code: "00"}}, true, ok); got.Class != ClassUnmapped {
		t.Fatalf("HTTP 400 with a success code read as %s", got.Class)
	}
	if got := Interpret(200, []Result{{Code: "00"}}, true, ok); got.Class != ClassSuccess {
		t.Fatalf("HTTP 200 with a success code read as %s", got.Class)
	}
}
