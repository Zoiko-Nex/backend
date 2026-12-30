package message

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func good() Template {
	return Template{BrandID: "b", CreatedBy: "a", Kind: PaymentWarning, Locale: "en-US", Subject: "{{brand_name}}: bill {{invoice_number}} is unpaid",
		Body: "We have not received {{amount_due}}.\n\nWe may suspend your line on {{ suspend_on }}."}
}

func TestWordingMustGiveEveryFact(t *testing.T) {
	ok := good()
	if err := ok.Check(); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*Template){
		"no brand name":   func(t *Template) { t.Subject = "Bill {{invoice_number}}" },
		"no date":         func(t *Template) { t.Body = "We have not received {{amount_due}}." },
		"unknown field":   func(t *Template) { t.Body += " {{cancel_on}}" },
		"broken field":    func(t *Template) { t.Body += " {{amount_due" },
		"capital letters": func(t *Template) { t.Body += " {{Amount}}" },
		"two-line title":  func(t *Template) { t.Subject += "\nBcc: x@example.test" },
		"unknown kind":    func(t *Template) { t.Kind = "MARKETING" },
		"bad locale":      func(t *Template) { t.Locale = "english" },
	} {
		w := good()
		change(&w)
		if err := w.Check(); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestFillReadsWellAndEscapes(t *testing.T) {
	k, _ := KindOf(PaymentWarning)
	f := Example()
	f.InvoiceNumber = "{{amount_due}} <b>"
	v, err := f.Values(k, "en-US", "Brand")
	if err != nil {
		t.Fatal(err)
	}
	w := good()
	x := w.Fill(v)
	if x.Subject != "Brand: bill {{amount_due}} <b> is unpaid" || x.Body != "We have not received USD 25.00.\n\nWe may suspend your line on January 8, 2027." {
		t.Errorf("%q", x)
	}
	if h := (Text{Body: "a <b>\nc\n\nd"}).HTML(); h != "<p>a &lt;b&gt;<br>c</p><p>d</p>" {
		t.Errorf("html %q", h)
	}
	for locale, want := range map[string]string{"en-GB": "8 January 2027", "fr-FR": "2027-01-08"} {
		if d, _ := day("2027-01-08", locale); d != want {
			t.Errorf("%s: %q", locale, d)
		}
	}
	f.SuspendOn = ""
	if _, err := f.Values(k, "en-US", "Brand"); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "suspend_on") {
		t.Errorf("a message with a gap: %v", err)
	}
}

func TestEveryKindCanBeFilledFromTheExample(t *testing.T) {
	for _, k := range Kinds {
		if v, err := Example().Values(k, "en-US", "Brand"); err != nil || len(v) != len(k.Fields) {
			t.Errorf("%s: %v %v", k.Code, v, err)
		}
	}
}

func TestRetriesEnd(t *testing.T) {
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	m := Message{}
	for i := range len(waits) {
		m.Attempts = i + 1
		if a := m.Outcome(Retry, "x", now); a.Outcome != Retry || m.Status != Queued || !m.NextAttempt.Equal(now.Add(waits[i])) {
			t.Fatalf("try %d: %+v %+v", i+1, a, m)
		}
	}
	m.Attempts++
	if a := m.Outcome(Retry, "x", now); a.Outcome != Failed || m.Status != Failed || m.Reason != "x" {
		t.Fatalf("last try: %+v %+v", a, m)
	}
}

// Safety first, and it never says more than "under review".
func TestStopOrder(t *testing.T) {
	for want, target := range map[string]Target{
		UnderReview:     {Withheld: true, Erased: true},
		Erased:          {Erased: true},
		NoVerifiedEmail: {},
		"":              {EmailToken: "t"},
	} {
		if got := target.Stop(); got != want {
			t.Errorf("%+v: %q, want %q", target, got, want)
		}
	}
}
