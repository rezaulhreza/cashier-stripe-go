package cashier

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"

	"github.com/stripe/stripe-go/v87"
)

// Tab adds an invoice item of amount, in the smallest unit of the currency,
// to the customer's next invoice. Keys in opts go to Stripe:
//
//   - With "price_data", amount is the unit amount of that price, and the
//     price's currency defaults to [Customer.PreferredCurrency].
//   - With "quantity", amount is the unit amount, unless opts set
//     "unit_amount_decimal".
//   - Otherwise amount is the item's amount.
//
// With Config.CalculateTaxes set, opts must hold "price_data", because Stripe
// needs a price to calculate tax; otherwise it returns an error that wraps
// [ErrInvalidArgument] without a request. It returns an error that wraps
// [ErrInvalidCustomer] when the model has no Stripe ID.
func (cu *Customer[M]) Tab(ctx context.Context, description string, amount int64, opts Options) (*stripe.InvoiceItem, error) {
	return cu.account().tab(ctx, description, amount, opts)
}

func (a *account) tab(ctx context.Context, description string, amount int64, opts Options) (*stripe.InvoiceItem, error) {
	if _, hasPrice := opts["price_data"]; a.e.cfg.CalculateTaxes && !hasPrice {
		return nil, fmt.Errorf("%w: with automatic tax, an invoice item needs price_data", ErrInvalidArgument)
	}
	if _, err := a.customerPath(); err != nil {
		return nil, err
	}
	params := mergeOptions(Options{
		"customer":    a.stripeID(),
		"currency":    a.preferredCurrency(),
		"description": description,
	}, opts)
	if raw, ok := params["price_data"]; ok {
		data, ok := asOptions(raw)
		if !ok {
			return nil, fmt.Errorf("%w: price_data is %T, want a map", ErrInvalidOptions, raw)
		}
		params["price_data"] = mergeOptions(Options{"unit_amount_decimal": amount, "currency": a.preferredCurrency()}, data)
	} else if _, ok := params["quantity"]; ok {
		if _, ok := params["unit_amount_decimal"]; !ok {
			params["unit_amount_decimal"] = amount
		}
	} else {
		params["amount"] = amount
	}
	var item stripe.InvoiceItem
	if err := a.e.call(ctx, http.MethodPost, "/v1/invoiceitems", params, &item); err != nil {
		return nil, err
	}
	return &item, nil
}

// InvoiceFor adds an invoice item with [Customer.Tab] and then invoices the
// customer with [Customer.Invoice]. tabOpts go to the invoice item and
// invoiceOpts to the invoice.
func (cu *Customer[M]) InvoiceFor(ctx context.Context, description string, amount int64, tabOpts, invoiceOpts Options) (*Invoice, error) {
	if _, err := cu.Tab(ctx, description, amount, tabOpts); err != nil {
		return nil, err
	}
	return cu.Invoice(ctx, invoiceOpts)
}

// TabPrice adds quantity of the Stripe price with the given ID to the
// customer's next invoice. Keys in opts go to Stripe. It returns an error
// that wraps [ErrInvalidCustomer] when the model has no Stripe ID.
func (cu *Customer[M]) TabPrice(ctx context.Context, price string, quantity int64, opts Options) (*stripe.InvoiceItem, error) {
	return cu.account().tabPrice(ctx, price, quantity, opts)
}

func (a *account) tabPrice(ctx context.Context, price string, quantity int64, opts Options) (*stripe.InvoiceItem, error) {
	if _, err := a.customerPath(); err != nil {
		return nil, err
	}
	params := mergeOptions(Options{
		"customer": a.stripeID(),
		"pricing":  Options{"price": price},
		"quantity": quantity,
	}, opts)
	var item stripe.InvoiceItem
	if err := a.e.call(ctx, http.MethodPost, "/v1/invoiceitems", params, &item); err != nil {
		return nil, err
	}
	return &item, nil
}

// InvoicePrice adds a price with [Customer.TabPrice] and then invoices the
// customer with [Customer.Invoice].
func (cu *Customer[M]) InvoicePrice(ctx context.Context, price string, quantity int64, tabOpts, invoiceOpts Options) (*Invoice, error) {
	if _, err := cu.TabPrice(ctx, price, quantity, tabOpts); err != nil {
		return nil, err
	}
	return cu.Invoice(ctx, invoiceOpts)
}

// payOptionKeys are the options of [Customer.Invoice] that go to the payment
// of the invoice, not to its creation.
var payOptionKeys = []string{"forgive", "mandate", "off_session", "payment_method", "source"}

