// Package billpdf draws a bill as a PDF.
package billpdf

import (
	"bytes"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"

	"codeberg.org/go-pdf/fpdf"
	"github.com/zoiko/zoikonex/packages/platform/money"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/billing"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/sfnt"
)

// Bill is what is printed. Amounts are in minor units.
type Bill struct {
	BrandName, LegalName, Address       string
	SupportPhone, SupportEmail, Website string
	Note                                string
	Logo                                []byte // from CleanLogo; empty for none
	Number, Account, Language           string
	Currency, Jurisdiction              string
	IssueDate, DueDate                  *time.Time
	Made                                time.Time // the PDF's own date
	Mark                                string    // e.g. DRAFT; empty on an issued bill
	Lines                               []Line
	Subtotal, TaxTotal, Total           int64
	Corrects                            *Corrected // set on a credit or debit note
}

// Corrected makes the document a note about an earlier bill.
type Corrected struct {
	Title      string // Credit note, Debit note
	Total      string // what its total means to the customer
	BillNumber string
	BillDate   *time.Time
}

// name is what the document calls itself.
func (b *Bill) name() string {
	if b.Corrects != nil {
		return b.Corrects.Title
	}
	return "Bill"
}

// totalLabel says what the total is.
func (b *Bill) totalLabel(bill string) string {
	if b.Corrects != nil {
		return b.Corrects.Total
	}
	return bill
}

// facts are the lines beside the total.
func (b *Bill) facts() [][2]string {
	if c := b.Corrects; c != nil {
		return [][2]string{{"Number", b.Number}, {"Date", day(b.IssueDate)}, {"For bill", c.BillNumber + ", " + day(c.BillDate)}, {"Account", b.Account}}
	}
	return [][2]string{{"Bill number", b.Number}, {"Bill date", day(b.IssueDate)}, {"Due date", day(b.DueDate)}, {"Account", b.Account}}
}

// Line is one charge or discount. Taxes explain Tax; without them the tax is
// printed as one amount.
type Line struct {
	Description string
	Detail      string // the phone line and the period
	Amount, Tax int64
	Taxes       []billing.TaxPart
}

var (
	// ErrTotals means the lines do not add up to the bill.
	ErrTotals = errors.New("the bill's lines do not add up to its totals")
	// ErrText means a character cannot be printed. It is never left out silently.
	ErrText = errors.New("the bill has a character that cannot be printed")

	glyphs = mustFont(goregular.TTF)
)

func mustFont(ttf []byte) *sfnt.Font {
	f, err := sfnt.Parse(ttf)
	if err != nil {
		panic(err) // the font is compiled in
	}
	return f
}

// CheckText reports the first character the bill's font does not have.
func CheckText(texts ...string) error {
	var buf sfnt.Buffer
	for _, s := range texts {
		for _, r := range s {
			if r == '\n' {
				continue
			}
			if i, err := glyphs.GlyphIndex(&buf, r); err != nil || i == 0 || unicode.IsControl(r) {
				return fmt.Errorf("%w: %q in %q", ErrText, r, s)
			}
		}
	}
	return nil
}

func (b *Bill) check() error {
	texts := []string{b.BrandName, b.LegalName, b.Address, b.SupportPhone, b.SupportEmail, b.Website, b.Note, b.Number, b.Jurisdiction}
	if b.Corrects != nil {
		texts = append(texts, b.Corrects.BillNumber)
	}
	var sub, tax int64
	for _, l := range b.Lines {
		sub, tax = sub+l.Amount, tax+l.Tax
		texts = append(texts, l.Description, l.Detail)
		for _, t := range l.Taxes {
			texts = append(texts, t.Name)
		}
	}
	if sub != b.Subtotal || tax != b.TaxTotal || sub+tax != b.Total {
		return ErrTotals
	}
	return CheckText(texts...)
}

// unnamedTax is tax whose parts are not known.
const unnamedTax = "Tax"

// taxes adds up the same tax over all lines, in the order first seen.
func (b *Bill) taxes() []billing.TaxPart {
	type key struct {
		name string
		rate int64
	}
	at := map[key]int{}
	var out []billing.TaxPart
	add := func(t billing.TaxPart) {
		k := key{t.Name, t.RateBps}
		i, ok := at[k]
		if !ok {
			i = len(out)
			at[k] = i
			out = append(out, billing.TaxPart{Name: t.Name, RateBps: t.RateBps})
		}
		out[i].AmountMinorUnits += t.AmountMinorUnits
	}
	for _, l := range b.Lines {
		var sum int64
		for _, t := range l.Taxes {
			sum += t.AmountMinorUnits
		}
		if len(l.Taxes) == 0 || sum != l.Tax {
			if l.Tax != 0 {
				add(billing.TaxPart{Name: unnamedTax, AmountMinorUnits: l.Tax})
			}
			continue
		}
		for _, t := range l.Taxes {
			add(t)
		}
	}
	return out
}

