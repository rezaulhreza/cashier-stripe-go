package cashier

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/stripe/stripe-go/v87"
)

// defaultListLimit is the page size that list methods ask Stripe for when
// opts set no "limit".
const defaultListLimit = 24

// PaymentMethod is a Stripe payment method that belongs to a customer. Read
// its fields through PaymentMethod. It is not safe for concurrent use.
type PaymentMethod struct {
	PaymentMethod *stripe.PaymentMethod

	a *account
}

// newPaymentMethod wraps pm, which must be attached to the account's
// customer. Otherwise the error wraps [ErrInvalidPaymentMethod].
func (a *account) newPaymentMethod(pm *stripe.PaymentMethod) (*PaymentMethod, error) {
	if pm.Customer == nil || pm.Customer.ID == "" {
		return nil, fmt.Errorf("%w: payment method %s is not attached to a customer", ErrInvalidPaymentMethod, pm.ID)
	}
	if pm.Customer.ID != a.stripeID() {
		return nil, fmt.Errorf("%w: payment method %s does not belong to Stripe customer %q", ErrInvalidPaymentMethod, pm.ID, a.stripeID())
	}
	return &PaymentMethod{PaymentMethod: pm, a: a}, nil
}

// Owner returns the billable model that the payment method belongs to, or
// nil for a value that the library did not return.
func (p *PaymentMethod) Owner() BillableModel {
	if p.a == nil {
		return nil
	}
	return p.a.model
}

// Delete detaches the payment method from its customer, as
// [Customer.DeletePaymentMethod] does.
func (p *PaymentMethod) Delete(ctx context.Context) error {
	if p.a == nil {
		return fmt.Errorf("%w: payment method %s", ErrDetached, p.PaymentMethod.ID)
	}
	return p.a.deletePaymentMethod(ctx, p.PaymentMethod.ID)
}

// CreateSetupIntent creates a Stripe setup intent, which saves a payment
// method for later payments, with opts as its parameters. When the model has
// a Stripe ID, the setup intent is for that customer. Pass its client secret
// to Stripe.js.
func (cu *Customer[M]) CreateSetupIntent(ctx context.Context, opts Options) (*stripe.SetupIntent, error) {
	params := mergeOptions(nil, opts)
	if cu.HasStripeID() {
		params["customer"] = cu.StripeID()
	}
	var si stripe.SetupIntent
	if err := cu.c.call(ctx, http.MethodPost, "/v1/setup_intents", params, &si); err != nil {
		return nil, err
	}
	return &si, nil
}

// FindSetupIntent fetches the setup intent with the given ID. opts go to
// Stripe as query parameters, for example "expand". It returns an error that
// wraps [ErrInvalidArgument], without a request, when id is not usable in a
// request path.
func (cu *Customer[M]) FindSetupIntent(ctx context.Context, id string, opts Options) (*stripe.SetupIntent, error) {
	segment, ok := pathSegment(id)
	if !ok {
		return nil, fmt.Errorf("%w: setup intent ID %q is not usable in a request path", ErrInvalidArgument, id)
	}
	var si stripe.SetupIntent
	if err := cu.c.call(ctx, http.MethodGet, "/v1/setup_intents/"+segment, opts, &si); err != nil {
		return nil, err
	}
	return &si, nil
}

// HasDefaultPaymentMethod reports whether the model's pm_type column holds a
// value. It makes no request.
func (cu *Customer[M]) HasDefaultPaymentMethod() bool {
	f := cu.model.BillableFields()
	return f != nil && f.PMType != nil && *f.PMType != ""
}

// HasPaymentMethod reports whether the customer has at least one payment
// method of type typ, such as "card", or of any type when typ is empty.
func (cu *Customer[M]) HasPaymentMethod(ctx context.Context, typ string) (bool, error) {
	methods, err := cu.PaymentMethods(ctx, typ, nil)
	return len(methods) > 0, err
}

// PaymentMethods returns the first page of the customer's payment methods,
// newest first, of type typ or of any type when typ is empty. A page holds
// 24 unless opts set "limit"; pass "starting_after" for the next page. A
// model without a Stripe ID has none, and the method makes no request.
func (cu *Customer[M]) PaymentMethods(ctx context.Context, typ string, opts Options) ([]*PaymentMethod, error) {
	return cu.account().paymentMethods(ctx, typ, opts)
}

