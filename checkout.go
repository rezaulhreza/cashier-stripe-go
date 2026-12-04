package cashier

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"time"

	"github.com/stripe/stripe-go/v87"
)

// Checkout is a Stripe Checkout session: a payment page that Stripe hosts,
// or one that your page embeds. Read any other field through Session. It is
// safe for concurrent reads.
type Checkout struct {
	Session *stripe.CheckoutSession
}

// URL returns the address of the hosted payment page, or "" for an embedded
// session, which has a client secret instead.
func (c *Checkout) URL() string { return c.Session.URL }

// Redirect sends the customer to the hosted payment page with status 303,
// which makes the browser follow with a GET even after a form POST. It
// returns an error that wraps [ErrInvalidArgument], and writes nothing, for
// an embedded session, which has no URL.
func (c *Checkout) Redirect(w http.ResponseWriter, r *http.Request) error {
	if c.Session.URL == "" {
		return fmt.Errorf("%w: Checkout session %s has no URL; embed it with its client secret", ErrInvalidArgument, c.Session.ID)
	}
	http.Redirect(w, r, c.Session.URL, http.StatusSeeOther)
	return nil
}

// checkoutSettings are the discounts and tax ID collection of a Checkout
// session.
type checkoutSettings struct {
	coupon              string
	promotion           string
	allowPromotionCodes bool
	collectTaxIDs       bool
}

// CheckoutBuilder collects the settings of a Checkout session for a customer
// that the app does not know, such as a visitor who is not signed in. Get
// one from [Cashier.GuestCheckout]. Its methods return the builder, so calls
// chain. It is not safe for concurrent use.
type CheckoutBuilder struct {
	e *engine
	checkoutSettings
}

// GuestCheckout starts a Checkout session without a customer. Stripe
// creates the customer, when it needs one, from what the visitor enters.
func (c *Cashier[M]) GuestCheckout() *CheckoutBuilder {
	return &CheckoutBuilder{e: c.engine}
}

// WithCoupon applies a coupon to the session.
func (b *CheckoutBuilder) WithCoupon(couponID string) *CheckoutBuilder {
	b.coupon = couponID
	return b
}

// WithPromotionCode applies a promotion code, by its ID, to the session.
func (b *CheckoutBuilder) WithPromotionCode(promotionCodeID string) *CheckoutBuilder {
	b.promotion = promotionCodeID
	return b
}

// AllowPromotionCodes lets the customer enter a promotion code on the
// payment page. Stripe does not take this together with a coupon or
// promotion code that the session applies.
func (b *CheckoutBuilder) AllowPromotionCodes() *CheckoutBuilder {
	b.allowPromotionCodes = true
	return b
}

// CollectTaxIDs asks the customer for a tax ID on the payment page. With
// Config.CalculateTaxes set, every session does this.
func (b *CheckoutBuilder) CollectTaxIDs() *CheckoutBuilder {
	b.collectTaxIDs = true
	return b
}

// Create creates the Checkout session. Each item is a Stripe line item, such
// as Options{"price": "price_123", "quantity": 2}; a missing quantity means
// 1. Keys in sessionOpts go to Stripe and replace the defaults. Pass
// "success_url" and "cancel_url" for the hosted page, or "ui_mode" and
// "return_url" for an embedded one. The mode is "payment" unless
// sessionOpts set it.
func (b *CheckoutBuilder) Create(ctx context.Context, items []Options, sessionOpts Options) (*Checkout, error) {
	return b.e.createCheckout(ctx, nil, b.checkoutSettings, items, sessionOpts, nil)
}

// WithCoupon applies a coupon to the Checkout sessions that this handle
// creates. The setting stays on this handle.
func (cu *Customer[M]) WithCoupon(couponID string) *Customer[M] {
	cu.checkout.coupon = couponID
	return cu
}

// WithPromotionCode applies a promotion code, by its ID, to the Checkout
// sessions that this handle creates. The setting stays on this handle.
func (cu *Customer[M]) WithPromotionCode(promotionCodeID string) *Customer[M] {
	cu.checkout.promotion = promotionCodeID
	return cu
}

// AllowPromotionCodes lets the customer enter a promotion code in the
// Checkout sessions that this handle creates. The setting stays on this
// handle.
func (cu *Customer[M]) AllowPromotionCodes() *Customer[M] {
	cu.checkout.allowPromotionCodes = true
	return cu
}

// CollectTaxIDs asks the customer for a tax ID in the Checkout sessions that
// this handle creates. The setting stays on this handle.
func (cu *Customer[M]) CollectTaxIDs() *Customer[M] {
	cu.checkout.collectTaxIDs = true
	return cu
}

