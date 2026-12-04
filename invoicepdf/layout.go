package invoicepdf

import (
	"strconv"
	"strings"
)

// Sizes in points.
const (
	margin      = 50.0
	footerSpace = 40.0 // kept free above the bottom margin for the footer
	bodySize    = 9.0
	bodyLeading = 12.5
	smallSize   = 8.0
	maxRowLines = 30 // a description is cut after this many lines

	black = 0.0
	muted = 0.4
	rule  = 0.82
	shade = 0.95
)

// writer places content top to bottom and starts a new page when the
// content reaches the bottom.
type writer struct {
	doc   *document
	pages []*page
	p     *page
	w, h  float64
	y     float64
	left  float64
	right float64
	cols  columns
}

// columns holds the right edges of the number columns, and the description
// width.
type columns struct {
	quantity, unitPrice, tax, amount float64
	description                      float64
}

func layout(doc *document, w, h float64) []*page {
	wr := &writer{doc: doc, w: w, h: h, left: margin, right: w - margin}
	wr.cols.amount = wr.right
	next := wr.right - 90
	if doc.hasTax {
		wr.cols.tax = next
		next -= 75
	}
	wr.cols.unitPrice = next
	wr.cols.quantity = next - 85
	wr.cols.description = wr.cols.quantity - 45 - wr.left

	wr.newPage()
	wr.header()
	wr.table()
	wr.totals()
	wr.notes()
	wr.footers()
	return wr.pages
}

func (wr *writer) newPage() {
	wr.p = &page{}
	wr.pages = append(wr.pages, wr.p)
	wr.y = wr.h - margin
}

// room starts a new page when height does not fit on this one, and reports
// whether it did.
func (wr *writer) room(height float64) bool {
	if wr.y-height >= margin+footerSpace {
		return false
	}
	wr.newPage()
	return true
}

func (wr *writer) header() {
	doc := wr.doc
	top := wr.y - 18
	if name := wrap(doc.vendor.Name, bold, 15, (wr.right-wr.left)/2); len(name) > 0 {
		wr.p.text(wr.left, top, bold, 15, black, name[0])
	}
	wr.p.textRight(wr.right, top, bold, 22, black, "Invoice")

	// Your details on the left, the invoice details on the right.
	leftY := top - 22
	for _, s := range partyLines(doc.vendor) {
		for _, l := range wrap(s, regular, bodySize, (wr.right-wr.left)/2-10) {
			wr.p.text(wr.left, leftY, regular, bodySize, muted, l)
			leftY -= bodyLeading
		}
	}
	rightY := top - 22
	labelX := wr.right - 200
	for _, m := range doc.meta {
		wr.p.text(labelX, rightY, regular, bodySize, muted, m[0])
		wr.p.textRight(wr.right, rightY, bold, bodySize, black, m[1])
		rightY -= bodyLeading
	}

	wr.y = min(leftY, rightY) - 16
	wr.p.text(wr.left, wr.y, bold, smallSize, muted, "Billed to")
	wr.y -= bodyLeading + 1
	if doc.customer.Name != "" {
		wr.p.text(wr.left, wr.y, bold, bodySize+1, black, doc.customer.Name)
		wr.y -= bodyLeading + 1
	}
	for _, s := range partyLines(doc.customer) {
		for _, l := range wrap(s, regular, bodySize, (wr.right-wr.left)/2-10) {
			wr.p.text(wr.left, wr.y, regular, bodySize, black, l)
			wr.y -= bodyLeading
		}
	}

	if doc.memo != "" {
		wr.y -= 10
		for _, l := range wrap(doc.memo, regular, bodySize, wr.right-wr.left) {
			wr.room(bodyLeading)
			wr.p.text(wr.left, wr.y, regular, bodySize, black, l)
			wr.y -= bodyLeading
		}
	}
	wr.y -= 18
}

// partyLines returns the lines of p after its name.
func partyLines(p Party) []string {
	out := append([]string(nil), p.Address...)
	out = append(out, nonEmpty(p.Phone, p.Email, p.URL)...)
	out = append(out, p.TaxIDs...)
	return append(out, p.Extra...)
}

const tableHeaderHeight = 20.0