func (a *account) paymentMethods(ctx context.Context, typ string, opts Options) ([]*PaymentMethod, error) {
	if a.stripeID() == "" {
		return nil, nil
	}
	params := mergeOptions(Options{"limit": defaultListLimit}, opts)
	params["customer"] = a.stripeID()
	if typ != "" {
		params["type"] = typ
	}
	var list stripe.PaymentMethodList
	if err := a.e.call(ctx, http.MethodGet, "/v1/payment_methods", params, &list); err != nil {
		return nil, err
	}
	out := make([]*PaymentMethod, len(list.Data))
	for i, pm := range list.Data {
		// Stripe lists only this customer's payment methods.
		out[i] = &PaymentMethod{PaymentMethod: pm, a: a}
	}
	return out, nil
}

// AddPaymentMethod attaches the payment method with the given ID to the
// customer. A payment method that is already attached to the customer stays
// as it is. It returns an error that wraps [ErrInvalidCustomer] when the
// model has no Stripe ID.
func (cu *Customer[M]) AddPaymentMethod(ctx context.Context, id string) (*PaymentMethod, error) {
	a := cu.account()
	if _, err := a.customerPath(); err != nil {
		return nil, err
	}
	pm, err := a.retrievePaymentMethod(ctx, id)
	if err != nil {
		return nil, err
	}
	pm, err = a.attach(ctx, pm)
	if err != nil {
		return nil, err
	}
	return a.newPaymentMethod(pm)
}

// attach attaches pm to the customer unless it is attached already.
func (a *account) attach(ctx context.Context, pm *stripe.PaymentMethod) (*stripe.PaymentMethod, error) {
	if pm.Customer != nil && pm.Customer.ID == a.stripeID() {
		return pm, nil
	}
	path, err := paymentMethodPath(pm.ID)
	if err != nil {
		return nil, err
	}
	var attached stripe.PaymentMethod
	if err := a.e.call(ctx, http.MethodPost, path+"/attach", Options{"customer": a.stripeID()}, &attached); err != nil {
		return nil, err
	}
	return &attached, nil
}

// DeletePaymentMethod detaches the payment method with the given ID from the
// customer. A payment method of another customer, or of none, is left as it
// is. When it was the default, the model's pm_type and pm_last_four columns
// are cleared. It returns an error that wraps [ErrInvalidCustomer] when the
// model has no Stripe ID.
func (cu *Customer[M]) DeletePaymentMethod(ctx context.Context, id string) error {
	return cu.account().deletePaymentMethod(ctx, id)
}

func (a *account) deletePaymentMethod(ctx context.Context, id string) error {
	if _, err := a.customerPath(); err != nil {
		return err
	}
	pm, err := a.retrievePaymentMethod(ctx, id)
	if err != nil {
		return err
	}
	if pm.Customer == nil || pm.Customer.ID != a.stripeID() {
		return nil
	}
	customer, err := a.asStripeCustomer(ctx)
	if err != nil {
		return err
	}
	path, err := paymentMethodPath(pm.ID)
	if err != nil {
		return err
	}
	var detached stripe.PaymentMethod
	if err := a.e.call(ctx, http.MethodPost, path+"/detach", nil, &detached); err != nil {
		return err
	}
	if s := customer.InvoiceSettings; s != nil && s.DefaultPaymentMethod != nil && s.DefaultPaymentMethod.ID == pm.ID {
		return a.storePaymentMethod(ctx, nil)
	}
	return nil
}

// DeletePaymentMethods detaches the customer's payment methods of type typ,
// or of every type when typ is empty, and then stores the default payment
// method that Stripe has left, as [Customer.UpdateDefaultPaymentMethodFromStripe]
// does. It works on the first page of 24 payment methods.
func (cu *Customer[M]) DeletePaymentMethods(ctx context.Context, typ string) error {
	methods, err := cu.PaymentMethods(ctx, typ, nil)
	if err != nil {
		return err
	}
	for _, pm := range methods {
		if err := pm.Delete(ctx); err != nil {
			return err
		}
	}
	return cu.UpdateDefaultPaymentMethodFromStripe(ctx)
}

