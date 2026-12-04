package cashier_test

import (
	"encoding/json"
	"errors"
	"html/template"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	cashier "github.com/rezaulhreza/cashier-stripe-go"
	"github.com/rezaulhreza/cashier-stripe-go/cashiertest"
	"github.com/stripe/stripe-go/v87"
)

// paymentPageClient returns a client on a fake Stripe with a publishable key
// and a customer for u.
func paymentPageClient(t *testing.T, edits ...func(*cashier.Config)) (*cashier.Cashier[*user], *cashiertest.FakeStripe, *user) {
	t.Helper()
	fake := cashiertest.NewFakeStripe()
	cfg := cashier.Config{Secret: "sk_test_fake", Key: "pk_test_fake", Backends: fake.Backends()}
	for _, edit := range edits {
		edit(&cfg)
	}
	c, err := cashier.New[*user](cfg, storeWithKey1())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	u := &user{ID: 1, Name: "Ada Lovelace", Email: "ada@example.com"}
	if _, err := c.For(u).CreateAsStripeCustomer(t.Context(), nil); err != nil {
		t.Fatalf("CreateAsStripeCustomer: %v", err)
	}
	return c, fake, u
}

// servePaymentPage sends a GET for target through a ServeMux with the
// handler on "GET /stripe/payment/{id}".
func servePaymentPage(c *cashier.Cashier[*user], method, target string) *httptest.ResponseRecorder {
	mux := http.NewServeMux()
	mux.Handle("/stripe/payment/{id}", c.PaymentHandler())
	mux.Handle("/stripe/payment", c.PaymentHandler())
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(method, target, nil))
	return rec
}

// pageData reads the JSON that the built-in page passes to its script.
func pageData(t *testing.T, html string) map[string]any {
	t.Helper()
	const open = `<script type="application/json" id="payment-data">`
	_, rest, ok := strings.Cut(html, open)
	if !ok {
		t.Fatalf("page has no payment data:\n%s", html)
	}
	raw, _, _ := strings.Cut(rest, "</script>")
	var data map[string]any
	if err := json.Unmarshal([]byte(raw), &data); err != nil {
		t.Fatalf("payment data %q: %v", raw, err)
	}
	return data
}

func TestRedirectCheck(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, requestURL, redirect string
		allowed                    []string
		ok                         bool
	}{
		{"hosts match", "http://foo.com/stripe/payment", "http://foo.com/bar", nil, true},
		{"host mismatch", "http://baz.com/stripe/payment", "http://foo.com/bar", nil, false},
		{"non-http scheme", "http://foo.com/stripe/payment", "ftp://foo.com/bar", nil, false},
		{"relative URL", "http://baz.com/stripe/payment", "/foo/bar", nil, true},
		{"no redirect", "http://baz.com/stripe/payment", "", nil, true},
		{"relative path without slash", "http://baz.com/stripe/payment", "orders?id=1", nil, true},
		{"https and another port", "http://foo.com:8080/stripe/payment", "https://FOO.com:8443/bar", nil, true},
		{"allowed host", "http://foo.com/stripe/payment", "https://app.foo.com/bar", []string{"app.foo.com"}, true},
		{"host-relative URL", "http://foo.com/stripe/payment", "//evil.example/bar", nil, false},
		{"host-relative URL to the same host", "http://foo.com/stripe/payment", "//foo.com/bar", nil, true},
		{"three slashes", "http://foo.com/stripe/payment", "///evil.example/bar", nil, false},
		{"back slash", "http://foo.com/stripe/payment", "/\\evil.example/bar", nil, false},
		{"scheme without slashes", "http://foo.com/stripe/payment", "https:evil.example", nil, false},
		{"scheme with one slash", "http://foo.com/stripe/payment", "https:/evil.example", nil, false},
		{"leading space", "http://foo.com/stripe/payment", " //evil.example", nil, false},
		{"tab inside", "http://foo.com/stripe/payment", "/\t/evil.example", nil, false},
		{"javascript", "http://foo.com/stripe/payment", "javascript:alert(1)", nil, false},
		{"user info", "http://foo.com/stripe/payment", "https://foo.com@evil.example/", nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r := httptest.NewRequest(http.MethodGet, tt.requestURL, nil)
			err := cashier.CheckRedirect(r, tt.redirect, tt.allowed)
			if tt.ok && err != nil {
				t.Fatalf("CheckRedirect(%q) = %v, want nil", tt.redirect, err)
			}
			if !tt.ok && !errors.Is(err, cashier.ErrInvalidRedirect) {
				t.Fatalf("CheckRedirect(%q) = %v, want ErrInvalidRedirect", tt.redirect, err)
			}
		})
	}
}

