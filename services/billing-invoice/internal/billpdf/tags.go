package billpdf

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf16"
)

// A screen reader needs the bill's parts named and in order: headings, tables,
// rows. fpdf cannot write that, so each part is marked while it is drawn and the
// structure is added to the finished file as a PDF incremental update.

// node is one part of the bill. It has either parts of its own or drawn marks.
type node struct {
	kind  string // a standard PDF structure type: H1, P, Table, TR, TH, TD, Figure
	attr  string
	kids  []*node
	marks []mark
}

type mark struct{ page, id int }

const (
	columnHead = "/A <</O /Table /Scope /Column>>"
	rowHead    = "/A <</O /Table /Scope /Row>>"
)

func (n *node) add(kind, attr string) *node {
	k := &node{kind: kind, attr: attr}
	n.kids = append(n.kids, k)
	return k
}

// say draws a piece of n. The piece must fit on the page: call room before.
func (p *page) say(n *node, draw func()) {
	at := p.PageNo()
	for len(p.owners) < at {
		p.owners = append(p.owners, nil)
	}
	id := len(p.owners[at-1])
	p.owners[at-1] = append(p.owners[at-1], n)
	n.marks = append(n.marks, mark{at, id})
	p.RawWriteStr(fmt.Sprintf("/%s <</MCID %d>> BDC", n.kind, id))
	draw()
	if p.PageNo() != at {
		p.SetError(errors.New("a piece of the bill ran over the page"))
		return
	}
	p.RawWriteStr("EMC")
}

// ornament draws what a screen reader skips.
func (p *page) ornament(draw func()) {
	p.RawWriteStr("/Artifact BMC")
	draw()
	p.RawWriteStr("EMC")
}

// pdfText writes any text as a PDF string.
func pdfText(s string) string {
	var b strings.Builder
	b.WriteString("<FEFF")
	for _, u := range utf16.Encode([]rune(s)) {
		fmt.Fprintf(&b, "%04X", u)
	}
	return b.String() + ">"
}

var trailer = regexp.MustCompile(`trailer\n<<\n/Size (\d+)\n/Root (\d+) 0 R\n/Info (\d+) 0 R\n>>\nstartxref\n(\d+)\n%%EOF\n?$`)

// addStructure appends the structure to a file fpdf wrote.
func addStructure(pdf []byte, doc *node, owners [][]*node) ([]byte, error) {
	m := trailer.FindSubmatch(pdf[max(0, len(pdf)-300):])
	if m == nil {
		return nil, errors.New("the drawn file does not end as expected")
	}
	var at [4]int
	for i := range at {
		at[i], _ = strconv.Atoi(string(m[i+1]))
	}
	size, root, info, xref := at[0], at[1], at[2], at[3]

	// object returns an object of the drawn file up to its closing brackets.
	object := func(n int, kind string) (string, error) {
		// The table starts "xref\n0 N\n"; each entry is 20 bytes.
		entry := xref + len("xref\n") + len(fmt.Sprintf("0 %d\n", size)) + 20*n
		if entry+10 > len(pdf) {
			return "", fmt.Errorf("object %d is not in the file", n)
		}
		from, err := strconv.Atoi(string(pdf[entry : entry+10]))
		if err != nil || from >= len(pdf) {
			return "", fmt.Errorf("object %d has no place in the file", n)
		}
		to := bytes.Index(pdf[from:], []byte("endobj"))
		if to < 0 {
			return "", fmt.Errorf("object %d does not end", n)
		}
		body, ok := strings.CutSuffix(strings.TrimSpace(string(pdf[from:from+to])), ">>")
		if !ok || !strings.HasPrefix(body, fmt.Sprintf("%d 0 obj\n<<", n)) || !strings.Contains(body, kind) {
			return "", fmt.Errorf("object %d is not a %s", n, kind)
		}
		return body, nil
	}

	number := map[*node]int{}
	var all []*node
	var walk func(*node)
	walk = func(n *node) {
		number[n] = size + 1 + len(all)
		all = append(all, n)
		for _, k := range n.kids {
			walk(k)
		}
	}
	walk(doc)
	tree := size
	pageObject := func(n int) int { return 1 + 2*n } // as fpdf numbers them

	out := bytes.NewBuffer(bytes.Clone(pdf))
	if !bytes.HasSuffix(pdf, []byte("\n")) {
		out.WriteByte('\n')
	}
	places := map[int]int{}
	write := func(n int, text string) {
		places[n] = out.Len()
		out.WriteString(text + "\nendobj\n")
	}

	catalog, err := object(root, "/Type /Catalog")
	if err != nil {
		return nil, err
	}
	for i := range owners {
		o, err := object(pageObject(i+1), "/Type /Page")
		if err != nil {
			return nil, err
		}
		write(pageObject(i+1), fmt.Sprintf("%s\n/StructParents %d /Tabs /S>>", o, i))
	}
	write(root, fmt.Sprintf("%s\n/MarkInfo <</Marked true>> /ViewerPreferences <</DisplayDocTitle true>> /StructTreeRoot %d 0 R>>", catalog, tree))

	var parents strings.Builder
	for i, nodes := range owners {
		fmt.Fprintf(&parents, "%d [", i)
		for _, n := range nodes {
			fmt.Fprintf(&parents, "%d 0 R ", number[n])
		}
		parents.WriteString("] ")
	}
	write(tree, fmt.Sprintf("%d 0 obj\n<</Type /StructTreeRoot /K %d 0 R /ParentTree <</Nums [%s]>> /ParentTreeNextKey %d>>",
		tree, number[doc], parents.String(), len(owners)))
	var parts func(n *node, parent int)
	parts = func(n *node, parent int) {
		var k strings.Builder
		for _, m := range n.marks {
			fmt.Fprintf(&k, "<</Type /MCR /Pg %d 0 R /MCID %d>> ", pageObject(m.page), m.id)
		}
		for _, kid := range n.kids {
			fmt.Fprintf(&k, "%d 0 R ", number[kid])
		}
		write(number[n], fmt.Sprintf("%d 0 obj\n<</Type /StructElem /S /%s /P %d 0 R %s /K [%s]>>", number[n], n.kind, parent, n.attr, k.String()))
		for _, kid := range n.kids {
			parts(kid, number[n])
		}
	}
	parts(doc, tree)

	table, end := out.Len(), size+1+len(all)
	out.WriteString("xref\n")
	for n := 1; n < end; n++ {
		if place, ok := places[n]; ok {
			fmt.Fprintf(out, "%d 1\n%010d 00000 n \n", n, place)
		}
	}
	fmt.Fprintf(out, "trailer\n<<\n/Size %d\n/Root %d 0 R\n/Info %d 0 R\n/Prev %d\n>>\nstartxref\n%d\n%%%%EOF\n", end, root, info, xref, table)
	return out.Bytes(), nil
}