// Invoice creates an invoice with the customer's pending invoice items and
// collects it at once: Stripe charges the default payment method, or emails
// the invoice when opts set "collection_method" to "send_invoice". The keys
// "forgive", "mandate", "off_session", "payment_method" and "source" in opts
// go to the payment; the others go to the invoice.
//
// When the payment needs the customer, for example for 3D Secure, it returns
// the open invoice together with an [*IncompletePaymentError]. When the card
// is declined, it returns the open invoice together with that card error, a
// *stripe.Error. It returns an error that wraps [ErrInvalidCustomer] when the
// model has no Stripe ID.
func (cu *Customer[M]) Invoice(ctx context.Context, opts Options) (*Invoice, error) {
	return cu.account().invoice(ctx, opts)
}

func (a *account) invoice(ctx context.Context, opts Options) (*Invoice, error) {
	createOpts := mergeOptions(Options{"pending_invoice_items_behavior": "include"}, opts)
	payOpts := Options{}
	for _, k := range payOptionKeys {
		if v, ok := createOpts[k]; ok {
			payOpts[k] = v
			delete(createOpts, k)
		}
	}
	inv, err := a.createInvoice(ctx, createOpts)
	if err != nil {
		return nil, err
	}
	if !inv.ChargesAutomatically() {
		return inv, inv.Send(ctx, nil)
	}
	err = inv.Pay(ctx, payOpts)
	var se *stripe.Error
	if err == nil || !errors.As(err, &se) || se.Type != stripe.ErrorTypeCard {
		return inv, err
	}
	payment, perr := inv.LatestPayment(ctx)
	if perr != nil {
		return inv, errors.Join(err, perr)
	}
	if payment != nil {
		if verr := payment.Validate(); verr != nil {
			return inv, verr
		}
	}
	return inv, err
}

// CreateInvoice creates a draft invoice for the customer. Keys in opts go to
// Stripe and replace the defaults: automatic tax when Config.CalculateTaxes
// is set, and the customer's Stripe currency, or Config.Currency when the
// customer has none. An invoice for a subscription, with "subscription" in
// opts, takes the subscription's currency. It returns an error that wraps
// [ErrInvalidCustomer] when the model has no Stripe ID.
func (cu *Customer[M]) CreateInvoice(ctx context.Context, opts Options) (*Invoice, error) {
	return cu.account().createInvoice(ctx, opts)
}

func (a *account) createInvoice(ctx context.Context, opts Options) (*Invoice, error) {
	customer, err := a.asStripeCustomer(ctx)
	if err != nil {
		return nil, err
	}
	currency := string(customer.Currency)
	if currency == "" {
		currency = a.e.cfg.Currency
	}
	params := mergeOptions(Options{"customer": a.stripeID(), "currency": currency}, opts)
	if a.e.cfg.CalculateTaxes {
		if _, ok := params["automatic_tax"]; !ok {
			params["automatic_tax"] = Options{"enabled": true}
		}
	}
	if sub, ok := params["subscription"]; ok {
		delete(params, "pending_invoice_items_behavior")
		if sub != nil && sub != "" {
			delete(params, "currency")
		}
	}
	var inv stripe.Invoice
	if err := a.e.call(ctx, http.MethodPost, "/v1/invoices", params, &inv); err != nil {
		return nil, err
	}
	return a.newInvoice(&inv, nil)
}

// previewKeys are the options that tell Stripe what to preview. Without
// any of them, a preview is for the customer's active subscription.
var previewKeys = []string{"subscription", "subscription_details", "schedule", "schedule_details", "invoice_items"}

// UpcomingInvoice returns a preview of the customer's next invoice. Keys in
// opts go to Stripe. Without "subscription", "subscription_details",
// "schedule", "schedule_details" or "invoice_items" in opts, the preview is
// for the model's newest active subscription. The settings of
// [Customer.WithTaxIPAddress] and [Customer.WithTaxAddress] go to Stripe as
// "customer_details". It returns nil and no error when the model has no
// Stripe ID, and when Stripe answers with an invalid_request_error, for
// example because there is nothing to invoice.
func (cu *Customer[M]) UpcomingInvoice(ctx context.Context, opts Options) (*Invoice, error) {
	return cu.account().upcomingInvoice(ctx, opts)
}

