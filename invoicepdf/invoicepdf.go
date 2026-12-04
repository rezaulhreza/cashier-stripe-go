// Package invoicepdf renders a [cashier.Invoice] as a PDF document and sends
// it as a download.
//
// The package writes the PDF itself, with no third-party dependency, and the
// core cashier package does not import it: an application that never renders
// invoices does not build it.
//
// A document shows your details and the customer's, the invoice number and
// dates, the lines with quantity, unit price, tax and amount (with the
// period of subscription lines), the subtotal, discounts, taxes, total,
// customer balance applied, amount paid and amount due. Long invoices run
// onto more pages, and the table header repeats on each page. Amounts use
// the client's formatting, including Config.FormatCurrency. The labels are
// in English.
//
// The text uses the standard PDF fonts Helvetica and Helvetica-Bold with the
// WinAnsi (Windows-1252) character set, which covers English and most Western
// European languages. Any other character, for example in Greek, Cyrillic or
// Chinese text, prints as "?". A currency symbol outside the set, such as
// "₹", prints as the currency code, for example "INR 1,500.00".
package invoicepdf

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	cashier "github.com/rezaulhreza/cashier-stripe-go"
)

// Party holds the details of the seller or the customer, as lines of text.
// Empty fields are left out of the document.
type Party struct {
	Name    string
	Address []string
	Phone   string
	Email   string
	URL     string
	TaxIDs  []string
	// Extra lines print below the other details, for example a company
	// registration number or payment instructions.
	Extra []string
}

// isZero reports whether no field of p is set.
func (p Party) isZero() bool {
	return p.Name == "" && len(p.Address) == 0 && p.Phone == "" && p.Email == "" && p.URL == "" &&
		len(p.TaxIDs) == 0 && len(p.Extra) == 0
}

// Paper is a page size.
type Paper int

// The page sizes. A4 is the zero value.
const (
	A4 Paper = iota
	Letter
)

// size returns the width and height of the paper in points.
func (p Paper) size() (float64, float64) {
	if p == Letter {
		return 612, 792
	}
	return 595.28, 841.89
}

// Options change what a document shows. The zero value is ready to use.
type Options struct {
	// Vendor is your business. When it is zero, the document uses the
	// account name and your account's tax IDs from the invoice.
	Vendor Party

	// Customer is the customer. When it is zero, the document uses the
	// customer's name, address, phone, email and tax IDs from the invoice.
	Customer Party

	// Paper is the page size. The default is A4.
	Paper Paper

	// DateLayout formats dates, as in [time.Time.Format]. The default is
	// "2 January 2006".
	DateLayout string

	// Location is the time zone of the dates. The default is UTC.
	Location *time.Location
}

// Render writes inv to w as a PDF document. It first calls
// [cashier.Invoice.ExpandDetails] and then reads all the invoice's lines,
// 100 per request, so it makes at least two Stripe requests. It writes
// nothing when a request fails.
func Render(ctx context.Context, w io.Writer, inv *cashier.Invoice, opts Options) error {
	doc, err := collect(ctx, inv, opts)
	if err != nil {
		return err
	}
	pw, ph := opts.Paper.size()
	pages := layout(doc, pw, ph)
	return writeFile(w, pages, pw, ph, doc.title())
}

// Download renders inv and sends it as a file download, with the status
// 200, Content-Type "application/pdf" and a Content-Disposition that names
// the file. fileName is cleaned to letters, digits, ".", "-" and "_", and
// gets a ".pdf" ending; when it is empty, [FileName] chooses the name.
//
// When rendering fails, Download writes nothing and returns the error, so
// the handler can still answer with an error page.
func Download(ctx context.Context, w http.ResponseWriter, inv *cashier.Invoice, fileName string, opts Options) error {
	var buf bytes.Buffer
	if err := Render(ctx, &buf, inv, opts); err != nil {
		return err
	}
	name := cleanFileName(fileName)
	if name == "" {
		name = FileName(inv)
	}
	h := w.Header()
	h.Set("Content-Type", "application/pdf")
	h.Set("Content-Disposition", `attachment; filename="`+name+`"`)
	h.Set("Content-Length", strconv.Itoa(buf.Len()))
	h.Set("Cache-Control", "private, no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, err := w.Write(buf.Bytes())
	return err
}

// FileName returns the default download name of inv: "invoice-", the
// invoice date as YYYY-MM-DD in UTC, then "-" and the invoice number when it
// has one, and ".pdf". For example "invoice-2026-12-04-ABC-0001.pdf".
func FileName(inv *cashier.Invoice) string {
	name := "invoice-" + inv.Date().Format("2006-01-02")
	if n := inv.Invoice.Number; n != "" {
		name += "-" + n
	}
	return cleanFileName(name)
}

// cleanFileName keeps letters, digits, ".", "-" and "_", replaces runs of
// other characters with "-", and adds ".pdf". It returns "" when nothing
// usable is left.
func cleanFileName(name string) string {
	var b strings.Builder
	dash := false
	for _, r := range name {
		if r < 0x80 && (r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '-' || r == '_') {
			b.WriteRune(r)
			dash = false
		} else if !dash {
			b.WriteByte('-')
			dash = true
		}
	}
	s := strings.Trim(b.String(), "-.")
	if len(s) > 4 && strings.EqualFold(s[len(s)-4:], ".pdf") {
		s = strings.Trim(s[:len(s)-4], "-.")
	}
	if s == "" {
		return ""
	}
	if len(s) > 120 {
		s = s[:120]
	}
	return s + ".pdf"
}