// Checkout creates a Checkout session for items, as [CheckoutBuilder.Create]
// does, for the model's Stripe customer. It creates the customer first, with
// customerOpts, when the model has none. When the session collects tax IDs,
// the customer must give a billing address, and Stripe saves the name and
// address they enter on the customer, unless sessionOpts say otherwise.
func (cu *Customer[M]) Checkout(ctx context.Context, items []Options, sessionOpts, customerOpts Options) (*Checkout, error) {
	return cu.c.createCheckout(ctx, cu, cu.checkout, items, sessionOpts, customerOpts)
}

// CheckoutCharge creates a Checkout session for a one-off charge of amount,
// in the smallest unit of [Customer.PreferredCurrency], for each of
// quantity units of a product called name. productData adds Stripe product
// fields, such as "description". The other arguments are those of
// [Customer.Checkout].
func (cu *Customer[M]) CheckoutCharge(ctx context.Context, amount int64, name string, quantity int64, sessionOpts, customerOpts, productData Options) (*Checkout, error) {
	product := mergeOptions(productData, Options{"name": name})
	item := Options{
		"price_data": Options{
			"currency":            cu.PreferredCurrency(),
			"product_data":        product,
			"unit_amount_decimal": amount,
		},
		"quantity": quantity,
	}
	return cu.Checkout(ctx, []Options{item}, sessionOpts, customerOpts)
}

// AllowPromotionCodes lets the customer enter a promotion code in the
// session that [SubscriptionBuilder.Checkout] creates.
func (b *SubscriptionBuilder) AllowPromotionCodes() *SubscriptionBuilder {
	b.allowPromotionCodes = true
	return b
}

// CollectTaxIDs asks the customer for a tax ID in the session that
// [SubscriptionBuilder.Checkout] creates.
func (b *SubscriptionBuilder) CollectTaxIDs() *SubscriptionBuilder {
	b.collectTaxIDs = true
	return b
}

// minCheckoutTrial is the shortest trial that a Checkout session can start.
// A session stays open for 24 hours and Stripe wants a trial of 48 hours
// from the session, so the customer gets at least one day; the 10 seconds
// cover the time the request takes.
const minCheckoutTrial = 48*time.Hour + 10*time.Second

// Checkout creates a Checkout session in which the customer starts the
// subscription, with the builder's prices, trial, billing cycle anchor,
// metadata, coupon and the model's tax rates. The subscription and its row
// are made when the customer pays; webhooks store the row. A trial ends at
// least 48 hours from now, because the session stays open for a day. Keys
// in sessionOpts go to Stripe; maps in them merge into the defaults. The
// other arguments are those of [Customer.Checkout].
//
// It returns an error that wraps [ErrInvalidArgument], without a request,
// when the builder has no price or holds an earlier error.
func (b *SubscriptionBuilder) Checkout(ctx context.Context, sessionOpts, customerOpts Options) (*Checkout, error) {
	if len(b.errs) > 0 {
		return nil, errors.Join(b.errs...)
	}
	if len(b.items) == 0 {
		return nil, fmt.Errorf("%w: a subscription needs at least one price", ErrInvalidArgument)
	}
	data := Options{}
	if sub, _ := asOptions(sessionOpts["subscription_data"]); sub["billing_mode"] == nil {
		data["billing_mode"] = Options{"type": "classic"}
	}
	if rates := taxRates(b.cu.billableModel()); rates != nil {
		data["default_tax_rates"] = rates
	}
	if !b.skipTrial && b.trialEnds != nil {
		data["trial_end"] = max(b.trialEnds.Unix(), b.e.clock().Add(minCheckoutTrial).Unix())
	} else if b.anchor != nil {
		data["billing_cycle_anchor"] = *b.anchor
		data["proration_behavior"] = b.prorationBehavior()
	}
	metadata := Options{}
	for k, v := range b.metadata {
		metadata[k] = v
	}
	metadata["name"], metadata["type"] = b.typ, b.typ
	data["metadata"] = metadata

	payload := Options{"line_items": b.Items(), "mode": "subscription", "subscription_data": data}
	merged := deepMerge(payload, sessionOpts)
	settings := checkoutSettings{
		coupon: b.coupon, promotion: b.promotion,
		allowPromotionCodes: b.allowPromotionCodes, collectTaxIDs: b.collectTaxIDs,
	}
	return b.e.createCheckout(ctx, b.cu, settings, nil, merged, customerOpts)
}

// embeddedUIModes are the ui_mode values of a session that a page embeds.
// Older API versions name them "embedded" and "custom".
var embeddedUIModes = []string{"embedded", "embedded_page", "custom", "elements"}

// uiModes maps the ui_mode names of older API versions to the current ones.
var uiModes = map[string]string{"hosted": "hosted_page", "embedded": "embedded_page", "custom": "elements"}