func (wr *writer) tableHeader() {
	wr.p.rect(wr.left, wr.y-tableHeaderHeight, wr.right-wr.left, tableHeaderHeight, shade)
	base := wr.y - 13.5
	wr.p.text(wr.left+6, base, bold, smallSize, black, "Description")
	wr.p.textRight(wr.cols.quantity, base, bold, smallSize, black, "Qty")
	wr.p.textRight(wr.cols.unitPrice, base, bold, smallSize, black, "Unit price")
	if wr.doc.hasTax {
		wr.p.textRight(wr.cols.tax, base, bold, smallSize, black, "Tax")
	}
	wr.p.textRight(wr.cols.amount-6, base, bold, smallSize, black, "Amount")
	wr.y -= tableHeaderHeight + 4
}

func (wr *writer) table() {
	wr.room(tableHeaderHeight + 40)
	wr.tableHeader()
	for _, l := range wr.doc.lines {
		text := wrap(l.description, regular, bodySize, wr.cols.description)
		if len(text) > maxRowLines {
			text = append(text[:maxRowLines-1], "…")
		}
		height := float64(len(text))*bodyLeading + 10
		if l.period != "" {
			height += 11
		}
		if wr.room(height) {
			wr.tableHeader()
		}
		base := wr.y - 10
		for i, s := range text {
			wr.p.text(wr.left+6, base-float64(i)*bodyLeading, regular, bodySize, black, s)
		}
		if l.period != "" {
			wr.p.text(wr.left+6, base-float64(len(text))*bodyLeading+1, regular, smallSize, muted, l.period)
		}
		wr.p.textRight(wr.cols.quantity, base, regular, bodySize, black, l.quantity)
		wr.p.textRight(wr.cols.unitPrice, base, regular, bodySize, black, l.unitPrice)
		if wr.doc.hasTax {
			wr.p.textRight(wr.cols.tax, base, regular, bodySize, black, l.tax)
		}
		wr.p.textRight(wr.cols.amount-6, base, regular, bodySize, black, l.amount)
		wr.y -= height
		wr.p.line(wr.left, wr.y+4, wr.right, wr.y+4, 0.5, rule)
	}
	wr.y -= 12
}

func (wr *writer) totals() {
	labelX := wr.right - 260
	for _, t := range wr.doc.totals {
		f := regular
		if t.strong {
			f = bold
		}
		height := 17.0
		wr.room(height)
		if t.strong {
			wr.p.line(labelX, wr.y+2, wr.right, wr.y+2, 0.75, rule)
		}
		base := wr.y - 11
		label := t.label
		if lines := wrap(label, f, bodySize, 160); len(lines) > 0 {
			label = lines[0]
		}
		wr.p.text(labelX, base, f, bodySize, black, label)
		wr.p.textRight(wr.right-6, base, f, bodySize, black, t.value)
		wr.y -= height
	}
	wr.y -= 14
}

func (wr *writer) notes() {
	for _, n := range wr.doc.notes {
		for _, l := range wrap(n, regular, smallSize, wr.right-wr.left) {
			wr.room(11)
			wr.p.text(wr.left, wr.y, regular, smallSize, muted, l)
			wr.y -= 11
		}
		wr.y -= 4
	}
}

// footers adds the invoice number and the page number to every page.
func (wr *writer) footers() {
	left := wr.doc.vendor.Name
	if wr.doc.number != "" {
		left = joinNonEmpty(left, wr.doc.number)
	}
	for i, p := range wr.pages {
		y := margin - 8
		p.line(wr.left, y+14, wr.right, y+14, 0.5, rule)
		p.text(wr.left, y, regular, smallSize, muted, left)
		p.textRight(wr.right, y, regular, smallSize, muted, "Page "+strconv.Itoa(i+1)+" of "+strconv.Itoa(len(wr.pages)))
	}
}

func joinNonEmpty(a, b string) string {
	if a == "" {
		return b
	}
	return a + " – " + b
}

// wrap breaks s into lines no wider than maxWidth. A word that is wider
// than a line is broken between characters.
func wrap(s string, f font, size, maxWidth float64) []string {
	var out []string
	for _, para := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		var cur []rune
		for _, word := range strings.Fields(para) {
			try := word
			if len(cur) > 0 {
				try = string(cur) + " " + word
			}
			if width(encode(try), f, size) <= maxWidth {
				cur = []rune(try)
				continue
			}
			if len(cur) > 0 {
				out = append(out, string(cur))
				cur = nil
			}
			for _, r := range word {
				if len(cur) > 0 && width(encode(string(cur)+string(r)), f, size) > maxWidth {
					out = append(out, string(cur))
					cur = nil
				}
				cur = append(cur, r)
			}
		}
		if len(cur) > 0 || len(out) == 0 {
			out = append(out, string(cur))
		}
	}
	return out
}
