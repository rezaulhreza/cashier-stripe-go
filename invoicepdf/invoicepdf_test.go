package invoicepdf

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func render(t *testing.T, s *stub, opts Options) parsed {
	t.Helper()
	inv := s.open(t)
	var buf bytes.Buffer
	if err := Render(t.Context(), &buf, inv, opts); err != nil {
		t.Fatalf("Render: %v", err)
	}
	return parsePDF(t, buf.Bytes())
}

func wantText(t *testing.T, text string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(text, w) {
			t.Errorf("text does not contain %q:\n%s", w, text)
		}
	}
}

func TestRenderSimpleInvoice(t *testing.T) {
	t.Parallel()
	s := newStub(t)
	s.addLine("Pro plan", 2, 1500)
	s.totals(3000, 3000)

	got := render(t, s, Options{})
	if len(got.pages) != 1 {
		t.Fatalf("pages = %d, want 1", len(got.pages))
	}
	wantText(t, got.all(),
		"Acme Tools Ltd", "GB123456789", "Invoice",
		"Invoice number\nACME-0042", "Date of issue\n4 December 2026", "Date due\n18 December 2026",
		"Date paid\n4 December 2026", "Status\nPaid",
		"Billed to", "Ada Lovelace", "12 St James's Square", "London, SW1Y 4LB", "GB", "+44 20 7946 0000",
		"ada@example.com", "GB987654321",
		"Description", "Qty", "Unit price", "Amount",
		"Pro plan", "4 November 2026 – 4 December 2026", "2", "£15.00", "£30.00",
		"Subtotal\n£30.00", "Total\n£30.00", "Amount paid\n£30.00", "Amount due\n£0.00",
		"Acme Tools Ltd – ACME-0042", "Page 1 of 1",
	)
	if strings.Contains(got.all(), "Tax") {
		t.Errorf("an invoice without tax shows a tax column:\n%s", got.all())
	}
}

func TestRenderUsesTheDetailsThatTheAppGives(t *testing.T) {
	t.Parallel()
	s := newStub(t)
	s.addLine("Seat", 1, 900)
	s.totals(900, 0)

	got := render(t, s, Options{
		Vendor: Party{
			Name: "Example Studio", Address: []string{"1 High Street", "Bristol BS1 1AA"}, Phone: "0117 000 0000",
			Email: "billing@example.com", URL: "https://example.com", TaxIDs: []string{"VAT GB111222333"},
			Extra: []string{"Registered in England, company 01234567"},
		},
		Customer:   Party{Name: "Grace Hopper", Address: []string{"Arlington"}, Extra: []string{"PO 7781"}},
		Paper:      Letter,
		DateLayout: "2006-01-02",
		Location:   time.FixedZone("UTC-12", -12*3600),
	})
	all := got.all()
	wantText(t, all, "Example Studio", "1 High Street", "Bristol BS1 1AA", "0117 000 0000", "billing@example.com",
		"https://example.com", "VAT GB111222333", "Registered in England, company 01234567",
		"Grace Hopper", "Arlington", "PO 7781", "Date of issue\n2026-12-03", "Status\nOpen")
	for _, gone := range []string{"Acme Tools Ltd", "Ada Lovelace", "GB987654321"} {
		if strings.Contains(all, gone) {
			t.Errorf("text contains %q from the invoice", gone)
		}
	}
}

func TestRenderLetterPaper(t *testing.T) {
	t.Parallel()
	s := newStub(t)
	s.addLine("Seat", 1, 900)
	inv := s.open(t)
	var buf bytes.Buffer
	if err := Render(t.Context(), &buf, inv, Options{Paper: Letter}); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(buf.Bytes(), []byte("/MediaBox [0 0 612 792]")) {
		t.Fatal("Letter paper is not 612 by 792 points")
	}
}

