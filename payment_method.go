package cashier

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/stripe/stripe-go/v87"
)

// PaymentMethod is a Stripe payment method of a customer. Read its fields
// through PaymentMethod. It is not safe for concurrent use.
type PaymentMethod struct {
	PaymentMethod *stripe.PaymentMethod
}

// UpdateDefaultPaymentMethod makes the payment method with the given ID the
// customer's default for invoices and subscriptions. It attaches the payment
// method to the customer first when it belongs to no customer. It stores the
// type and the last four digits in the model's pm_type and pm_last_four
// columns. When the payment method is already the default, it changes nothing
// at Stripe.
//
// When the store write fails after Stripe made the change, it returns the
// payment method together with the store error; calling it again writes the
// columns.
//
// It returns an error that wraps [ErrInvalidCustomer] when the model has no
// Stripe ID, and one that wraps [ErrInvalidArgument], without a request, when
// id is not usable in a request path.
func (cu *Customer[M]) UpdateDefaultPaymentMethod(ctx context.Context, id string) (*PaymentMethod, error) {
	pmPath, err := paymentMethodPath(id)
	if err != nil {
		return nil, err
	}
	customer, err := cu.AsStripeCustomer(ctx)
	if err != nil {
		return nil, err
	}
	var pm stripe.PaymentMethod
	if err := cu.c.call(ctx, http.MethodGet, pmPath, nil, &pm); err != nil {
		return nil, err
	}
	if s := customer.InvoiceSettings; s != nil && s.DefaultPaymentMethod != nil && s.DefaultPaymentMethod.ID == pm.ID {
		// A store write that failed before leaves the columns behind, so
		// write them when they differ.
		if cu.paymentMethodStored(&pm) {
			return &PaymentMethod{PaymentMethod: &pm}, nil
		}
		return &PaymentMethod{PaymentMethod: &pm}, cu.storePaymentMethod(ctx, &pm)
	}

	if pm.Customer == nil || pm.Customer.ID != cu.StripeID() {
		var attached stripe.PaymentMethod
		if err := cu.c.call(ctx, http.MethodPost, pmPath+"/attach", Options{"customer": cu.StripeID()}, &attached); err != nil {
			return nil, err
		}
		pm = attached
	}
	if _, err := cu.UpdateStripeCustomer(ctx, Options{"invoice_settings": Options{"default_payment_method": pm.ID}}); err != nil {
		return nil, err
	}
	if err := cu.storePaymentMethod(ctx, &pm); err != nil {
		return &PaymentMethod{PaymentMethod: &pm}, err
	}
	return &PaymentMethod{PaymentMethod: &pm}, nil
}

// storePaymentMethod writes the type and last four digits of pm to the store
// and then to the model. A nil pm clears both.
func (cu *Customer[M]) storePaymentMethod(ctx context.Context, pm *stripe.PaymentMethod) error {
	pmType, last4 := paymentMethodDetails(pm)
	if err := cu.c.store.SetBillablePaymentMethod(ctx, cu.model.BillableKey(), pmType, last4); err != nil {
		return fmt.Errorf("cashier: store the payment method of %T: %w", cu.model, err)
	}
	if f := cu.model.BillableFields(); f != nil {
		f.PMType, f.PMLastFour = pmType, last4
	}
	return nil
}

// paymentMethodStored reports whether the model's columns already hold the
// details of pm.
func (cu *Customer[M]) paymentMethodStored(pm *stripe.PaymentMethod) bool {
	f := cu.model.BillableFields()
	if f == nil {
		return false
	}
	pmType, last4 := paymentMethodDetails(pm)
	return sameString(f.PMType, pmType) && sameString(f.PMLastFour, last4)
}

func sameString(a, b *string) bool {
	return (a == nil && b == nil) || (a != nil && b != nil && *a == *b)
}

// paymentMethodDetails returns what the pm_type and pm_last_four columns hold
// for pm: the card brand and last four digits for a card, and otherwise the
// payment method type and the last four digits of that type's details, when
// it has them.
func paymentMethodDetails(pm *stripe.PaymentMethod) (pmType, last4 *string) {
	if pm == nil {
		return nil, nil
	}
	if pm.Type == stripe.PaymentMethodTypeCard && pm.Card != nil {
		return nonEmpty(string(pm.Card.Brand)), nonEmpty(pm.Card.Last4)
	}
	typ := string(pm.Type)
	// The details of each type sit under a key named after the type. Reading
	// them from JSON covers every type without a case for each.
	raw, err := json.Marshal(pm)
	if err != nil {
		return nonEmpty(typ), nil
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return nonEmpty(typ), nil
	}
	var details struct {
		Last4 string `json:"last4"`
	}
	if v, ok := fields[typ]; ok {
		_ = json.Unmarshal(v, &details)
	}
	return nonEmpty(typ), nonEmpty(details.Last4)
}

func nonEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func paymentMethodPath(id string) (string, error) {
	segment, ok := pathSegment(id)
	if !ok {
		return "", fmt.Errorf("%w: payment method ID %q is not usable in a request path", ErrInvalidArgument, id)
	}
	return "/v1/payment_methods/" + segment, nil
}

// UpdateDefaultPaymentMethodFromStripe reads the customer's default payment
// method from Stripe and stores its type and last four digits in the model's
// pm_type and pm_last_four columns. A legacy default source counts when there
// is no default payment method; with neither, both columns are cleared. Call
// it after you change payment methods outside the library. Webhook handling
// calls it for you when the customer changes in Stripe.
//
// It returns an error that wraps [ErrInvalidCustomer] when the model has no
// Stripe ID.
func (cu *Customer[M]) UpdateDefaultPaymentMethodFromStripe(ctx context.Context) error {
	if _, err := cu.customerPath(); err != nil {
		return err
	}
	pmType, last4, err := cu.c.syncDefaultPaymentMethod(ctx, cu.model.BillableKey(), cu.StripeID())
	if err != nil {
		return err
	}
	if f := cu.model.BillableFields(); f != nil {
		f.PMType, f.PMLastFour = pmType, last4
	}
	return nil
}
