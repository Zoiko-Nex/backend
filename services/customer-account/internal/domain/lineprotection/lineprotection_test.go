package lineprotection

import "testing"

func plainMatch(hash, pin string) bool { return hash == "hash:"+pin }

func line() *Line {
	return &Line{
		Protection:    Protection{ProtectionID: "p1", PINHash: "hash:482913"},
		AccountNumber: "ZM-100045",
		AccountStatus: "ACTIVE",
		PostalCode:    "10001-2233",
	}
}

func goodRequest() PortOutRequest {
	return PortOutRequest{MSISDN: "6465550100", AccountNumber: "zm-100045", PIN: "482913", ZIP: "10001"}
}

func TestUnitDecidePortOut(t *testing.T) {
	cases := []struct {
		name     string
		req      func(*PortOutRequest)
		line     func(*Line) *Line
		failures int
		code     string
		reason   string
		review   string
	}{
		{name: "all details match", code: CodeApproved, reason: ReasonApproved, review: ReviewNone},
		{name: "number not held is held for an agent", line: func(*Line) *Line { return nil },
			code: CodeHold, reason: ReasonUnknownNumber, review: ReviewOpen},
		{name: "line with no PIN is held, never released", line: func(l *Line) *Line { l.Protection.PINHash = ""; return l },
			code: CodeHold, reason: ReasonNoPIN, review: ReviewOpen},
		{name: "lock wins over correct details", line: func(l *Line) *Line { l.Protection.PortOutLocked = true; return l },
			code: CodePortProtected, reason: ReasonLocked, review: ReviewNone},
		{name: "closed account", line: func(l *Line) *Line { l.AccountStatus = "CLOSED"; return l },
			code: CodeNotActive, reason: ReasonAccountClosed, review: ReviewNone},
		{name: "wrong account number", req: func(r *PortOutRequest) { r.AccountNumber = "ZM-1" },
			code: CodeAccountNumber, reason: ReasonAccountMismatch, review: ReviewNone},
		{name: "wrong PIN", req: func(r *PortOutRequest) { r.PIN = "111222" },
			code: CodePIN, reason: ReasonPINMismatch, review: ReviewNone},
		{name: "missing PIN", req: func(r *PortOutRequest) { r.PIN = "" },
			code: CodePIN, reason: ReasonPINMismatch, review: ReviewNone},
		{name: "wrong ZIP", req: func(r *PortOutRequest) { r.ZIP = "94105" },
			code: CodeZIP, reason: ReasonZIPMismatch, review: ReviewNone},
		{name: "missing ZIP when we hold one", req: func(r *PortOutRequest) { r.ZIP = "" },
			code: CodeZIP, reason: ReasonZIPMismatch, review: ReviewNone},
		{name: "ZIP+4 from the carrier matches", req: func(r *PortOutRequest) { r.ZIP = "10001-9999" },
			code: CodeApproved, reason: ReasonApproved, review: ReviewNone},
		{name: "no ZIP on file is not checked", line: func(l *Line) *Line { l.PostalCode = ""; return l },
			req: func(r *PortOutRequest) { r.ZIP = "" }, code: CodeApproved, reason: ReasonApproved, review: ReviewNone},
		{name: "too many failures holds even with correct details", failures: MaxFailedAttempts,
			code: CodeHold, reason: ReasonTooManyFailures, review: ReviewOpen},
		{name: "lock checked before failure limit", failures: MaxFailedAttempts,
			line: func(l *Line) *Line { l.Protection.PortOutLocked = true; return l },
			code: CodePortProtected, reason: ReasonLocked, review: ReviewNone},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			req, l := goodRequest(), line()
			if c.req != nil {
				c.req(&req)
			}
			if c.line != nil {
				l = c.line(l)
			}
			d := DecidePortOut(req, l, c.failures, plainMatch)
			if d.Code != c.code || d.Reason != c.reason || d.Review != c.review {
				t.Fatalf("got %+v, want %s/%s/%s", d, c.code, c.reason, c.review)
			}
		})
	}
}

func TestUnitNormalizeMSISDN(t *testing.T) {
	ok := map[string]string{"6465550100": "6465550100", "+1 (646) 555-0100": "6465550100", "16465550100": "6465550100"}
	for in, want := range ok {
		if got, err := NormalizeMSISDN(in); err != nil || got != want {
			t.Fatalf("%q: got %q, %v", in, got, err)
		}
	}
	for _, in := range []string{"", "555-0100", "26465550100", "646555010x"} {
		if _, err := NormalizeMSISDN(in); err == nil {
			t.Fatalf("%q: want error", in)
		}
	}
}