func (a *account) upcomingInvoice(ctx context.Context, opts Options) (*Invoice, error) {
	if a.stripeID() == "" {
		return nil, nil
	}
	defaults := Options{"customer": a.stripeID()}
	if details := a.tax.customerDetails(); details != nil {
		defaults["customer_details"] = details
	}
	params := mergeOptions(defaults, opts)
	if a.e.cfg.CalculateTaxes {
		if _, ok := params["automatic_tax"]; !ok {
			params["automatic_tax"] = Options{"enabled": true}
		}
	}
	if !hasAnyKey(params, previewKeys) {
		active, err := a.e.subscriptions(ctx, SubscriptionQuery{BillableKey: a.model.BillableKey(), Scopes: []SubscriptionScope{ScopeActive}}, a.model)
		if err != nil {
			return nil, err
		}
		if len(active) > 0 {
			params["subscription"] = active[0].StripeID
		}
	}
	var inv stripe.Invoice
	if err := a.e.call(ctx, http.MethodPost, "/v1/invoices/create_preview", params, &inv); err != nil {
		var se *stripe.Error
		if errors.As(err, &se) && se.Type == stripe.ErrorTypeInvalidRequest {
			return nil, nil
		}
		return nil, err
	}
	return a.newInvoice(&inv, params)
}

func hasAnyKey(o Options, keys []string) bool {
	for _, k := range keys {
		if v, ok := o[k]; ok && v != nil && v != "" {
			return true
		}
	}
	return false
}

// FindInvoice fetches the invoice with the given ID. It returns nil and no
// error when Stripe has no such invoice, and an error that wraps
// [ErrInvalidInvoice] when the invoice belongs to another customer. An HTTP
// handler that shows invoices answers 404 for the first case and 403 for the
// second.
func (cu *Customer[M]) FindInvoice(ctx context.Context, id string) (*Invoice, error) {
	return cu.account().findInvoice(ctx, id)
}

func (a *account) findInvoice(ctx context.Context, id string) (*Invoice, error) {
	segment, ok := pathSegment(id)
	if !ok {
		return nil, fmt.Errorf("%w: invoice ID %q is not usable in a request path", ErrInvalidInvoice, id)
	}
	var inv stripe.Invoice
	if err := a.e.call(ctx, http.MethodGet, "/v1/invoices/"+segment, nil, &inv); err != nil {
		if isMissing(err) {
			return nil, nil
		}
		return nil, err
	}
	return a.newInvoice(&inv, nil)
}

// Invoices returns the customer's paid invoices from the first page of 24,
// newest first. Keys in opts go to Stripe, for example "limit" or
// "starting_after". A model without a Stripe ID has none, and no request is
// made.
func (cu *Customer[M]) Invoices(ctx context.Context, opts Options) ([]*Invoice, error) {
	return cu.account().invoices(ctx, false, opts)
}

// InvoicesIncludingPending is [Customer.Invoices] with the invoices that are
// not paid yet, such as drafts and open invoices.
func (cu *Customer[M]) InvoicesIncludingPending(ctx context.Context, opts Options) ([]*Invoice, error) {
	return cu.account().invoices(ctx, true, opts)
}

func (a *account) invoices(ctx context.Context, includePending bool, opts Options) ([]*Invoice, error) {
	if a.stripeID() == "" {
		return nil, nil
	}
	params := mergeOptions(Options{"limit": defaultListLimit}, opts)
	params["customer"] = a.stripeID()
	var list stripe.InvoiceList
	if err := a.e.call(ctx, http.MethodGet, "/v1/invoices", params, &list); err != nil {
		return nil, err
	}
	out := make([]*Invoice, 0, len(list.Data))
	for _, inv := range list.Data {
		if includePending || inv.Status == stripe.InvoiceStatusPaid {
			out = append(out, &Invoice{Invoice: inv, a: a})
		}
	}
	return out, nil
}

// InvoicePaymentsForPaymentIntent returns the invoice payments that were
// made with the payment intent of the given ID.
func (cu *Customer[M]) InvoicePaymentsForPaymentIntent(ctx context.Context, paymentIntent string) ([]*InvoicePayment, error) {
	return cu.c.invoicePayments(ctx, Options{"payment": Options{"type": "payment_intent", "payment_intent": paymentIntent}})
}

// InvoicePaymentsForInvoice returns the payments of the invoice with the
// given ID.
func (cu *Customer[M]) InvoicePaymentsForInvoice(ctx context.Context, invoice string) ([]*InvoicePayment, error) {
	return cu.c.invoicePayments(ctx, Options{"invoice": invoice})
}

// account returns the owner of the subscription with the client. A
// subscription loaded without its owner, such as one from
// [Cashier.Subscriptions], has none.
func (s *Subscription) account() (*account, error) {
	if s.e == nil {
		return nil, fmt.Errorf("%w: subscription %s", ErrDetached, s.StripeID)
	}
	if s.owner == nil {
		return nil, fmt.Errorf("%w: subscription %s was loaded without its owner; load it with Customer.Subscription", ErrDetached, s.StripeID)
	}
	return &account{e: s.e, model: s.owner}, nil
}

