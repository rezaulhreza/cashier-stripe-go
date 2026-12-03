package cashier

import (
	"context"
	"fmt"
	"net/http"

	"github.com/stripe/stripe-go/v87"
)

// Payment is a Stripe payment intent with the checks that billing code needs.
// Read any other field through PaymentIntent. A Payment is not safe for
// concurrent use.
type Payment struct {
	// PaymentIntent is the Stripe object. Refresh replaces it.
	PaymentIntent *stripe.PaymentIntent

	e *engine
}

func newPayment(e *engine, pi *stripe.PaymentIntent) *Payment {
	return &Payment{PaymentIntent: pi, e: e}
}

// Amount returns the amount as text in the payment's currency, for example
// "$10.00". It uses Config.FormatCurrency when that is set.
func (p *Payment) Amount() string {
	currency := string(p.PaymentIntent.Currency)
	if p.e != nil && p.e.cfg.FormatCurrency != nil {
		return p.e.cfg.FormatCurrency(p.RawAmount(), currency, p.e.cfg.CurrencyLocale)
	}
	locale := defaultCurrencyLocale
	if p.e != nil {
		locale = p.e.cfg.CurrencyLocale
	}
	return FormatAmount(p.RawAmount(), currency, locale)
}

// RawAmount returns the amount in the currency's smallest unit.
func (p *Payment) RawAmount() int64 { return p.PaymentIntent.Amount }

// ClientSecret returns the secret that Stripe.js needs to confirm the payment
// in the browser.
func (p *Payment) ClientSecret() string { return p.PaymentIntent.ClientSecret }

// RequiresPaymentMethod reports whether the payment needs a new payment
// method, for example after a declined card.
func (p *Payment) RequiresPaymentMethod() bool {
	return p.PaymentIntent.Status == stripe.PaymentIntentStatusRequiresPaymentMethod
}

// RequiresAction reports whether the customer must take a further step, such
// as 3D Secure.
func (p *Payment) RequiresAction() bool {
	return p.PaymentIntent.Status == stripe.PaymentIntentStatusRequiresAction
}

// RequiresConfirmation reports whether the payment must be confirmed.
func (p *Payment) RequiresConfirmation() bool {
	return p.PaymentIntent.Status == stripe.PaymentIntentStatusRequiresConfirmation
}

// RequiresCapture reports whether the payment is authorised and waits to be
// captured.
func (p *Payment) RequiresCapture() bool {
	return p.PaymentIntent.Status == stripe.PaymentIntentStatusRequiresCapture
}

// IsCanceled reports whether the payment was cancelled.
func (p *Payment) IsCanceled() bool {
	return p.PaymentIntent.Status == stripe.PaymentIntentStatusCanceled
}

// IsSucceeded reports whether the payment succeeded.
func (p *Payment) IsSucceeded() bool {
	return p.PaymentIntent.Status == stripe.PaymentIntentStatusSucceeded
}

// IsProcessing reports whether Stripe is still processing the payment.
func (p *Payment) IsProcessing() bool {
	return p.PaymentIntent.Status == stripe.PaymentIntentStatusProcessing
}

// Validate returns an [*IncompletePaymentError] when the payment needs a new
// payment method, an action or a confirmation, and nil otherwise.
func (p *Payment) Validate() error {
	switch {
	case p.RequiresPaymentMethod():
		return &IncompletePaymentError{Payment: p, Reason: "the payment method failed"}
	case p.RequiresAction():
		return &IncompletePaymentError{Payment: p, Reason: "the customer must take a further step, such as 3D Secure"}
	case p.RequiresConfirmation():
		return &IncompletePaymentError{Payment: p, Reason: "the payment must be confirmed"}
	}
	return nil
}

// Confirm confirms the payment with opts, such as "payment_method", and
// replaces PaymentIntent with Stripe's answer.
func (p *Payment) Confirm(ctx context.Context, opts Options) error {
	return p.post(ctx, "confirm", opts)
}

// Capture captures an authorised payment, and replaces PaymentIntent with
// Stripe's answer.
func (p *Payment) Capture(ctx context.Context, opts Options) error {
	return p.post(ctx, "capture", opts)
}

// Cancel cancels the payment, and replaces PaymentIntent with Stripe's answer.
func (p *Payment) Cancel(ctx context.Context, opts Options) error {
	return p.post(ctx, "cancel", opts)
}

// Refresh fetches the payment intent again. expand lists the fields that
// Stripe returns in full.
func (p *Payment) Refresh(ctx context.Context, expand ...string) error {
	path, err := p.path()
	if err != nil {
		return err
	}
	var pi stripe.PaymentIntent
	if err := p.e.call(ctx, http.MethodGet, path, expandOptions(expand), &pi); err != nil {
		return err
	}
	p.PaymentIntent = &pi
	return nil
}

// Customer returns the billable record of the payment's customer. The error
// wraps [ErrBillableNotFound] when the payment has no customer or the store
// has no row for it.
func (p *Payment) Customer(ctx context.Context) (*BillableRecord, error) {
	if p.e == nil {
		return nil, fmt.Errorf("%w: the payment was not returned by the library", ErrMissingConfig)
	}
	if p.PaymentIntent.Customer == nil || p.PaymentIntent.Customer.ID == "" {
		return nil, fmt.Errorf("%w: payment %s has no customer", ErrBillableNotFound, p.PaymentIntent.ID)
	}
	return p.e.store.FindBillableByStripeID(ctx, p.PaymentIntent.Customer.ID)
}

func (p *Payment) post(ctx context.Context, action string, opts Options) error {
	path, err := p.path()
	if err != nil {
		return err
	}
	var pi stripe.PaymentIntent
	if err := p.e.call(ctx, http.MethodPost, path+"/"+action, opts, &pi); err != nil {
		return err
	}
	p.PaymentIntent = &pi
	return nil
}

func (p *Payment) path() (string, error) {
	if p.e == nil {
		return "", fmt.Errorf("%w: the payment was not returned by the library", ErrMissingConfig)
	}
	segment, ok := pathSegment(p.PaymentIntent.ID)
	if !ok {
		return "", fmt.Errorf("%w: payment intent ID %q is not usable in a request path", ErrInvalidArgument, p.PaymentIntent.ID)
	}
	return "/v1/payment_intents/" + segment, nil
}

// IncompletePaymentError reports a payment that needs the customer. It wraps
// [ErrIncompletePayment]. Send the customer to confirm the payment with
// Payment.ClientSecret, or to update the payment method.
type IncompletePaymentError struct {
	Payment *Payment
	// Reason says what the payment needs.
	Reason string
}

func (e *IncompletePaymentError) Error() string {
	return fmt.Sprintf("cashier: incomplete payment %s: %s", e.Payment.PaymentIntent.ID, e.Reason)
}

// Unwrap returns [ErrIncompletePayment].
func (e *IncompletePaymentError) Unwrap() error { return ErrIncompletePayment }

// expandOptions returns the options for a list of fields to expand, or nil.
func expandOptions(expand []string) Options {
	if len(expand) == 0 {
		return nil
	}
	return Options{"expand": expand}
}