func TestRenderMultiPageInvoice(t *testing.T) {
	t.Parallel()
	s := newStub(t)
	for i := 1; i <= 150; i++ {
		s.addLine(fmt.Sprintf("Usage item %03d", i), int64(i), 100)
	}
	s.totals(s.invoice["subtotal"].(int), 0)

	got := render(t, s, Options{})
	n := len(got.pages)
	if n < 3 {
		t.Fatalf("pages = %d, want at least 3", n)
	}
	for i, p := range got.pages {
		wantText(t, p, fmt.Sprintf("Page %d of %d", i+1, n), "Description\nQty\nUnit price\nAmount")
	}
	all := got.all()
	for i := 1; i <= 150; i++ {
		if c := strings.Count(all, fmt.Sprintf("Usage item %03d\n", i)); c != 1 {
			t.Fatalf("Usage item %03d appears %d times", i, c)
		}
	}
	wantText(t, got.pages[n-1], "Amount due\n£11,325.00")
	if strings.Contains(got.pages[0], "Amount due") {
		t.Error("the totals start on the first page")
	}

	var lineRequests []string
	for _, p := range s.paths {
		if strings.HasPrefix(p, "/v1/invoices/in_test/lines?") {
			lineRequests = append(lineRequests, p)
		}
	}
	if len(lineRequests) != 2 || !strings.Contains(lineRequests[1], "starting_after=il_100") ||
		!strings.Contains(lineRequests[0], "limit=100") {
		t.Fatalf("line requests = %v", lineRequests)
	}
}

func TestRenderDiscounts(t *testing.T) {
	t.Parallel()
	s := newStub(t)
	s.addLine("Team plan", 1, 5000)
	percent := map[string]any{
		"id": "di_1", "object": "discount", "start": issued.Unix(),
		"source": map[string]any{"type": "coupon", "coupon": map[string]any{
			"id": "SUMMER", "object": "coupon", "name": "Summer sale", "percent_off": 10, "duration": "once",
		}},
	}
	amount := map[string]any{
		"id": "di_2", "object": "discount", "start": issued.Unix(),
		"source": map[string]any{"type": "coupon", "coupon": map[string]any{
			"id": "WELCOME", "object": "coupon", "name": "Welcome", "amount_off": 500, "currency": "gbp", "duration": "once",
		}},
	}
	// A line discount is in the totals but not in the invoice's discounts.
	line := map[string]any{"id": "di_3", "object": "discount", "start": issued.Unix()}
	s.invoice["discounts"] = []any{percent, amount}
	s.invoice["total_discount_amounts"] = []any{
		map[string]any{"amount": 500, "discount": percent},
		map[string]any{"amount": 500, "discount": amount},
		map[string]any{"amount": 100, "discount": line},
	}
	s.invoice["starting_balance"] = -1000
	s.invoice["ending_balance"] = 0
	s.totals(3900, 0)
	s.invoice["amount_due"] = 2900

	got := render(t, s, Options{})
	wantText(t, got.all(),
		"Subtotal\n£50.00", "Summer sale (10% off)\n-£5.00", "Welcome (£5.00 off)\n-£5.00", "Discount\n-£1.00",
		"Total\n£39.00", "Balance applied\n-£10.00", "Amount due\n£29.00",
	)
}

func TestRenderTaxes(t *testing.T) {
	t.Parallel()
	s := newStub(t)
	vat := taxRate("txr_vat", "VAT", 20, false)
	levy := taxRate("txr_levy", "Levy", 5, true)
	s.addLine("Licence", 1, 10500, lineTaxOf(levy, 10000, 500), lineTaxOf(vat, 10000, 2000))
	s.addLine("Support", 1, 2000, lineTaxOf(vat, 2000, 400))
	s.invoice["total_taxes"] = []any{
		map[string]any{"amount": 500, "taxable_amount": 10000, "tax_behavior": "inclusive", "type": "tax_rate_details",
			"tax_rate_details": map[string]any{"tax_rate": levy}},
		map[string]any{"amount": 2400, "taxable_amount": 12000, "tax_behavior": "exclusive", "type": "tax_rate_details",
			"tax_rate_details": map[string]any{"tax_rate": vat}},
	}
	s.invoice["customer_tax_exempt"] = "reverse"
	s.totals(14900, 0)

	got := render(t, s, Options{})
	wantText(t, got.all(),
		"Description\nQty\nUnit price\nTax\nAmount",
		"Licence\n4 November 2026 – 4 December 2026\n1\n£100.00\n5% incl. + 20%\n£105.00",
		"Support\n4 November 2026 – 4 December 2026\n1\n£20.00\n20%\n£20.00",
		"Levy UK 5% (included)\n£5.00", "VAT UK 20%\n£24.00", "Total\n£149.00",
		"Reverse charge: the customer accounts for the tax on this invoice.",
	)
}