// Invoice invoices the subscription's pending items and prorations at once,
// as [Customer.Invoice] does. When the payment needs the customer, it saves
// the subscription's new Stripe status and returns the invoice together
// with an [*IncompletePaymentError].
//
// It and the other invoice methods of a subscription return an error that
// wraps [ErrDetached], without a request, for a subscription loaded without
// its owner, such as one from [Cashier.Subscriptions].
func (s *Subscription) Invoice(ctx context.Context, opts Options) (*Invoice, error) {
	a, err := s.account()
	if err != nil {
		return nil, err
	}
	inv, err := a.invoice(ctx, mergeOptions(opts, Options{"subscription": s.StripeID}))
	if errors.Is(err, ErrIncompletePayment) {
		if serr := s.SyncStripeStatus(ctx); serr != nil {
			return inv, errors.Join(err, serr)
		}
	}
	return inv, err
}

// LatestInvoice returns the subscription's latest invoice, or nil when it
// has none. expand lists more fields of the subscription for Stripe to
// return in full, such as "latest_invoice.payments".
func (s *Subscription) LatestInvoice(ctx context.Context, expand ...string) (*Invoice, error) {
	a, err := s.account()
	if err != nil {
		return nil, err
	}
	got, err := s.AsStripeSubscription(ctx, append([]string{"latest_invoice"}, expand...)...)
	if err != nil || got.LatestInvoice == nil || got.LatestInvoice.ID == "" {
		return nil, err
	}
	return a.newInvoice(got.LatestInvoice, nil)
}

// UpcomingInvoice returns a preview of the subscription's next invoice, as
// [Customer.UpcomingInvoice] does. A cancelled subscription has none, and
// no request is made.
func (s *Subscription) UpcomingInvoice(ctx context.Context, opts Options) (*Invoice, error) {
	a, err := s.account()
	if err != nil {
		return nil, err
	}
	if s.Canceled() {
		return nil, nil
	}
	return a.upcomingInvoice(ctx, mergeOptions(Options{"subscription": s.StripeID}, opts))
}

// previewSwapKeys are the parts of a swap that a preview sends.
var previewSwapKeys = []string{"billing_cycle_anchor", "cancel_at_period_end", "items", "proration_behavior", "trial_end"}

// PreviewInvoice returns a preview of the invoice that a swap to prices
// would create, as [Subscription.Swap] with the same settings would send it.
// Keys in opts go to Stripe. It changes nothing. A cancelled subscription has
// no next invoice, so it returns nil.
//
// It returns an error that wraps [ErrInvalidArgument] for no prices and one
// that wraps [ErrSubscriptionUpdate] when the subscription is incomplete,
// both without a request.
func (s *Subscription) PreviewInvoice(ctx context.Context, prices []string, opts Options) (*Invoice, error) {
	a, err := s.account()
	if err != nil {
		return nil, err
	}
	if len(prices) == 0 {
		return nil, fmt.Errorf("%w: a preview needs at least one price", ErrInvalidArgument)
	}
	if err := s.guardIncomplete(); err != nil {
		return nil, err
	}
	if s.Canceled() {
		return nil, nil
	}
	items := make([]SwapItem, len(prices))
	for i, p := range prices {
		items[i] = SwapItem{Price: p}
	}
	swap, err := s.swapPayload(ctx, items, nil)
	if err != nil {
		return nil, err
	}
	details := Options{}
	for _, k := range previewSwapKeys {
		if v, ok := swap[k]; ok {
			details[k] = v
		}
	}
	params := Options{"subscription": s.StripeID, "subscription_details": details}
	maps.Copy(params, opts)
	return a.upcomingInvoice(ctx, params)
}

// Invoices returns the subscription's paid invoices, as [Customer.Invoices]
// does.
func (s *Subscription) Invoices(ctx context.Context, opts Options) ([]*Invoice, error) {
	return s.invoices(ctx, false, opts)
}

// InvoicesIncludingPending returns the subscription's invoices, paid or
// not, as [Customer.InvoicesIncludingPending] does.
func (s *Subscription) InvoicesIncludingPending(ctx context.Context, opts Options) ([]*Invoice, error) {
	return s.invoices(ctx, true, opts)
}

func (s *Subscription) invoices(ctx context.Context, includePending bool, opts Options) ([]*Invoice, error) {
	a, err := s.account()
	if err != nil {
		return nil, err
	}
	return a.invoices(ctx, includePending, mergeOptions(opts, Options{"subscription": s.StripeID}))
}
