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