// createCheckout creates a Checkout session. owner is nil for a guest.
func (e *engine) createCheckout(ctx context.Context, owner customerOps, s checkoutSettings, items []Options, sessionOpts, customerOpts Options) (*Checkout, error) {
	defaults := Options{"mode": "payment"}
	if s.allowPromotionCodes {
		defaults["allow_promotion_codes"] = true
	}
	if e.cfg.CalculateTaxes {
		defaults["automatic_tax"] = Options{"enabled": true}
	}
	var discounts []any
	if s.coupon != "" {
		discounts = append(discounts, Options{"coupon": s.coupon})
	}
	if s.promotion != "" {
		discounts = append(discounts, Options{"promotion_code": s.promotion})
	}
	if discounts != nil {
		defaults["discounts"] = discounts
	}
	if len(items) > 0 {
		lines := make([]any, len(items))
		for i, item := range items {
			line := mergeOptions(nil, item)
			if line["quantity"] == nil {
				line["quantity"] = 1
			}
			lines[i] = line
		}
		defaults["line_items"] = lines
	}
	if e.cfg.CalculateTaxes || s.collectTaxIDs {
		defaults["tax_id_collection"] = Options{"enabled": true}
	}
	data := mergeOptions(defaults, sessionOpts)

	if owner != nil {
		customer, err := owner.createOrGet(ctx, customerOpts)
		if err != nil {
			return nil, err
		}
		data["customer"] = customer.ID
	}
	var err error
	if collection, _ := asOptions(data["tax_id_collection"]); data["customer"] != nil && truthy(collection["enabled"]) {
		// A customer who gives a tax ID must give the address and the name
		// that go with it.
		if _, ok := data["billing_address_collection"]; !ok {
			data["billing_address_collection"] = "required"
		}
		if data, err = setNested(data, "auto", "customer_update", "name"); err != nil {
			return nil, err
		}
		if update, _ := asOptions(data["customer_update"]); update["address"] == nil {
			// Stripe refuses tax ID collection for a customer without an
			// address unless the address entered is saved.
			if data, err = setNested(data, "auto", "customer_update", "address"); err != nil {
				return nil, err
			}
		}
	}
	// Webhooks leave the customer alone while the customer pays on the
	// page; this mark tells them so.
	switch invoice, _ := asOptions(data["invoice_creation"]); {
	case data["mode"] == "payment" && truthy(invoice["enabled"]):
		data, err = setNested(data, true, "invoice_creation", "invoice_data", "metadata", "is_on_session_checkout")
	case data["mode"] == "subscription":
		data, err = setNested(data, true, "subscription_data", "metadata", "is_on_session_checkout")
	}
	if err != nil {
		return nil, err
	}
	if mode, ok := data["ui_mode"].(string); ok {
		if slices.Contains(embeddedUIModes, mode) && data["redirect_on_completion"] == "never" {
			delete(data, "return_url")
		}
		if current, ok := uiModes[mode]; ok {
			data["ui_mode"] = current
		}
	}

	var session stripe.CheckoutSession
	if err := e.call(ctx, http.MethodPost, "/v1/checkout/sessions", data, &session); err != nil {
		return nil, err
	}
	return &Checkout{Session: &session}, nil
}

// setNested returns a copy of o with value at the path of keys. The maps on
// the path are copied, so o and the maps in it do not change. It returns an
// error that wraps [ErrInvalidOptions] when a value on the path is not a
// map.
func setNested(o Options, value any, keys ...string) (Options, error) {
	out := maps.Clone(o)
	if out == nil {
		out = Options{}
	}
	if len(keys) == 0 {
		return out, nil
	}
	key, rest := keys[0], keys[1:]
	if len(rest) == 0 {
		out[key] = value
		return out, nil
	}
	var child Options
	if v, ok := out[key]; ok && v != nil {
		var isMap bool
		if child, isMap = asOptions(v); !isMap {
			return nil, fmt.Errorf("%w: %s is %T, want a map", ErrInvalidOptions, key, v)
		}
	}
	child, err := setNested(child, value, rest...)
	if err != nil {
		return nil, err
	}
	out[key] = child
	return out, nil
}

// deepMerge returns base with over laid on top. Where both hold a map under
// the same key, the maps merge key by key; otherwise the value in over wins.
// Neither input changes.
func deepMerge(base, over Options) Options {
	out := maps.Clone(base)
	if out == nil {
		out = Options{}
	}
	for k, v := range over {
		bm, baseIsMap := asOptions(out[k])
		om, overIsMap := asOptions(v)
		if baseIsMap && overIsMap {
			out[k] = deepMerge(bm, om)
			continue
		}
		out[k] = v
	}
	return out
}
