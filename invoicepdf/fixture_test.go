package invoicepdf

import (
	"bytes"
	"compress/zlib"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	cashier "github.com/rezaulhreza/cashier-stripe-go"
	"github.com/rezaulhreza/cashier-stripe-go/cashiertest"
	"github.com/stripe/stripe-go/v87"
)

type testUser struct {
	ID int64
	cashier.Billable
}

func (u *testUser) BillableKey() any { return u.ID }

var (
	issued = time.Date(2026, 12, 4, 9, 30, 0, 0, time.UTC)
	start  = time.Date(2026, 11, 4, 0, 0, 0, 0, time.UTC)
)

// stub serves one invoice and its lines as Stripe would, and records the
// requests.
type stub struct {
	t       *testing.T
	mu      sync.Mutex
	invoice map[string]any
	lines   []map[string]any
	fail    bool
	paths   []string
}

func newStub(t *testing.T) *stub {
	t.Helper()
	return &stub{t: t, invoice: baseInvoice()}
}

func (s *stub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.paths = append(s.paths, r.URL.Path+"?"+r.URL.RawQuery)
	w.Header().Set("Content-Type", "application/json")
	if s.fail && r.URL.Path != "/v1/invoices/in_test" {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, `{"error":{"type":"api_error","message":"boom"}}`)
		return
	}
	var body any
	switch r.URL.Path {
	case "/v1/invoices/in_test":
		body = s.invoice
	case "/v1/invoices/in_test/lines":
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		if limit == 0 {
			limit = 10
		}
		from := 0
		if after := r.URL.Query().Get("starting_after"); after != "" {
			for i, l := range s.lines {
				if l["id"] == after {
					from = i + 1
				}
			}
		}
		end := min(from+limit, len(s.lines))
		body = map[string]any{"object": "list", "data": s.lines[from:end], "has_more": end < len(s.lines)}
	default:
		s.t.Errorf("unexpected request %s %s", r.Method, r.URL)
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"error":{"type":"invalid_request_error","message":"not found"}}`)
		return
	}
	if err := json.NewEncoder(w).Encode(body); err != nil {
		s.t.Error(err)
	}
}

// invoice returns the stub's invoice as the client returns it.
func (s *stub) open(t *testing.T) *cashier.Invoice {
	t.Helper()
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	store := cashiertest.NewMemoryStore()
	store.AddBillable(int64(1))
	c, err := cashier.New[*testUser](cashier.Config{Secret: "sk_test_123", Backends: stripe.NewBackendsWithConfig(&stripe.BackendConfig{
		URL:               stripe.String(srv.URL),
		MaxNetworkRetries: stripe.Int64(0),
		LeveledLogger:     &stripe.LeveledLogger{Level: stripe.LevelNull},
	})}, store)
	if err != nil {
		t.Fatal(err)
	}
	id := "cus_test"
	inv, err := c.For(&testUser{ID: 1, Billable: cashier.Billable{StripeID: &id}}).FindInvoice(t.Context(), "in_test")
	if err != nil || inv == nil {
		t.Fatalf("FindInvoice = %v, %v", inv, err)
	}
	return inv
}

func baseInvoice() map[string]any {
	return map[string]any{
		"id": "in_test", "object": "invoice", "customer": "cus_test", "currency": "gbp", "number": "ACME-0042",
		"created": issued.Unix(), "due_date": issued.AddDate(0, 0, 14).Unix(), "status": "open",
		"collection_method": "send_invoice", "account_name": "Acme Tools Ltd",
		"account_tax_ids": []any{map[string]any{"id": "txi_1", "object": "tax_id", "type": "gb_vat", "value": "GB123456789"}},
		"customer_name":   "Ada Lovelace", "customer_email": "ada@example.com", "customer_phone": "+44 20 7946 0000",
		"customer_address": map[string]any{
			"line1": "12 St James's Square", "city": "London", "postal_code": "SW1Y 4LB", "country": "GB",
		},
		"customer_tax_ids":    []any{map[string]any{"type": "gb_vat", "value": "GB987654321"}},
		"customer_tax_exempt": "none",
		"subtotal":            0, "total": 0, "amount_due": 0, "amount_paid": 0,
		"discounts":              []any{},
		"total_discount_amounts": []any{},
		"total_taxes":            []any{},
		"lines":                  map[string]any{"object": "list", "data": []any{}, "has_more": false},
	}
}

// addLine adds a subscription line of quantity units at unit pence.
func (s *stub) addLine(description string, quantity, unit int64, taxes ...map[string]any) {
	n := len(s.lines) + 1
	amount := quantity * unit
	l := map[string]any{
		"id": fmt.Sprintf("il_%d", n), "object": "line_item", "amount": amount, "currency": "gbp",
		"description": description, "quantity": quantity, "subtotal": amount,
		"period": map[string]any{"start": start.Unix(), "end": issued.Unix()},
		"pricing": map[string]any{
			"type": "price_details", "unit_amount_decimal": strconv.FormatInt(unit, 10),
			"price_details": map[string]any{"price": "price_1", "product": "prod_1"},
		},
		"parent": map[string]any{
			"type": "subscription_item_details",
			"subscription_item_details": map[string]any{
				"subscription": "sub_1", "subscription_item": "si_1", "proration": false,
			},
		},
		"taxes": taxes,
	}
	if taxes == nil {
		l["taxes"] = []any{}
	}
	s.lines = append(s.lines, l)
	s.invoice["subtotal"] = s.invoice["subtotal"].(int) + int(amount)
}

// totals sets the invoice totals.
func (s *stub) totals(total, paid int) {
	s.invoice["total"] = total
	s.invoice["amount_paid"] = paid
	s.invoice["amount_due"] = total - paid
	if paid == total {
		s.invoice["status"] = "paid"
		s.invoice["status_transitions"] = map[string]any{"paid_at": issued.Add(time.Hour).Unix()}
	}
}

func taxRate(id, name string, percentage float64, inclusive bool) map[string]any {
	return map[string]any{
		"id": id, "object": "tax_rate", "display_name": name, "percentage": percentage,
		"inclusive": inclusive, "jurisdiction": "UK", "active": true,
	}
}

func lineTaxOf(rate map[string]any, taxable, amount int64) map[string]any {
	behaviour := "exclusive"
	if rate["inclusive"] == true {
		behaviour = "inclusive"
	}
	return map[string]any{
		"amount": amount, "taxable_amount": taxable, "tax_behavior": behaviour, "taxability_reason": "standard_rated",
		"type": "tax_rate_details", "tax_rate_details": map[string]any{"tax_rate": rate},
	}
}

// parsed is what a test reads back from a PDF file.
type parsed struct {
	pages []string // the text of each page, one line per text operator
}

func (p parsed) all() string { return strings.Join(p.pages, "\n") }

var (
	startxrefRe = regexp.MustCompile(`startxref\n(\d+)\n%%EOF\n$`)
	countRe     = regexp.MustCompile(`/Type /Pages /Kids \[([^\]]*)\] /Count (\d+)`)
	streamRe    = regexp.MustCompile(`(\d+) 0 obj\n<< /Length (\d+) /Filter /FlateDecode >>\nstream\n`)
	tjRe        = regexp.MustCompile(`\(((?:\\.|[^\\)])*)\) Tj`)
	octalRe     = regexp.MustCompile(`\\([0-7]{3}|.)`)
)

// parsePDF checks the file structure of b: header, objects at the offsets
// in the cross-reference table, trailer and page count. It returns the text
// of each page.
func parsePDF(t *testing.T, b []byte) parsed {
	t.Helper()
	if !bytes.HasPrefix(b, []byte("%PDF-1.4\n")) {
		t.Fatalf("header = %q", b[:min(len(b), 16)])
	}
	m := startxrefRe.FindSubmatch(b)
	if m == nil {
		t.Fatalf("no startxref at the end: %q", b[max(0, len(b)-40):])
	}
	xref, _ := strconv.Atoi(string(m[1]))
	table := string(b[xref:])
	if !strings.HasPrefix(table, "xref\n0 ") {
		t.Fatalf("startxref %d does not point at the xref table", xref)
	}
	var size int
	if _, err := fmt.Sscanf(table, "xref\n0 %d\n", &size); err != nil {
		t.Fatal(err)
	}
	entries := strings.SplitN(table[strings.Index(table, "\n0000000000"):], "\n", size+2)[1 : size+1]
	if entries[0] != "0000000000 65535 f\r" {
		t.Fatalf("first xref entry = %q", entries[0])
	}
	for n := 1; n < size; n++ {
		off, err := strconv.Atoi(entries[n][:10])
		if err != nil || len(entries[n]) != 19 {
			t.Fatalf("xref entry %d = %q", n, entries[n])
		}
		if want := fmt.Sprintf("%d 0 obj\n", n); !bytes.HasPrefix(b[off:], []byte(want)) {
			t.Fatalf("object %d is not at offset %d", n, off)
		}
	}
	if !strings.Contains(table, fmt.Sprintf("trailer\n<< /Size %d /Root 1 0 R /Info 5 0 R >>", size)) {
		t.Fatalf("trailer = %q", table)
	}

	pm := countRe.FindSubmatch(b)
	if pm == nil {
		t.Fatal("no page tree")
	}
	count, _ := strconv.Atoi(string(pm[2]))
	if kids := strings.Count(string(pm[1]), " 0 R"); kids != count {
		t.Fatalf("page tree has %d kids and /Count %d", kids, count)
	}
	if pages := bytes.Count(b, []byte("/Type /Page /Parent")); pages != count {
		t.Fatalf("%d page objects, /Count %d", pages, count)
	}

	var out parsed
	for _, sm := range streamRe.FindAllSubmatchIndex(b, -1) {
		length, _ := strconv.Atoi(string(b[sm[4]:sm[5]]))
		data := b[sm[1] : sm[1]+length]
		if !bytes.HasPrefix(b[sm[1]+length:], []byte("\nendstream\nendobj\n")) {
			t.Fatal("stream /Length does not match the data")
		}
		zr, err := zlib.NewReader(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		ops, err := io.ReadAll(zr)
		if err != nil {
			t.Fatal(err)
		}
		var lines []string
		for _, tm := range tjRe.FindAllSubmatch(ops, -1) {
			lines = append(lines, decodeLiteral(tm[1]))
		}
		out.pages = append(out.pages, strings.Join(lines, "\n"))
	}
	if len(out.pages) != count {
		t.Fatalf("%d content streams, %d pages", len(out.pages), count)
	}
	return out
}

// decodeLiteral undoes the escapes of a PDF literal string and decodes the
// WinAnsi bytes.
func decodeLiteral(s []byte) string {
	raw := octalRe.ReplaceAllFunc(s, func(m []byte) []byte {
		if len(m) == 4 {
			v, _ := strconv.ParseUint(string(m[1:]), 8, 8)
			return []byte{byte(v)}
		}
		return m[1:]
	})
	var b strings.Builder
	for _, c := range raw {
		b.WriteRune(decodeByte(c))
	}
	return b.String()
}

func decodeByte(c byte) rune {
	for r := rune(0); r < 0x2200; r++ {
		if got, ok := winAnsiByte(r); ok && got == c && r != '\t' {
			return r
		}
	}
	return '�'
}