// FindPaymentMethod fetches the payment method with the given ID. It returns
// nil and no error when Stripe has no such payment method. It returns an
// error that wraps [ErrInvalidPaymentMethod] when the payment method does not
// belong to the customer.
func (cu *Customer[M]) FindPaymentMethod(ctx context.Context, id string) (*PaymentMethod, error) {
	a := cu.account()
	pm, err := a.retrievePaymentMethod(ctx, id)
	if isMissing(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return a.newPaymentMethod(pm)
}

// DefaultPaymentMethod returns the customer's default payment method for
// invoices. A customer with only a legacy default source gets that source
// as the second result instead. Both are nil when the customer has neither,
// or the model has no Stripe ID; then no request is made.
func (cu *Customer[M]) DefaultPaymentMethod(ctx context.Context) (*PaymentMethod, *stripe.PaymentSource, error) {
	if !cu.HasStripeID() {
		return nil, nil, nil
	}
	a := cu.account()
	customer, err := a.asStripeCustomer(ctx, "default_source", "invoice_settings.default_payment_method")
	if err != nil {
		return nil, nil, err
	}
	if s := customer.InvoiceSettings; s != nil && s.DefaultPaymentMethod != nil && s.DefaultPaymentMethod.ID != "" {
		pm := s.DefaultPaymentMethod
		if pm.Customer == nil {
			// The expanded default does not always repeat the customer.
			pm.Customer = &stripe.Customer{ID: customer.ID}
		}
		p, err := a.newPaymentMethod(pm)
		return p, nil, err
	}
	if customer.DefaultSource != nil && customer.DefaultSource.ID != "" {
		return nil, customer.DefaultSource, nil
	}
	return nil, nil, nil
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
	a := cu.account()
	if _, err := paymentMethodPath(id); err != nil {
		return nil, err
	}
	customer, err := a.asStripeCustomer(ctx)
	if err != nil {
		return nil, err
	}
	pm, err := a.retrievePaymentMethod(ctx, id)
	if err != nil {
		return nil, err
	}
	if s := customer.InvoiceSettings; s != nil && s.DefaultPaymentMethod != nil && s.DefaultPaymentMethod.ID == pm.ID {
		// A store write that failed before leaves the columns behind, so
		// write them when they differ.
		out := &PaymentMethod{PaymentMethod: pm, a: a}
		if a.paymentMethodStored(pm) {
			return out, nil
		}
		return out, a.storePaymentMethod(ctx, pm)
	}

	if pm, err = a.attach(ctx, pm); err != nil {
		return nil, err
	}
	if _, err := a.updateStripeCustomer(ctx, Options{"invoice_settings": Options{"default_payment_method": pm.ID}}); err != nil {
		return nil, err
	}
	out := &PaymentMethod{PaymentMethod: pm, a: a}
	if err := a.storePaymentMethod(ctx, pm); err != nil {
		return out, err
	}
	return out, nil
}

func (a *account) retrievePaymentMethod(ctx context.Context, id string) (*stripe.PaymentMethod, error) {
	path, err := paymentMethodPath(id)
	if err != nil {
		return nil, err
	}
	var pm stripe.PaymentMethod
	if err := a.e.call(ctx, http.MethodGet, path, nil, &pm); err != nil {
		return nil, err
	}
	return &pm, nil
}

// storePaymentMethod writes the type and last four digits of pm to the store
// and then to the model. A nil pm clears both.
func (a *account) storePaymentMethod(ctx context.Context, pm *stripe.PaymentMethod) error {
	pmType, last4 := paymentMethodDetails(pm)
	if err := a.e.store.SetBillablePaymentMethod(ctx, a.model.BillableKey(), pmType, last4); err != nil {
		return fmt.Errorf("cashier: store the payment method of %T: %w", a.model, err)
	}
	if f := a.model.BillableFields(); f != nil {
		f.PMType, f.PMLastFour = pmType, last4
	}
	return nil
}

// paymentMethodStored reports whether the model's columns already hold the
// details of pm.
func (a *account) paymentMethodStored(pm *stripe.PaymentMethod) bool {
	f := a.model.BillableFields()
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