func TestRenderReplacesCharactersOutsideTheFontSafely(t *testing.T) {
	t.Parallel()
	s := newStub(t)
	s.invoice["currency"] = "inr"
	s.invoice["customer_name"] = "Zoë Ωmega 李 (Ltd) \\ ok"
	s.invoice["description"] = "Thanks – “quoted” €10\x07"
	s.addLine("Plan", 1, 150000)
	s.lines[0]["currency"] = "inr"
	s.totals(150000, 0)

	got := render(t, s, Options{})
	wantText(t, got.all(),
		"Zoë ?mega ? (Ltd) \\ ok", "Thanks – “quoted” €10?", "INR 1,500.00", "Amount due\nINR 1,500.00",
	)
}

func TestRenderFailsWithoutWriting(t *testing.T) {
	t.Parallel()
	s := newStub(t)
	inv := s.open(t)
	s.fail = true
	var buf bytes.Buffer
	if err := Render(t.Context(), &buf, inv, Options{}); err == nil || buf.Len() != 0 {
		t.Fatalf("Render = %v with %d bytes, want an error and no output", err, buf.Len())
	}
	rec := httptest.NewRecorder()
	if err := Download(t.Context(), rec, inv, "", Options{}); err == nil || rec.Body.Len() != 0 || rec.Header().Get("Content-Type") != "" {
		t.Fatalf("Download = %v, body %d bytes, headers %v", err, rec.Body.Len(), rec.Header())
	}
}

func TestDownload(t *testing.T) {
	t.Parallel()
	tests := []struct{ name, want string }{
		{"", "invoice-2026-12-04-ACME-0042.pdf"},
		{"receipt", "receipt.pdf"},
		{"Receipt.PDF", "Receipt.pdf"},
		{"../../etc/passwd", "etc-passwd.pdf"},
		{`a"b;c` + "\r\nX-Evil: 1", "a-b-c-X-Evil-1.pdf"},
		{"Zoë's invoice", "Zo-s-invoice.pdf"},
		{"???", "invoice-2026-12-04-ACME-0042.pdf"},
	}
	s := newStub(t)
	s.addLine("Seat", 1, 900)
	inv := s.open(t)
	for _, tt := range tests {
		rec := httptest.NewRecorder()
		if err := Download(t.Context(), rec, inv, tt.name, Options{}); err != nil {
			t.Fatalf("Download(%q): %v", tt.name, err)
		}
		h := rec.Header()
		if rec.Code != http.StatusOK || h.Get("Content-Type") != "application/pdf" || h.Get("Cache-Control") != "private, no-store" {
			t.Fatalf("Download(%q) = %d %v", tt.name, rec.Code, h)
		}
		if got := h.Get("Content-Disposition"); got != `attachment; filename="`+tt.want+`"` {
			t.Errorf("Download(%q) Content-Disposition = %q, want file %q", tt.name, got, tt.want)
		}
		if h.Get("Content-Length") != fmt.Sprint(rec.Body.Len()) {
			t.Errorf("Content-Length = %s, body %d bytes", h.Get("Content-Length"), rec.Body.Len())
		}
		parsePDF(t, rec.Body.Bytes())
	}
}

func TestFileNameWithoutNumber(t *testing.T) {
	t.Parallel()
	s := newStub(t)
	delete(s.invoice, "number")
	s.invoice["status"] = "draft"
	if got := FileName(s.open(t)); got != "invoice-2026-12-04.pdf" {
		t.Fatalf("FileName = %q", got)
	}
}
