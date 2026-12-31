package billpdf

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/billing"
)

func sample(lines int) *Bill {
	d := time.Date(2027, 2, 1, 0, 0, 0, 0, time.UTC)
	b := &Bill{BrandName: "Example Mobile", LegalName: "Example Mobile Inc.", Address: "1 Example Street\nExampletown, NY 00000",
		SupportPhone: "555-0100", SupportEmail: "help@example.com", Number: "INV-202702-0001", Account: "3b0f8f0e-0000-4000-8000-000000000001",
		Language: "en", Currency: "USD", Jurisdiction: "US-NY", IssueDate: &d, DueDate: &d, Made: d}
	for i := 0; i < lines; i++ {
		b.Lines = append(b.Lines,
			Line{Description: "Plan Peña 5GB", Detail: fmt.Sprintf("1555010%04d, February 1, 2027 to February 28, 2027", i), Amount: 3000, Tax: 267,
				Taxes: []billing.TaxPart{{Name: "State tax", RateBps: 400, AmountMinorUnits: 120}, {Name: "City tax", RateBps: 488, AmountMinorUnits: 147}}},
			Line{Description: "Holiday offer", Amount: -50})
		b.Subtotal += 2950
		b.TaxTotal += 267
	}
	b.Total = b.Subtotal + b.TaxTotal
	return b
}

func TestRender(t *testing.T) {
	for _, n := range []int{1, 40} {
		b := sample(n)
		b.Logo = logo(t, 1200, 300)
		b.Note = strings.Repeat("A long note about how to pay. ", 60)
		pdf, err := Render(b)
		if err != nil || !bytes.HasPrefix(pdf, []byte("%PDF-")) {
			t.Fatalf("%d lines: %v", n, err)
		}
		again, err := Render(b)
		if err != nil || !bytes.Equal(pdf, again) {
			t.Fatalf("the same bill gave another file: %v", err)
		}
		// BILLPDF_OUT=dir keeps the files for a person to look at.
		if dir := os.Getenv("BILLPDF_OUT"); dir != "" {
			if err := os.WriteFile(fmt.Sprintf("%s/bill-%d.pdf", dir, n), pdf, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestRenderNote(t *testing.T) {
	d := time.Date(2027, 2, 1, 0, 0, 0, 0, time.UTC)
	b := sample(0)
	b.Number, b.Corrects = "CN-R-3b0f8f0e-0000-4000-8000-000000000001", &Corrected{Title: "Credit note", Total: "Amount credited", BillNumber: "INV-202702-0001", BillDate: &d}
	b.Lines, b.Subtotal, b.TaxTotal, b.Total = []Line{{Description: "Refund", Amount: 1000, Tax: 89}}, 1000, 89, 1089
	pdf, err := Render(b)
	if err != nil {
		t.Fatal(err)
	}
	if dir := os.Getenv("BILLPDF_OUT"); dir != "" {
		if err := os.WriteFile(dir+"/note.pdf", pdf, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	b.Corrects.BillNumber = "\u8a08"
	if _, err := Render(b); !errors.Is(err, ErrText) {
		t.Errorf("a character the font lacks: %v", err)
	}
}

func TestRenderRefuses(t *testing.T) {
	b := sample(1)
	b.Total++
	if _, err := Render(b); !errors.Is(err, ErrTotals) {
		t.Errorf("wrong total: %v", err)
	}
	b = sample(1)
	b.Lines[0].Description = "\u8a08\u756b"
	if _, err := Render(b); !errors.Is(err, ErrText) {
		t.Errorf("a character the font lacks: %v", err)
	}
	b = sample(1)
	b.Currency = "???"
	if _, err := Render(b); err == nil {
		t.Error("an unknown currency was printed")
	}
}

func TestTaxes(t *testing.T) {
	b := sample(2)
	b.Lines = append(b.Lines, Line{Tax: 30}, Line{Tax: 10, Taxes: []billing.TaxPart{{Name: "Part", AmountMinorUnits: 9}}})
	want := []billing.TaxPart{{Name: "State tax", RateBps: 400, AmountMinorUnits: 240}, {Name: "City tax", RateBps: 488, AmountMinorUnits: 294},
		{Name: "Tax", AmountMinorUnits: 40}} // unexplained tax is never given a name
	if got := b.taxes(); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("got %v, want %v", got, want)
	}
	for bps, want := range map[int64]string{0: "T", 400: "T (4%)", 888: "T (8.88%)", 850: "T (8.5%)", 1000: "T (10%)", 5: "T (0.05%)"} {
		if got := label(billing.TaxPart{Name: "T", RateBps: bps}); got != want {
			t.Errorf("%d: %q, want %q", bps, got, want)
		}
	}
}

func logo(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for x := range w {
		for y := range h {
			img.Set(x, y, color.NRGBA{R: 10, G: 110, B: 90, A: uint8(255 * x / w)})
		}
	}
	var raw bytes.Buffer
	if err := png.Encode(&raw, img); err != nil {
		t.Fatal(err)
	}
	clean, err := CleanLogo(raw.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	return clean
}

func TestCleanLogoRefuses(t *testing.T) {
	var wide bytes.Buffer
	if err := png.Encode(&wide, image.NewGray(image.Rect(0, 0, logoWide+1, 1))); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{"text": []byte("<svg/>"), "too wide": wide.Bytes(), "too big": make([]byte, logoBytes+1), "cut off": wide.Bytes()[:20]} {
		if _, err := CleanLogo(data); !errors.Is(err, ErrLogo) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Every piece drawn has one owner, and the parts a screen reader reads are there.
func TestBillIsTagged(t *testing.T) {
	b := sample(40)
	b.Logo = logo(t, 40, 10)
	pdf, err := Render(b)
	if err != nil {
		t.Fatal(err)
	}
	for what, want := range map[string]int{"/S /Document ": 1, "/S /H1 ": 1, "/S /Figure ": 1, "/S /Table ": 3, "/S /TR ": 4 + 1 + 80 + 5, "/Marked true": 1, "/Lang (en)": 2} {
		if got := bytes.Count(pdf, []byte(what)); got != want {
			t.Errorf("%s: %d, want %d", what, got, want)
		}
	}
}
