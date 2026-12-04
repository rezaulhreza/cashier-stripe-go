package cashier

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/stripe/stripe-go/v87"
)

//go:embed payment_page.html
var paymentPageHTML string

// PaymentPage is the data of the payment confirmation page, where a customer
// completes a payment that needs them, for example for 3D Secure. Build it
// with [Cashier.PaymentPage] to render a template of your own, or serve the
// built-in page with [Cashier.PaymentHandler].
type PaymentPage struct {
	// StripeKey is the publishable key, from Config.Key, for Stripe.js.
	StripeKey string

	// PaymentID is the ID of the payment intent.
	PaymentID string

	// ClientSecret lets Stripe.js confirm the payment in the browser.
	ClientSecret string

	// Status is the payment intent's status, such as "requires_action".
	Status stripe.PaymentIntentStatus

	// Amount is the amount as text, such as "$10.00".
	Amount string

	// PaymentMethodTypes lists the payment method types that the payment
	// accepts, such as "card".
	PaymentMethodTypes []string

	// PaymentMethodType is the type to offer first: the request's
	// payment_method_type parameter when the payment accepts that type, and
	// empty otherwise.
	PaymentMethodType string

	// Name and Email come from the Stripe customer, to fill in the billing
	// details. They are empty when the payment has no customer.
	Name, Email string

	// RedirectURL is where the customer goes back to: the request's redirect
	// parameter, checked, or "/" when the request has none.
	RedirectURL string

	// ErrorMessage is set when Stripe sent the customer back from a failed
	// confirmation.
	ErrorMessage string

	// Payment is the payment, with its customer and payment method expanded.
	Payment *Payment
}

// PaymentPage builds the data of the payment confirmation page for the
// payment intent paymentID, using these query parameters of r: redirect, the
// URL to go back to; payment_method_type, the type to offer first; and
// redirect_status, which Stripe sets when it sends the customer back.
//
// Anyone who can open the page for a payment can complete it. Payment intent
// IDs are hard to guess, but if the page must be limited to the signed-in
// customer, check that Payment's customer is theirs before you render it.
//
// The error wraps [ErrMissingConfig] when Config.Key is blank,
// [ErrInvalidRedirect] when the redirect URL leads to another site, and
// [ErrPaymentNotFound] when Stripe has no such payment intent or paymentID
// is not usable in a request path. Errors from Stripe pass through.
func (c *Cashier[M]) PaymentPage(r *http.Request, paymentID string) (*PaymentPage, error) {
	if strings.TrimSpace(c.cfg.Key) == "" {
		return nil, fmt.Errorf("%w: Key (the publishable key) is blank", ErrMissingConfig)
	}
	query := r.URL.Query()
	redirect := query.Get("redirect")
	if err := checkRedirect(r, redirect, c.cfg.PaymentRedirectHosts); err != nil {
		return nil, err
	}
	if redirect == "" {
		redirect = "/"
	}

	p, err := c.findPayment(r.Context(), paymentID, "customer", "payment_method")
	if err != nil {
		return nil, err
	}
	pi := p.PaymentIntent
	page := &PaymentPage{
		StripeKey:          c.cfg.Key,
		PaymentID:          pi.ID,
		ClientSecret:       pi.ClientSecret,
		Status:             pi.Status,
		Amount:             p.Amount(),
		PaymentMethodTypes: pi.PaymentMethodTypes,
		RedirectURL:        redirect,
		Payment:            p,
	}
	if t := query.Get("payment_method_type"); slices.Contains(pi.PaymentMethodTypes, t) {
		page.PaymentMethodType = t
	}
	if pi.Customer != nil && !pi.Customer.Deleted {
		page.Name, page.Email = pi.Customer.Name, pi.Customer.Email
	}
	if query.Get("redirect_status") == "failed" {
		page.ErrorMessage = "The payment could not be confirmed. Check the details and try again."
	}
	return page, nil
}

// PaymentHandler returns an [http.Handler] that serves the payment
// confirmation page, built with [Cashier.PaymentPage] and rendered with
// Config.PaymentTemplate or the built-in template. Mount it on a GET route.
// It reads the payment intent ID from the path value "id", as in the
// pattern "GET /stripe/payment/{id}", or else from the query parameter
// "payment_intent".
//
// The built-in page loads Stripe.js from js.stripe.com and confirms the
// payment with the Payment Element, or completes 3D Secure and other extra
// steps. It then shows the result and links back to the redirect URL with
// success=true or success=false, and message when the confirmation failed.
//
// It answers 404 for an unknown payment, 403 for a redirect URL that leads
// to another site, 405 for a method other than GET or HEAD, and 500 for any
// other error, which goes to Config.Logger when it is set. The response is
// not cached, because it holds the payment's client secret.
func (c *Cashier[M]) PaymentHandler() http.Handler {
	tmpl := c.cfg.PaymentTemplate
	var parseErr error
	if tmpl == nil {
		tmpl, parseErr = template.New("payment").Parse(paymentPageHTML)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			c.httpError(w, r, "payment page", http.StatusMethodNotAllowed, nil)
			return
		}
		if parseErr != nil {
			c.httpError(w, r, "payment page", http.StatusInternalServerError, fmt.Errorf("cashier: parse the payment page: %w", parseErr))
			return
		}
		id := r.PathValue("id")
		if id == "" {
			id = r.URL.Query().Get("payment_intent")
		}

		page, err := c.PaymentPage(r, id)
		switch {
		case errors.Is(err, ErrPaymentNotFound):
			c.httpError(w, r, "payment page", http.StatusNotFound, nil)
			return
		case errors.Is(err, ErrInvalidRedirect):
			c.httpError(w, r, "payment page", http.StatusForbidden, err)
			return
		case err != nil:
			c.httpError(w, r, "payment page", http.StatusInternalServerError, err)
			return
		}

		var body bytes.Buffer
		if err := tmpl.Execute(&body, page); err != nil {
			c.httpError(w, r, "payment page", http.StatusInternalServerError, fmt.Errorf("cashier: render the payment page: %w", err))
			return
		}
		h := w.Header()
		h.Set("Content-Type", "text/html; charset=utf-8")
		h.Set("Cache-Control", "no-store")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("X-Frame-Options", "DENY")
		_, _ = body.WriteTo(w)
	})
}

