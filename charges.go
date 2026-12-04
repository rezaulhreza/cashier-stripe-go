package cashier

import (
	"context"
	"fmt"
	"net/http"

	"github.com/stripe/stripe-go/v87"
)

// Charge charges the customer amount, in the smallest unit of the currency,
// with the payment method of the given ID, and confirms the payment at once.
// Keys in opts go to Stripe, for example "return_url" or "currency"; the
// currency defaults to [Customer.PreferredCurrency]. A model without a
// Stripe ID is charged without a customer.
//
// When the payment needs the customer, for example for 3D Secure, it
// returns the payment together with an [*IncompletePaymentError]. A declined
// card is a *stripe.Error.
func (cu *Customer[M]) Charge(ctx context.Context, amount int64, paymentMethod string, opts Options) (*Payment, error) {
	params := mergeOptions(Options{"confirmation_method": "automatic", "confirm": true}, opts)
	params["payment_method"] = paymentMethod
	p, err := cu.CreatePayment(ctx, amount, params)
	if err != nil {
		return nil, err
	}
	return p, p.Validate()
}

// Pay creates a payment of amount for the customer, which the customer then
// completes in the browser with Stripe.js and the payment's client secret.
// Stripe offers the payment methods that are turned on in the Dashboard.
// Keys in opts go to Stripe; "payment_method_types" and
// "allowed_payment_method_types" are ignored.
func (cu *Customer[M]) Pay(ctx context.Context, amount int64, opts Options) (*Payment, error) {
	params := mergeOptions(opts, Options{"automatic_payment_methods": Options{"enabled": true}})
	delete(params, "payment_method_types")
	delete(params, "allowed_payment_method_types")
	return cu.CreatePayment(ctx, amount, params)
}

// PayWith is [Customer.Pay] limited to the given payment method types, such
// as "card" or "sepa_debit". It sends them as "allowed_payment_method_types":
// Stripe leaves out the types that do not suit the currency, amount or
// customer, and lists the rest in the payment's PaymentMethodTypes.
// "automatic_payment_methods" and "payment_method_types" in opts are
// ignored, because the pinned API version refuses them together with this
// list.
func (cu *Customer[M]) PayWith(ctx context.Context, amount int64, paymentMethods []string, opts Options) (*Payment, error) {
	params := mergeOptions(opts, Options{"allowed_payment_method_types": paymentMethods})
	delete(params, "automatic_payment_methods")
	delete(params, "payment_method_types")
	return cu.CreatePayment(ctx, amount, params)
}

// CreatePayment creates a Stripe payment intent of amount with opts as its
// parameters. The currency defaults to [Customer.PreferredCurrency], and the
// customer is set when the model has a Stripe ID.
func (cu *Customer[M]) CreatePayment(ctx context.Context, amount int64, opts Options) (*Payment, error) {
	params := mergeOptions(Options{"currency": cu.PreferredCurrency()}, opts)
	params["amount"] = amount
	if cu.HasStripeID() {
		params["customer"] = cu.StripeID()
	}
	var pi stripe.PaymentIntent
	if err := cu.c.call(ctx, http.MethodPost, "/v1/payment_intents", params, &pi); err != nil {
		return nil, err
	}
	return newPayment(cu.c.engine, &pi), nil
}

// FindPayment fetches the payment intent with the given ID. It returns nil
// and no error when Stripe has no such payment intent, and an error that
// wraps [ErrInvalidArgument], without a request, when id is not usable in a
// request path.
func (cu *Customer[M]) FindPayment(ctx context.Context, id string) (*Payment, error) {
	segment, ok := pathSegment(id)
	if !ok {
		return nil, fmt.Errorf("%w: payment intent ID %q is not usable in a request path", ErrInvalidArgument, id)
	}
	var pi stripe.PaymentIntent
	if err := cu.c.call(ctx, http.MethodGet, "/v1/payment_intents/"+segment, nil, &pi); err != nil {
		if isMissing(err) {
			return nil, nil
		}
		return nil, err
	}
	return newPayment(cu.c.engine, &pi), nil
}

// Refund refunds the payment intent with the given ID, in full unless opts
// set "amount".
func (cu *Customer[M]) Refund(ctx context.Context, paymentIntent string, opts Options) (*stripe.Refund, error) {
	params := mergeOptions(opts, Options{"payment_intent": paymentIntent})
	var refund stripe.Refund
	if err := cu.c.call(ctx, http.MethodPost, "/v1/refunds", params, &refund); err != nil {
		return nil, err
	}
	return &refund, nil
}