func label(t billing.TaxPart) string {
	if t.RateBps == 0 {
		return t.Name
	}
	s := strings.TrimRight(fmt.Sprintf("%d.%02d", t.RateBps/100, t.RateBps%100), "0")
	return t.Name + " (" + strings.TrimSuffix(s, ".") + "%)"
}

func day(t *time.Time) string {
	if t == nil {
		return "Not set"
	}
	return t.Format("January 2, 2006")
}

const (
	margin = 18.0
	width  = 215.9 - 2*margin // US Letter
	amount = 38.0             // the amount column
)

type page struct {
	*fpdf.Fpdf
	bill   *Bill
	doc    *node
	owners [][]*node // per page, whose piece each mark is
}

func (p *page) font(style string, size float64, grey int) {
	p.SetFont("Go", style, size)
	p.SetTextColor(grey, grey, grey)
}

func (p *page) rule() {
	p.ornament(func() {
		p.SetDrawColor(200, 200, 200)
		p.Line(margin, p.GetY(), margin+width, p.GetY())
	})
}

// cell draws one cell of text as a piece of n. A nil n is skipped by a screen
// reader.
func (p *page) cell(n *node, w, h float64, text string, next int, align string) {
	draw := func() { p.CellFormat(w, h, text, "", next, align, false, 0, "") }
	if n == nil {
		p.ornament(draw)
	} else {
		p.say(n, draw)
	}
}

// text draws a paragraph over the whole width, on as many pages as it needs.
func (p *page) text(kind string, h float64, s string) {
	n := p.doc.add(kind, "")
	for _, line := range p.SplitText(s, width) {
		p.room(h)
		p.cell(n, width, h, line, 1, "L")
	}
}

// room starts a new page if h more does not fit on this one.
func (p *page) room(h float64) bool {
	_, height := p.GetPageSize()
	_, _, _, bottom := p.GetMargins()
	if p.GetY()+h <= height-bottom {
		return false
	}
	p.AddPage()
	return true
}

func (p *page) money(n int64) string {
	m, err := money.New(n, p.bill.Currency)
	if err != nil {
		p.SetError(err)
		return ""
	}
	if s := m.ToDisplayString(); p.bill.Currency == "USD" {
		return strings.Replace("$"+s, "$-", "-$", 1)
	}
	return m.String()
}

// Render draws the bill.
func Render(b *Bill) ([]byte, error) {
	if err := b.check(); err != nil {
		return nil, err
	}
	p := &page{Fpdf: fpdf.New("P", "mm", "Letter", ""), bill: b, doc: &node{kind: "Document"}}
	p.AddUTF8FontFromBytes("Go", "", goregular.TTF)
	p.AddUTF8FontFromBytes("Go", "B", gobold.TTF)
	p.SetMargins(margin, margin, margin)
	p.SetAutoPageBreak(true, 22)
	p.SetTitle(b.name()+" "+b.Number+", "+b.BrandName, true)
	p.SetAuthor(b.LegalName, true)
	p.SetLang(b.Language)
	p.SetCatalogSort(true)
	p.SetCreationDate(b.Made.UTC())
	p.SetModificationDate(b.Made.UTC())
	p.AliasNbPages("{pages}")
	p.SetFooterFunc(func() {
		p.SetY(-15)
		p.font("", 8, 110)
		p.cell(nil, width, 5, b.name()+" "+b.Number+", page "+strconv.Itoa(p.PageNo())+" of {pages}", 0, "L")
	})
	p.AddPage()
	p.head()
	p.lines()
	p.totals()
	p.foot()
	var out bytes.Buffer
	if err := p.Output(&out); err != nil {
		return nil, fmt.Errorf("draw bill %s: %w", b.Number, err)
	}
	pdf, err := addStructure(out.Bytes(), p.doc, p.owners)
	if err != nil {
		return nil, fmt.Errorf("name the parts of bill %s: %w", b.Number, err)
	}
	return pdf, nil
}

// logo draws the brand's logo in a box of 60 by 14 mm.
func (p *page) logo() {
	if len(p.bill.Logo) == 0 {
		return
	}
	kind := fpdf.ImageOptions{ImageType: "PNG"}
	info := p.RegisterImageOptionsReader("logo", kind, bytes.NewReader(p.bill.Logo))
	if p.Err() {
		return
	}
	w, h := info.Extent()
	scale := min(60/w, 14/h)
	p.say(p.doc.add("Figure", "/Alt "+pdfText(p.bill.BrandName+" logo")), func() {
		p.ImageOptions("logo", margin, p.GetY(), w*scale, h*scale, false, kind, 0, "")
	})
	p.SetY(p.GetY() + h*scale + 3)
}

