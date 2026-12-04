package invoicepdf

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode/utf16"
)

// page collects the drawing operators of one page. Coordinates are in
// points from the bottom-left corner.
type page struct {
	ops bytes.Buffer
}

// text draws s with its baseline starting at x, y. grey is the fill level,
// 0 for black and 1 for white.
func (p *page) text(x, y float64, f font, size, grey float64, s string) {
	fmt.Fprintf(&p.ops, "BT %s %s Tf %s g 1 0 0 1 %s %s Tm ", f.resource(), num(size), num(grey), num(x), num(y))
	writeString(&p.ops, encode(s))
	p.ops.WriteString(" Tj ET\n")
}

// textRight draws s so that it ends at x.
func (p *page) textRight(x, y float64, f font, size, grey float64, s string) {
	p.text(x-width(encode(s), f, size), y, f, size, grey, s)
}

// line draws a straight line of the given thickness.
func (p *page) line(x1, y1, x2, y2, thickness, grey float64) {
	fmt.Fprintf(&p.ops, "%s G %s w %s %s m %s %s l S\n", num(grey), num(thickness), num(x1), num(y1), num(x2), num(y2))
}

// rect fills a rectangle whose bottom-left corner is x, y.
func (p *page) rect(x, y, w, h, grey float64) {
	fmt.Fprintf(&p.ops, "%s g %s %s %s %s re f\n", num(grey), num(x), num(y), num(w), num(h))
}

// num writes a coordinate with at most two decimals.
func num(v float64) string {
	s := strings.TrimRight(strings.TrimRight(strconv.FormatFloat(v, 'f', 2, 64), "0"), ".")
	if s == "-0" {
		return "0"
	}
	return s
}

// writeString writes b as a PDF literal string. Bytes outside printable
// ASCII are octal escapes, so the content stream stays ASCII.
func writeString(w *bytes.Buffer, b []byte) {
	w.WriteByte('(')
	for _, c := range b {
		switch {
		case c == '(' || c == ')' || c == '\\':
			w.WriteByte('\\')
			w.WriteByte(c)
		case c < 0x20 || c > 0x7e:
			fmt.Fprintf(w, "\\%03o", c)
		default:
			w.WriteByte(c)
		}
	}
	w.WriteByte(')')
}

// textString returns s as a PDF text string in UTF-16BE, for the document
// information, which is not limited to WinAnsi.
func textString(s string) string {
	var b bytes.Buffer
	b.WriteString("<FEFF")
	for _, u := range utf16.Encode([]rune(s)) {
		fmt.Fprintf(&b, "%04X", u)
	}
	b.WriteString(">")
	return b.String()
}

// writeFile writes a PDF 1.4 file with the given pages of size w by h
// points and the title in its document information.
func writeFile(out io.Writer, pages []*page, w, h float64, title string) error {
	var buf bytes.Buffer
	// The comment with bytes above 127 marks the file as binary.
	buf.WriteString("%PDF-1.4\n%\xe2\xe3\xcf\xd3\n")

	// Objects 1 to 5 are fixed; each page adds a page object and its content.
	const fixed = 5
	count := fixed + 2*len(pages)
	offsets := make([]int, count+1)
	obj := func(n int, body string) {
		offsets[n] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", n, body)
	}

	obj(1, "<< /Type /Catalog /Pages 2 0 R >>")
	var kids bytes.Buffer
	for i := range pages {
		if i > 0 {
			kids.WriteByte(' ')
		}
		fmt.Fprintf(&kids, "%d 0 R", fixed+1+2*i)
	}
	obj(2, fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", kids.String(), len(pages)))
	obj(3, "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>")
	obj(4, "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica-Bold /Encoding /WinAnsiEncoding >>")
	obj(5, fmt.Sprintf("<< /Title %s /Producer %s >>", textString(title), textString("cashier-stripe-go invoicepdf")))

	for i, p := range pages {
		pageObj, contentObj := fixed+1+2*i, fixed+2+2*i
		obj(pageObj, fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %s %s] "+
			"/Resources << /Font << /F1 3 0 R /F2 4 0 R >> >> /Contents %d 0 R >>", num(w), num(h), contentObj))

		var z bytes.Buffer
		zw := zlib.NewWriter(&z)
		if _, err := zw.Write(p.ops.Bytes()); err != nil {
			return err
		}
		if err := zw.Close(); err != nil {
			return err
		}
		offsets[contentObj] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n<< /Length %d /Filter /FlateDecode >>\nstream\n", contentObj, z.Len())
		buf.Write(z.Bytes())
		buf.WriteString("\nendstream\nendobj\n")
	}

	xref := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n0000000000 65535 f\r\n", count+1)
	for n := 1; n <= count; n++ {
		fmt.Fprintf(&buf, "%010d 00000 n\r\n", offsets[n])
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R /Info 5 0 R >>\nstartxref\n%d\n%%%%EOF\n", count+1, xref)

	_, err := out.Write(buf.Bytes())
	return err
}
