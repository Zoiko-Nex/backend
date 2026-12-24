package linealert

import (
	"errors"
	"strings"
	"testing"
)

func validSettings() Settings {
	return Settings{ServiceGrade: "SG1", Language: "ENGL",
		PortOutMessage:   "A request to move your number ending {last4} to another carrier was received.",
		SIMChangeMessage: "A request to change the SIM of your number ending {last4} was received."}
}

func TestUnitSettingsValidate(t *testing.T) {
	cases := map[string]func(*Settings){
		"no service grade":      func(s *Settings) { s.ServiceGrade = " " },
		"no language":           func(s *Settings) { s.Language = "" },
		"no port-out text":      func(s *Settings) { s.PortOutMessage = "" },
		"text without the line": func(s *Settings) { s.SIMChangeMessage = "Your SIM is changing." },
		"other placeholder":     func(s *Settings) { s.PortOutMessage = "Hi {name}, line {last4}" },
		"too long":              func(s *Settings) { s.PortOutMessage = strings.Repeat("x", MaxMessageRunes) + "{last4}" },
	}
	for name, mutate := range cases {
		s := validSettings()
		mutate(&s)
		if err := s.Validate(); !errors.Is(err, ErrInvalidSettings) {
			t.Errorf("%s: got %v", name, err)
		}
	}
	s := validSettings()
	if err := s.Validate(); err != nil {
		t.Fatalf("valid settings refused: %v", err)
	}
}

func TestUnitMessageShowsOnlyTheLastFourDigits(t *testing.T) {
	s := validSettings()
	msg, err := s.Message(TypeSIMChange, Last4("+1 (646) 555-0100"))
	if err != nil || !strings.Contains(msg, "ending 0100") || strings.Contains(msg, "{") {
		t.Fatalf("message %q err %v", msg, err)
	}
	if _, err := s.Message("OTHER", "0100"); !errors.Is(err, ErrInvalidType) {
		t.Fatalf("unknown type: %v", err)
	}
	if Last4("12") != "" {
		t.Fatal("a short number has no last four")
	}
}

func TestEmailSettingsValidate(t *testing.T) {
	ok := func() EmailSettings {
		return EmailSettings{PortOutSubject: "Port-out request", PortOutBody: "Your number ending {last4}.",
			SIMChangeSubject: "SIM change request", SIMChangeBody: "Your number ending {last4}."}
	}
	good := ok()
	if err := good.Validate(); err != nil {
		t.Fatalf("valid settings refused: %v", err)
	}
	for name, change := range map[string]func(*EmailSettings){
		"empty subject":        func(s *EmailSettings) { s.PortOutSubject = " " },
		"subject on two lines": func(s *EmailSettings) { s.SIMChangeSubject = "a\nb" },
		"body without last4":   func(s *EmailSettings) { s.PortOutBody = "Your number." },
		"other placeholder":    func(s *EmailSettings) { s.SIMChangeBody = "{name}, number {last4}" },
		"body too long":        func(s *EmailSettings) { s.PortOutBody = strings.Repeat("x", MaxEmailBodyRunes) + "{last4}" },
	} {
		s := ok()
		change(&s)
		if err := s.Validate(); !errors.Is(err, ErrInvalidSettings) {
			t.Errorf("%s: err = %v, want ErrInvalidSettings", name, err)
		}
	}
	subject, body, err := good.Email(TypeSIMChange, "0100")
	if err != nil || subject != "SIM change request" || body != "Your number ending 0100." {
		t.Fatalf("Email = %q %q %v", subject, body, err)
	}
	if MaskEmail("owner@example.com") != "o***@example.com" || MaskEmail("bad") != "***" {
		t.Fatal("MaskEmail")
	}
}