func TestPaymentPageIgnoresAnUnsupportedPaymentMethodType(t *testing.T) {
	t.Parallel()
	c, _, u := paymentPageClient(t)
	p, err := c.For(u).PayWith(t.Context(), 1000, []string{"card", "ideal"}, cashier.Options{"currency": "eur"})
	if err != nil {
		t.Fatalf("PayWith: %v", err)
	}
	rec := servePaymentPage(c, http.MethodGet, "/stripe/payment/"+p.PaymentIntent.ID+"?payment_method_type="+url.QueryEscape(`card\`))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
	}
	if data := pageData(t, rec.Body.String()); data["type"] != "" {
		t.Fatalf("type = %v, want empty", data["type"])
	}
}

func TestPaymentPageOffersASupportedPaymentMethodTypeFirst(t *testing.T) {
	t.Parallel()
	c, _, u := paymentPageClient(t)
	p, err := c.For(u).PayWith(t.Context(), 1000, []string{"card", "ideal"}, cashier.Options{"currency": "eur"})
	if err != nil {
		t.Fatalf("PayWith: %v", err)
	}
	rec := servePaymentPage(c, http.MethodGet, "/stripe/payment/"+p.PaymentIntent.ID+"?payment_method_type=ideal")
	if data := pageData(t, rec.Body.String()); data["type"] != "ideal" {
		t.Fatalf("type = %v, want ideal", data["type"])
	}
}

func TestPaymentPageForAPaymentThatNeedsAnAction(t *testing.T) {
	t.Parallel()
	c, _, u := paymentPageClient(t)
	p, err := c.For(u).Charge(t.Context(), 1500, "pm_card_threeDSecure2Required", nil)
	if !errors.Is(err, cashier.ErrIncompletePayment) {
		t.Fatalf("Charge error = %v, want an incomplete payment", err)
	}
	rec := servePaymentPage(c, http.MethodGet, "/stripe/payment/"+p.PaymentIntent.ID+"?redirect=%2Forders")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
	}
	h := rec.Header()
	if h.Get("Content-Type") != "text/html; charset=utf-8" || h.Get("Cache-Control") != "no-store" {
		t.Fatalf("headers = %v", h)
	}
	body := rec.Body.String()
	want := map[string]any{
		"key": "pk_test_fake", "clientSecret": p.ClientSecret(), "status": "requires_action",
		"type": "", "name": "Ada Lovelace", "email": "ada@example.com", "redirect": "/orders",
	}
	data := pageData(t, body)
	for k, v := range want {
		if data[k] != v {
			t.Errorf("data[%q] = %v, want %v", k, data[k], v)
		}
	}
	for _, s := range []string{"$15.00", `<section data-status="requires_action requires_confirmation">`, `href="/orders"`, `<script src="https://js.stripe.com/endive/stripe.js">`} {
		if !strings.Contains(body, s) {
			t.Errorf("page does not contain %q", s)
		}
	}
	if !strings.Contains(body, `<section data-status="succeeded" hidden>`) {
		t.Error("the succeeded section is not hidden")
	}
}

func TestPaymentPageShowsTheStatus(t *testing.T) {
	t.Parallel()
	c, _, u := paymentPageClient(t)
	ctx := t.Context()
	succeeded, err := c.For(u).Charge(ctx, 1000, "pm_card_visa", nil)
	if err != nil {
		t.Fatalf("Charge: %v", err)
	}
	canceled, err := c.For(u).Pay(ctx, 1000, nil)
	if err != nil {
		t.Fatalf("Pay: %v", err)
	}
	if err := canceled.Cancel(ctx, nil); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	for _, p := range []*cashier.Payment{succeeded, canceled} {
		status := string(p.PaymentIntent.Status)
		rec := servePaymentPage(c, http.MethodGet, "/stripe/payment/"+p.PaymentIntent.ID)
		body := rec.Body.String()
		if !strings.Contains(body, `<section data-status="`+status+`">`) {
			t.Errorf("%s: the section is hidden", status)
		}
		if !strings.Contains(body, `<form id="pay-form" data-status="requires_payment_method" hidden>`) {
			t.Errorf("%s: the payment form is shown", status)
		}
	}
}

func TestPaymentPageReadsTheIDFromTheQuery(t *testing.T) {
	t.Parallel()
	c, _, u := paymentPageClient(t)
	p, err := c.For(u).Pay(t.Context(), 1000, nil)
	if err != nil {
		t.Fatalf("Pay: %v", err)
	}
	rec := servePaymentPage(c, http.MethodGet, "/stripe/payment?payment_intent="+p.PaymentIntent.ID)
	if rec.Code != http.StatusOK || pageData(t, rec.Body.String())["status"] != "requires_payment_method" {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
	}
}

func TestPaymentPageShowsAFailedRedirect(t *testing.T) {
	t.Parallel()
	c, _, u := paymentPageClient(t)
	p, err := c.For(u).Pay(t.Context(), 1000, nil)
	if err != nil {
		t.Fatalf("Pay: %v", err)
	}
	r := httptest.NewRequest(http.MethodGet, "/stripe/payment/x?redirect_status=failed&payment_intent_client_secret=s", nil)
	page, err := c.PaymentPage(r, p.PaymentIntent.ID)
	if err != nil {
		t.Fatalf("PaymentPage: %v", err)
	}
	if page.ErrorMessage == "" || page.RedirectURL != "/" || page.Amount != "$10.00" || page.Payment.PaymentIntent.Customer.Email != "ada@example.com" {
		t.Fatalf("page = %+v", page)
	}
}

func TestPaymentPageErrors(t *testing.T) {
	t.Parallel()
	c, _, u := paymentPageClient(t)
	p, err := c.For(u).Pay(t.Context(), 1000, nil)
	if err != nil {
		t.Fatalf("Pay: %v", err)
	}
	id := p.PaymentIntent.ID

	tests := []struct {
		name, method, target string
		status               int
	}{
		{"unknown payment", http.MethodGet, "/stripe/payment/pi_missing", http.StatusNotFound},
		{"no payment ID", http.MethodGet, "/stripe/payment", http.StatusNotFound},
		{"payment ID that is not a path segment", http.MethodGet, "/stripe/payment?payment_intent=..", http.StatusNotFound},
		{"redirect to another site", http.MethodGet, "/stripe/payment/" + id + "?redirect=https%3A%2F%2Fevil.example%2F", http.StatusForbidden},
		{"POST", http.MethodPost, "/stripe/payment/" + id, http.StatusMethodNotAllowed},
		{"HEAD", http.MethodHead, "/stripe/payment/" + id, http.StatusOK},
	}
	for _, tt := range tests {
		rec := servePaymentPage(c, tt.method, tt.target)
		if rec.Code != tt.status {
			t.Errorf("%s: status = %d, want %d", tt.name, rec.Code, tt.status)
		}
	}
	if rec := servePaymentPage(c, http.MethodPost, "/stripe/payment/"+id); rec.Header().Get("Allow") != "GET, HEAD" {
		t.Errorf("Allow = %q", rec.Header().Get("Allow"))
	}

	noKey, _, _ := paymentPageClient(t, func(cfg *cashier.Config) { cfg.Key = " " })
	if rec := servePaymentPage(noKey, http.MethodGet, "/stripe/payment/"+id); rec.Code != http.StatusInternalServerError {
		t.Errorf("no publishable key: status = %d, want 500", rec.Code)
	}
	_, err = noKey.PaymentPage(httptest.NewRequest(http.MethodGet, "/", nil), id)
	if !errors.Is(err, cashier.ErrMissingConfig) {
		t.Errorf("no publishable key: error = %v, want ErrMissingConfig", err)
	}
}

func TestPaymentPageAllowsConfiguredRedirectHosts(t *testing.T) {
	t.Parallel()
	c, _, u := paymentPageClient(t, func(cfg *cashier.Config) { cfg.PaymentRedirectHosts = []string{"app.example.com"} })
	p, err := c.For(u).Pay(t.Context(), 1000, nil)
	if err != nil {
		t.Fatalf("Pay: %v", err)
	}
	rec := servePaymentPage(c, http.MethodGet, "/stripe/payment/"+p.PaymentIntent.ID+"?redirect="+url.QueryEscape("https://app.example.com/billing"))
	if rec.Code != http.StatusOK || pageData(t, rec.Body.String())["redirect"] != "https://app.example.com/billing" {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
	}
}

func TestPaymentPageEscapesTheRedirectURL(t *testing.T) {
	t.Parallel()
	c, _, u := paymentPageClient(t)
	p, err := c.For(u).Pay(t.Context(), 1000, nil)
	if err != nil {
		t.Fatalf("Pay: %v", err)
	}
	redirect := `/done?x="></a></script><script>alert(1)</script>`
	rec := servePaymentPage(c, http.MethodGet, "/stripe/payment/"+p.PaymentIntent.ID+"?redirect="+url.QueryEscape(redirect))
	body := rec.Body.String()
	if rec.Code != http.StatusOK || strings.Contains(body, "<script>alert(1)") {
		t.Fatalf("status = %d, body %s", rec.Code, body)
	}
	if got := pageData(t, body)["redirect"]; got != redirect {
		t.Fatalf("redirect = %v, want %v", got, redirect)
	}
}

func TestPaymentPageUsesTheConfiguredTemplate(t *testing.T) {
	t.Parallel()
	tmpl := template.Must(template.New("mine").Parse(`{{.PaymentID}} {{.Amount}} {{.Status}}`))
	c, _, u := paymentPageClient(t, func(cfg *cashier.Config) { cfg.PaymentTemplate = tmpl })
	p, err := c.For(u).Pay(t.Context(), 1000, nil)
	if err != nil {
		t.Fatalf("Pay: %v", err)
	}
	rec := servePaymentPage(c, http.MethodGet, "/stripe/payment/"+p.PaymentIntent.ID)
	if want := p.PaymentIntent.ID + " $10.00 requires_payment_method"; rec.Body.String() != want {
		t.Fatalf("body = %q, want %q", rec.Body, want)
	}

	broken := template.Must(template.New("broken").Parse(`{{.Missing}}`))
	c, _, u = paymentPageClient(t, func(cfg *cashier.Config) { cfg.PaymentTemplate = broken })
	if p, err = c.For(u).Pay(t.Context(), 1000, nil); err != nil {
		t.Fatalf("Pay: %v", err)
	}
	if rec := servePaymentPage(c, http.MethodGet, "/stripe/payment/"+p.PaymentIntent.ID); rec.Code != http.StatusInternalServerError || strings.Contains(rec.Body.String(), "$10.00") {
		t.Fatalf("broken template: status = %d, body %q", rec.Code, rec.Body)
	}
}

func TestPaymentConfirmationURL(t *testing.T) {
	t.Parallel()
	c, _, u := paymentPageClient(t, func(cfg *cashier.Config) { cfg.PaymentPageURL = "https://example.com/stripe/payment/" })
	p, err := c.For(u).Pay(t.Context(), 1000, nil)
	if err != nil {
		t.Fatalf("Pay: %v", err)
	}
	got, err := p.ConfirmationURL("")
	if want := "https://example.com/stripe/payment/" + p.PaymentIntent.ID; err != nil || got != want {
		t.Fatalf("ConfirmationURL() = %q, %v, want %q", got, err, want)
	}
	got, err = p.ConfirmationURL("/orders?id=7")
	if want := "https://example.com/stripe/payment/" + p.PaymentIntent.ID + "?redirect=%2Forders%3Fid%3D7"; err != nil || got != want {
		t.Fatalf("ConfirmationURL(redirect) = %q, %v, want %q", got, err, want)
	}

	plain, _, pu := paymentPageClient(t)
	p, err = plain.For(pu).Pay(t.Context(), 1000, nil)
	if err != nil {
		t.Fatalf("Pay: %v", err)
	}
	if _, err := p.ConfirmationURL(""); !errors.Is(err, cashier.ErrMissingConfig) {
		t.Fatalf("no PaymentPageURL: error = %v, want ErrMissingConfig", err)
	}
	detached := &cashier.Payment{PaymentIntent: &stripe.PaymentIntent{ID: "pi_1"}}
	if _, err := detached.ConfirmationURL(""); !errors.Is(err, cashier.ErrDetached) {
		t.Fatalf("detached: error = %v, want ErrDetached", err)
	}
}