func TestUnitValidatePIN(t *testing.T) {
	for _, ok := range []string{"4829", "482913", "123456789012345"} {
		if err := ValidatePIN(ok); err != nil {
			t.Fatalf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "123", "0000", "12a4", "1234567890123456"} {
		if ValidatePIN(bad) == nil {
			t.Fatalf("%q: want error", bad)
		}
	}
}

func TestUnitMaskMSISDN(t *testing.T) {
	if got := MaskMSISDN("6465550100"); got != "******0100" {
		t.Fatal(got)
	}
}

func TestUnitOnlyCredentialRefusalsCountAsFailures(t *testing.T) {
	for _, r := range []string{ReasonAccountMismatch, ReasonPINMismatch, ReasonZIPMismatch} {
		if !IsCredentialFailure(r) {
			t.Fatal(r)
		}
	}
	for _, r := range []string{ReasonApproved, ReasonLocked, ReasonUnknownNumber, ReasonNoPIN} {
		if IsCredentialFailure(r) {
			t.Fatal(r)
		}
	}
}

func TestUnitDecideSIMChange(t *testing.T) {
	cases := []struct {
		name   string
		line   func(*Line) *Line
		code   string
		reason string
		review string
	}{
		{"unlocked line", nil, AnswerAllowed, ReasonApproved, ReviewNone},
		{"port-out lock alone does not block a SIM change", func(l *Line) *Line { l.Protection.PortOutLocked = true; return l },
			AnswerAllowed, ReasonApproved, ReviewNone},
		{"SIM-change lock", func(l *Line) *Line { l.Protection.SIMChangeLocked = true; return l },
			AnswerDenied, ReasonSIMLocked, ReviewNone},
		{"closed account", func(l *Line) *Line { l.AccountStatus = "CLOSED"; return l },
			AnswerDenied, ReasonAccountClosed, ReviewNone},
		{"line not held cannot be shown unlocked", func(*Line) *Line { return nil },
			AnswerDenied, ReasonNotRegistered, ReviewOpen},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			l := line()
			if c.line != nil {
				l = c.line(l)
			}
			d := DecideSIMChange(l)
			if d.Code != c.code || d.Reason != c.reason || d.Review != c.review {
				t.Fatalf("got %+v", d)
			}
		})
	}
}

func TestUnitSIMChangeLockDoesNotBlockAPortOut(t *testing.T) {
	l := line()
	l.Protection.SIMChangeLocked = true
	if d := DecidePortOut(goodRequest(), l, 0, plainMatch); d.Code != CodeApproved {
		t.Fatalf("got %+v", d)
	}
}

// 47 CFR 64.6402(k), (l): a pending separation locks the whole account except
// for the changes it needs itself, which pass the customer's own lock too but
// never the credential checks.
func TestUnitSeparationLockAndItsExceptions(t *testing.T) {
	cases := []struct {
		name               string
		ownLock            bool
		sep                Separation
		portCode, portWhy  string
		simCode, simReason string
	}{
		{"account locked", false, Separation{AccountLocked: true}, CodePortProtected, ReasonAccountLocked, AnswerDenied, ReasonAccountLocked},
		{"own lock named first", true, Separation{AccountLocked: true}, CodePortProtected, ReasonLocked, AnswerDenied, ReasonSIMLocked},
		{"port-out is part of the separation", true, Separation{AccountLocked: true, PortOutRequested: true}, CodeApproved, ReasonApproved, AnswerDenied, ReasonSIMLocked},
		{"SIM change is part of the separation", true, Separation{AccountLocked: true, SIMChangeRequested: true}, CodePortProtected, ReasonLocked, AnswerAllowed, ReasonApproved},
	}
	for _, c := range cases {
		l := line()
		l.Protection.PortOutLocked, l.Protection.SIMChangeLocked, l.Separation = c.ownLock, c.ownLock, c.sep
		if d := DecidePortOut(goodRequest(), l, 0, plainMatch); d.Code != c.portCode || d.Reason != c.portWhy {
			t.Errorf("%s: port-out %+v", c.name, d)
		}
		if d := DecideSIMChange(l); d.Code != c.simCode || d.Reason != c.simReason {
			t.Errorf("%s: SIM change %+v", c.name, d)
		}
	}
	l := line()
	l.Separation = Separation{AccountLocked: true, PortOutRequested: true}
	wrong := goodRequest()
	wrong.PIN = "111222"
	if d := DecidePortOut(wrong, l, 0, plainMatch); d.Code != CodePIN {
		t.Errorf("a separation port-out with a wrong PIN: %+v", d)
	}
}

// 47 CFR 64.6402(k): only the account lock refuses a cancellation, except one
// the separation itself needs.
func TestUnitDecideCancellation(t *testing.T) {
	with := func(change func(*Line)) *Line { l := line(); change(l); return l }
	cases := []struct {
		name         string
		line         *Line
		anyLocked    bool
		code, reason string
		review       string
	}{
		{"nothing locked", line(), false, AnswerAllowed, ReasonApproved, ReviewNone},
		{"another account is locked", line(), true, AnswerAllowed, ReasonApproved, ReviewNone},
		{"the customer's own locks are about other changes", with(func(l *Line) {
			l.Protection.PortOutLocked, l.Protection.SIMChangeLocked = true, true
		}), false, AnswerAllowed, ReasonApproved, ReviewNone},
		{"account locked", with(func(l *Line) { l.Separation.AccountLocked = true }), true, AnswerDenied, ReasonAccountLocked, ReviewNone},
		{"another change is part of the separation", with(func(l *Line) {
			l.Separation = Separation{AccountLocked: true, SIMChangeRequested: true, PortOutRequested: true}
		}), true, AnswerDenied, ReasonAccountLocked, ReviewNone},
		{"the cancellation is part of the separation", with(func(l *Line) {
			l.Separation = Separation{AccountLocked: true, CancellationRequested: true}
		}), true, AnswerAllowed, ReasonApproved, ReviewNone},
		{"line of a closed account", with(func(l *Line) { l.AccountStatus = "CLOSED" }), false, AnswerAllowed, ReasonApproved, ReviewNone},
		{"unregistered, nothing locked", nil, false, AnswerAllowed, ReasonApproved, ReviewNone},
		{"unregistered while an account is locked", nil, true, AnswerDenied, ReasonNotRegistered, ReviewOpen},
	}
	for _, c := range cases {
		if d := DecideCancellation(c.line, c.anyLocked); d.Code != c.code || d.Reason != c.reason || d.Review != c.review {
			t.Errorf("%s: %+v", c.name, d)
		}
	}
}
