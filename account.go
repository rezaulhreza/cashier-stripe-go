package cashier

import (
	"context"
	"fmt"
	"net/http"

	"github.com/stripe/stripe-go/v87"
)

// account is a billable model together with the client. Values that the
// library returns, such as invoices and payment methods, keep one, so their
// methods reach Stripe and the store without knowing the model type.
type account struct {
	e     *engine
	model BillableModel
	tax   taxEstimate
}

func (cu *Customer[M]) account() *account {
	return &account{e: cu.c.engine, model: cu.model, tax: cu.tax}
}

// stripeID returns the model's Stripe customer ID, or "".
func (a *account) stripeID() string {
	if f := a.model.BillableFields(); f != nil && f.StripeID != nil {
		return *f.StripeID
	}
	return ""
}

func (a *account) noStripeID() error {
	if a.model.BillableFields() == nil {
		return fmt.Errorf("%w: BillableFields of %T returned nil", ErrInvalidCustomer, a.model)
	}
	return fmt.Errorf("%w: %T has no Stripe customer ID", ErrInvalidCustomer, a.model)
}

// customerPath returns the API path of the model's Stripe customer.
func (a *account) customerPath() (string, error) {
	id := a.stripeID()
	if id == "" {
		return "", a.noStripeID()
	}
	segment, ok := pathSegment(id)
	if !ok {
		return "", fmt.Errorf("%w: %T has the Stripe customer ID %q, which is not usable in a request path", ErrInvalidCustomer, a.model, id)
	}
	return "/v1/customers/" + segment, nil
}

// preferredCurrency returns the model's currency, or Config.Currency.
func (a *account) preferredCurrency() string {
	if p, ok := a.model.(CurrencyPreferrer); ok {
		if cur := p.PreferredCurrency(); cur != "" {
			return cur
		}
	}
	return a.e.cfg.Currency
}

func (a *account) asStripeCustomer(ctx context.Context, expand ...string) (*stripe.Customer, error) {
	path, err := a.customerPath()
	if err != nil {
		return nil, err
	}
	var got stripe.Customer
	if err := a.e.call(ctx, http.MethodGet, path, expandOptions(expand), &got); err != nil {
		return nil, err
	}
	return &got, nil
}

func (a *account) updateStripeCustomer(ctx context.Context, opts Options) (*stripe.Customer, error) {
	path, err := a.customerPath()
	if err != nil {
		return nil, err
	}
	var updated stripe.Customer
	if err := a.e.call(ctx, http.MethodPost, path, opts, &updated); err != nil {
		return nil, err
	}
	return &updated, nil
}

// formatAmount formats amount in currency with the configured formatter and
// locale. An empty currency means Config.Currency.
func (e *engine) formatAmount(amount int64, currency string) string {
	if currency == "" {
		currency = e.cfg.Currency
	}
	if e.cfg.FormatCurrency != nil {
		return e.cfg.FormatCurrency(amount, currency, e.cfg.CurrencyLocale)
	}
	return FormatAmount(amount, currency, e.cfg.CurrencyLocale)
}