func (p *page) head() {
	b := p.bill
	p.logo()
	if b.Mark != "" {
		p.SetFillColor(253, 236, 200)
		p.font("B", 11, 30)
		p.say(p.doc.add("P", ""), func() { p.CellFormat(width, 9, b.Mark, "", 1, "C", true, 0, "") })
		p.Ln(4)
	}
	p.font("B", 20, 20)
	p.text("H1", 9, b.BrandName)
	p.Ln(1)
	if b.Corrects != nil {
		p.font("B", 13, 20)
		p.text("H2", 7, b.name())
	}
	p.font("", 9, 70)
	p.text("P", 4.6, "Service sold by "+b.LegalName+"\n"+b.Address)
	p.Ln(6)

	p.SetFillColor(243, 245, 248)
	top := p.GetY()
	p.ornament(func() { p.Rect(margin, top, width, 27, "F") })
	total, facts := p.doc.add("P", ""), p.doc.add("Table", "")
	p.SetXY(margin+5, top+4)
	p.font("", 9, 70)
	p.cell(total, 70, 5, b.totalLabel("Amount due"), 2, "L")
	p.font("B", 20, 20)
	p.cell(total, 70, 10, p.money(b.Total), 0, "L")
	for i, f := range b.facts() {
		row := facts.add("TR", "")
		p.SetXY(margin+80, top+3+float64(i)*5.3)
		p.font("", 9, 70)
		p.cell(row.add("TH", rowHead), 24, 5, f[0], 0, "L")
		p.font("B", 9, 20)
		for size := 9.0; p.GetStringWidth(f[1]) > width-80-24-7 && size > 6; {
			size -= 0.5 // the number of a refund's note is long
			p.font("B", size, 20)
		}
		p.cell(row.add("TD", ""), width-80-24-5, 5, f[1], 0, "R")
	}
	p.SetXY(margin, top+33)
}

// columns draws the headings. They are named once, in row; on the next pages row
// is nil and they are only drawn.
func (p *page) columns(row *node) {
	var what, much *node
	if row != nil {
		what, much = row.add("TH", columnHead), row.add("TH", columnHead)
	}
	p.font("B", 9, 70)
	heading := "Charges"
	if p.bill.Corrects != nil {
		heading = "What for"
	}
	p.cell(what, width-amount, 6, heading, 0, "L")
	p.cell(much, amount, 6, "Amount", 1, "R")
	p.rule()
	p.Ln(2)
}

func (p *page) lines() {
	table := p.doc.add("Table", "")
	p.columns(table.add("TR", ""))
	for _, l := range p.bill.Lines {
		p.font("", 10, 20)
		text := p.SplitText(l.Description, width-amount-2)
		h := float64(len(text))*5 + 6
		if p.room(h) {
			p.columns(nil)
			p.font("", 10, 20)
		}
		row := table.add("TR", "")
		what, much := row.add("TD", ""), row.add("TD", "")
		for i, s := range text {
			p.cell(what, width-amount, 5, s, 0, "L")
			if i == 0 {
				p.cell(much, amount, 5, p.money(l.Amount), 0, "R")
			}
			p.Ln(5)
		}
		if l.Detail != "" {
			p.font("", 8.5, 110)
			p.cell(what, width-amount, 4, l.Detail, 1, "L")
		}
		p.Ln(2)
	}
}

func (p *page) totals() {
	taxes := p.bill.taxes()
	p.room(float64(len(taxes))*5.5 + 26)
	p.rule()
	p.Ln(2)
	table := p.doc.add("Table", "")
	row := func(label string, n int64, style string, size float64) {
		r := table.add("TR", "")
		p.font(style, size, 20)
		p.cell(r.add("TH", rowHead), width-amount, 5.5, label, 0, "R")
		p.cell(r.add("TD", ""), amount, 5.5, p.money(n), 1, "R")
	}
	row("Total before tax", p.bill.Subtotal, "", 10)
	if len(taxes) == 1 && taxes[0].Name == unnamedTax {
		taxes = nil // the total says the same
	}
	for _, t := range taxes {
		row(label(t), t.AmountMinorUnits, "", 10)
	}
	tax := "Total tax"
	if p.bill.Jurisdiction != "" {
		tax += " (" + p.bill.Jurisdiction + ")"
	}
	row(tax, p.bill.TaxTotal, "", 10)
	p.Ln(1.5)
	row(p.bill.totalLabel("Total due"), p.bill.Total, "B", 12)
	p.Ln(8)
}

func (p *page) foot() {
	b := p.bill
	var ask []string
	for _, s := range []string{b.SupportPhone, b.SupportEmail, b.Website} {
		if s != "" {
			ask = append(ask, s)
		}
	}
	p.room(16)
	p.font("B", 9, 20)
	p.text("H2", 5, "Questions about this "+strings.ToLower(b.name())+"?")
	p.font("", 9, 70)
	p.text("P", 4.6, "Contact "+b.BrandName+": "+strings.Join(ask, ", "))
	if b.Note != "" {
		p.Ln(3)
		p.text("P", 4.6, b.Note)
	}
}