// httpError writes status with its standard text and logs err, when set,
// to Config.Logger, with what the handler serves.
func (c *Cashier[M]) httpError(w http.ResponseWriter, r *http.Request, what string, status int, err error) {
	if err != nil && c.cfg.Logger != nil {
		level := slog.LevelWarn
		if status >= http.StatusInternalServerError {
			level = slog.LevelError
		}
		c.cfg.Logger.LogAttrs(r.Context(), level, "cashier: "+what+" failed",
			slog.Int("status", status), slog.String("error", err.Error()))
	}
	http.Error(w, strings.ToLower(http.StatusText(status)), status)
}

// findPayment fetches a payment intent with the given fields expanded. The
// error wraps [ErrPaymentNotFound] when Stripe has no such payment intent or
// id is not usable in a request path.
func (e *engine) findPayment(ctx context.Context, id string, expand ...string) (*Payment, error) {
	segment, ok := pathSegment(id)
	if !ok {
		return nil, fmt.Errorf("%w: payment intent ID %q is not usable in a request path", ErrPaymentNotFound, id)
	}
	var pi stripe.PaymentIntent
	if err := e.call(ctx, http.MethodGet, "/v1/payment_intents/"+segment, expandOptions(expand), &pi); err != nil {
		if isMissing(err) {
			return nil, fmt.Errorf("%w: %w", ErrPaymentNotFound, err)
		}
		return nil, err
	}
	return newPayment(e, &pi), nil
}

// checkRedirect reports whether redirect, a URL from the request, stays on
// the request's host or a host in allowed. An empty redirect is allowed. A
// URL without a scheme or host is a path on the same site. Anything that a
// browser could read as another site is refused: a scheme other than http or
// https, a host-relative URL such as "//other.example", a back slash, or
// white space or control characters, which browsers strip or ignore.
func checkRedirect(r *http.Request, redirect string, allowed []string) error {
	if redirect == "" {
		return nil
	}
	refuse := func(why string) error {
		return fmt.Errorf("%w: %s: %q", ErrInvalidRedirect, why, redirect)
	}
	if strings.ContainsRune(redirect, '\\') || strings.ContainsFunc(redirect, func(c rune) bool { return c <= ' ' || c == 0x7f }) {
		return refuse("the URL holds a back slash, white space or a control character")
	}
	u, err := url.Parse(redirect)
	if err != nil {
		return refuse("the URL cannot be parsed")
	}
	if u.Scheme == "" && !strings.HasPrefix(redirect, "//") {
		return nil
	}
	if u.Scheme != "" {
		scheme := strings.ToLower(u.Scheme)
		if scheme != "http" && scheme != "https" {
			return refuse("the scheme is not http or https")
		}
		if !strings.HasPrefix(strings.ToLower(redirect), scheme+"://") {
			return refuse("the URL has no host")
		}
	}
	host := u.Hostname()
	if host == "" {
		return refuse("the URL has no host")
	}
	if strings.EqualFold(host, (&url.URL{Host: r.Host}).Hostname()) {
		return nil
	}
	for _, h := range allowed {
		if strings.EqualFold(host, h) {
			return nil
		}
	}
	return refuse("the host is not the request's host")
}

// ConfirmationURL returns the address of the payment confirmation page for
// the payment, built from Config.PaymentPageURL, for example to send in an
// email. A non-empty redirect is added as the redirect parameter; the page
// sends the customer there when they are done. The error wraps
// [ErrMissingConfig] when Config.PaymentPageURL is blank and [ErrDetached]
// for a payment that the library did not return.
func (p *Payment) ConfirmationURL(redirect string) (string, error) {
	if p.e == nil {
		return "", fmt.Errorf("%w: payment %s", ErrDetached, p.PaymentIntent.ID)
	}
	base := strings.TrimSpace(p.e.cfg.PaymentPageURL)
	if base == "" {
		return "", fmt.Errorf("%w: PaymentPageURL is blank", ErrMissingConfig)
	}
	link := strings.TrimRight(base, "/") + "/" + url.PathEscape(p.PaymentIntent.ID)
	if redirect != "" {
		link += "?" + url.Values{"redirect": {redirect}}.Encode()
	}
	return link, nil
}
