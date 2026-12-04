package cashier

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"time"

	"github.com/stripe/stripe-go/v87"
)

// customerOps is what the builder needs from a [Customer] handle. It hides
// the model type, so the builder is not generic.
type customerOps interface {
	createOrGet(ctx context.Context, opts Options) (*stripe.Customer, error)
	updateDefaultPaymentMethod(ctx context.Context, id string) error
	billableModel() BillableModel
}

func (cu *Customer[M]) createOrGet(ctx context.Context, opts Options) (*stripe.Customer, error) {
	return cu.CreateOrGetStripeCustomer(ctx, opts)
}

func (cu *Customer[M]) updateDefaultPaymentMethod(ctx context.Context, id string) error {
	_, err := cu.UpdateDefaultPaymentMethod(ctx, id)
	return err
}

func (cu *Customer[M]) billableModel() BillableModel { return cu.model }

// NewSubscription starts a subscription of the given type with prices, each
// with quantity 1. An empty type means [DefaultSubscription]. Finish with
// [SubscriptionBuilder.Create] or [SubscriptionBuilder.Add].
func (cu *Customer[M]) NewSubscription(typ string, prices ...string) *SubscriptionBuilder {
	if typ == "" {
		typ = DefaultSubscription
	}
	b := &SubscriptionBuilder{e: cu.c.engine, cu: cu, typ: typ}
	for _, price := range prices {
		b.Price(price)
	}
	return b
}

// SubscriptionBuilder collects the settings of a new subscription. Its
// methods return the builder, so calls chain. A method that gets an argument
// it cannot use records an error, and Create returns it. A builder is not safe
// for concurrent use.
type SubscriptionBuilder struct {
	e   *engine
	cu  customerOps
	typ string

	items      []Options
	trialEnds  *time.Time
	skipTrial  bool
	anchor     *int64
	thresholds Options
	metadata   map[string]string
	coupon     string
	promotion  string
	errs       []error
	behaviour

	allowPromotionCodes bool
	collectTaxIDs       bool
}

// Price adds price with quantity 1. Adding a price again replaces it.
func (b *SubscriptionBuilder) Price(price string) *SubscriptionBuilder {
	return b.PriceWithQuantity(price, 1)
}

// PriceWithQuantity adds price with the given quantity. Adding a price again
// replaces it.
func (b *SubscriptionBuilder) PriceWithQuantity(price string, quantity int64) *SubscriptionBuilder {
	return b.addItem(Options{"price": price}, &quantity)
}

// MeteredPrice adds a metered price, which has no quantity.
func (b *SubscriptionBuilder) MeteredPrice(price string) *SubscriptionBuilder {
	return b.addItem(Options{"price": price}, nil)
}

// PriceItem adds an item with all of its Stripe parameters, for example
// "price_data" for a price that does not exist yet. A missing "quantity"
// means 1; a nil "quantity" sends none, as a metered price needs. An item with a "price" replaces an earlier item with that price.
func (b *SubscriptionBuilder) PriceItem(item Options) *SubscriptionBuilder {
	item = mergeOptions(nil, item)
	var quantity *int64
	q, set := item["quantity"]
	if set && q == nil {
		// An explicit nil quantity, as for a metered price, sends none.
		delete(item, "quantity")
		return b.addItem(item, nil)
	}
	switch q := q.(type) {
	case nil:
		one := int64(1)
		quantity = &one
	case int:
		v := int64(q)
		quantity = &v
	case int64:
		quantity = &q
	default:
		// Keep a quantity of another type as given.
	}
	return b.addItem(item, quantity)
}

func (b *SubscriptionBuilder) addItem(item Options, quantity *int64) *SubscriptionBuilder {
	if quantity != nil {
		item["quantity"] = *quantity
	}
	price, _ := item["price"].(string)
	if price != "" {
		if rates := priceTaxRates(b.cu.billableModel(), price); rates != nil {
			item["tax_rates"] = rates
		}
		for i, existing := range b.items {
			if existing["price"] == price {
				b.items[i] = item
				return b
			}
		}
	}
	b.items = append(b.items, item)
	return b
}

// Quantity sets the quantity of the only price. With no price, or with more
// than one, Create returns an error that wraps [ErrInvalidArgument]; use
// [SubscriptionBuilder.PriceWithQuantity] then.
func (b *SubscriptionBuilder) Quantity(quantity int64) *SubscriptionBuilder {
	switch len(b.items) {
	case 0:
		b.errs = append(b.errs, fmt.Errorf("%w: set a price before its quantity", ErrInvalidArgument))
		return b
	case 1:
	default:
		b.errs = append(b.errs, fmt.Errorf("%w: the subscription has several prices; name the price", ErrInvalidArgument))
		return b
	}
	b.items[0]["quantity"] = quantity
	return b
}

// TrialDays starts the subscription with a trial of the given number of
// days from now.
func (b *SubscriptionBuilder) TrialDays(days int) *SubscriptionBuilder {
	t := time.Now().AddDate(0, 0, days)
	b.trialEnds = &t
	return b
}

// TrialUntil starts the subscription with a trial that ends at t.
func (b *SubscriptionBuilder) TrialUntil(t time.Time) *SubscriptionBuilder {
	b.trialEnds = &t
	return b
}

// SkipTrial starts the subscription without a trial, even when its price has
// a default trial.
func (b *SubscriptionBuilder) SkipTrial() *SubscriptionBuilder {
	b.skipTrial = true
	return b
}

// AnchorBillingCycleOn sets the date from which the billing periods count.
func (b *SubscriptionBuilder) AnchorBillingCycleOn(t time.Time) *SubscriptionBuilder {
	unix := t.Unix()
	b.anchor = &unix
	return b
}

// WithBillingThresholds sets Stripe's billing thresholds, for example
// Options{"amount_gte": 10000}.
func (b *SubscriptionBuilder) WithBillingThresholds(thresholds Options) *SubscriptionBuilder {
	b.thresholds = thresholds
	return b
}

// WithMetadata sets the metadata of the Stripe subscription.
func (b *SubscriptionBuilder) WithMetadata(metadata map[string]string) *SubscriptionBuilder {
	b.metadata = maps.Clone(metadata)
	return b
}

// WithCoupon applies a coupon to the new subscription.
func (b *SubscriptionBuilder) WithCoupon(couponID string) *SubscriptionBuilder {
	b.coupon = couponID
	return b
}

// WithPromotionCode applies a promotion code, by its ID, to the new
// subscription.
func (b *SubscriptionBuilder) WithPromotionCode(promotionCodeID string) *SubscriptionBuilder {
	b.promotion = promotionCodeID
	return b
}

// Items returns a copy of the items that Create sends, in order.
func (b *SubscriptionBuilder) Items() []Options {
	out := make([]Options, len(b.items))
	for i, item := range b.items {
		out[i] = mergeOptions(nil, item)
	}
	return out
}

// Add creates the subscription without a new payment method. It is
// [SubscriptionBuilder.Create] with an empty payment method.
func (b *SubscriptionBuilder) Add(ctx context.Context, customerOpts, subscriptionOpts Options) (*Subscription, error) {
	return b.Create(ctx, "", customerOpts, subscriptionOpts)
}

// CreateAndSendInvoice creates the subscription and lets Stripe email an
// invoice instead of charging a payment method. The invoice is due in 30
// days unless subscriptionOpts sets "days_until_due".
func (b *SubscriptionBuilder) CreateAndSendInvoice(ctx context.Context, customerOpts, subscriptionOpts Options) (*Subscription, error) {
	opts := mergeOptions(Options{"days_until_due": 30}, subscriptionOpts)
	opts["collection_method"] = "send_invoice"
	return b.Create(ctx, "", customerOpts, opts)
}

// Create creates the Stripe customer when the model has none, makes
// paymentMethod its default when it is not empty, creates the Stripe
// subscription and stores it with its items. customerOpts go to the customer
// create request; keys in subscriptionOpts replace the subscription request's
// own.
//
// When the first payment needs the customer, Create returns the stored
// subscription together with an [*IncompletePaymentError]; check for it with
// errors.Is(err, ErrIncompletePayment). When the store write fails after
// Stripe created the subscription, the error names the Stripe subscription
// and no subscription is returned.
func (b *SubscriptionBuilder) Create(ctx context.Context, paymentMethod string, customerOpts, subscriptionOpts Options) (*Subscription, error) {
	if len(b.errs) > 0 {
		return nil, errors.Join(b.errs...)
	}
	if len(b.items) == 0 {
		return nil, fmt.Errorf("%w: a subscription needs at least one price", ErrInvalidArgument)
	}
	customer, err := b.cu.createOrGet(ctx, customerOpts)
	if err != nil {
		return nil, err
	}
	if paymentMethod != "" {
		if err := b.cu.updateDefaultPaymentMethod(ctx, paymentMethod); err != nil {
			return nil, err
		}
	}

	payload := mergeOptions(b.payload(), subscriptionOpts)
	payload["customer"] = customer.ID
	var created stripe.Subscription
	if err := b.e.call(ctx, http.MethodPost, "/v1/subscriptions", payload, &created); err != nil {
		return nil, err
	}

	sub, err := b.store(ctx, &created)
	if err != nil {
		return nil, err
	}
	return sub, sub.handlePaymentFailure(ctx, paymentMethod, &b.behaviour)
}

// payload returns the subscription request without the customer.
func (b *SubscriptionBuilder) payload() Options {
	p := Options{
		"billing_mode":       Options{"type": "classic"},
		"expand":             []string{"latest_invoice.confirmation_secret"},
		"items":              b.Items(),
		"off_session":        true,
		"payment_behavior":   b.paymentBehavior(),
		"proration_behavior": b.prorationBehavior(),
	}
	if b.e.cfg.CalculateTaxes {
		p["automatic_tax"] = Options{"enabled": true}
	}
	if b.anchor != nil {
		p["billing_cycle_anchor"] = *b.anchor
	}
	if len(b.thresholds) > 0 {
		p["billing_thresholds"] = b.thresholds
	}
	if len(b.metadata) > 0 {
		p["metadata"] = b.metadata
	}
	switch {
	case b.skipTrial:
		p["trial_end"] = "now"
	case b.trialEnds != nil:
		p["trial_end"] = b.trialEnds.Unix()
	}
	var discounts []any
	if b.coupon != "" {
		discounts = append(discounts, Options{"coupon": b.coupon})
	}
	if b.promotion != "" {
		discounts = append(discounts, Options{"promotion_code": b.promotion})
	}
	if discounts != nil {
		p["discounts"] = discounts
	}
	if rates := taxRates(b.cu.billableModel()); rates != nil {
		p["default_tax_rates"] = rates
	}
	return p
}

// store saves the Stripe subscription as a local row, unless a row with its
// Stripe ID exists already, and returns it attached.
func (b *SubscriptionBuilder) store(ctx context.Context, created *stripe.Subscription) (*Subscription, error) {
	owner := b.cu.billableModel()
	existing, err := b.e.store.Subscriptions(ctx, SubscriptionQuery{StripeID: created.ID})
	if err != nil {
		return nil, fmt.Errorf("cashier: look up Stripe subscription %s: %w", created.ID, err)
	}
	if len(existing) > 0 {
		return existing[0].attach(b.e, owner), nil
	}

	items, err := b.e.localItems(ctx, created)
	if err != nil {
		return nil, fmt.Errorf("cashier: read the items of Stripe subscription %s: %w", created.ID, err)
	}
	now := nowSecond()
	sub := &Subscription{
		BillableKey:  owner.BillableKey(),
		Type:         b.typ,
		StripeID:     created.ID,
		StripeStatus: string(created.Status),
		CreatedAt:    &now,
		UpdatedAt:    &now,
		Items:        items,
	}
	sub.setSinglePrice()
	if !b.skipTrial && b.trialEnds != nil {
		t := b.trialEnds.Truncate(time.Second)
		sub.TrialEndsAt = &t
	}
	for _, item := range items {
		item.CreatedAt, item.UpdatedAt = &now, &now
	}
	if err := b.e.store.CreateSubscription(ctx, sub); err != nil {
		return nil, fmt.Errorf("cashier: store Stripe subscription %s: %w", created.ID, err)
	}
	return sub.attach(b.e, owner), nil
}

// localItems turns the items of a Stripe subscription into local items. A
// metered price gets its meter ID and the meter's event name.
func (e *engine) localItems(ctx context.Context, sub *stripe.Subscription) ([]*SubscriptionItem, error) {
	if sub.Items == nil {
		return nil, nil
	}
	out := make([]*SubscriptionItem, 0, len(sub.Items.Data))
	for _, si := range sub.Items.Data {
		item, err := e.localItem(ctx, si.ID, si.Price, si.Quantity)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, nil
}

func (e *engine) localItem(ctx context.Context, stripeID string, price *stripe.Price, quantity int64) (*SubscriptionItem, error) {
	item := &SubscriptionItem{StripeID: stripeID}
	if price == nil {
		return item, nil
	}
	item.StripePrice = price.ID
	if price.Product != nil {
		item.StripeProduct = price.Product.ID
	}
	// Stripe sends no quantity for a metered price, which stripe-go reads
	// as 0, so the usage type decides.
	if price.Recurring == nil || price.Recurring.UsageType != stripe.PriceRecurringUsageTypeMetered {
		q := quantity
		item.Quantity = &q
	}
	if price.Recurring != nil && price.Recurring.Meter != "" {
		meterID := price.Recurring.Meter
		eventName, err := e.meterEventName(ctx, meterID)
		if err != nil {
			return nil, err
		}
		item.MeterID, item.MeterEventName = &meterID, &eventName
	}
	return item, nil
}

func (e *engine) meterEventName(ctx context.Context, meterID string) (string, error) {
	segment, ok := pathSegment(meterID)
	if !ok {
		return "", fmt.Errorf("%w: meter ID %q is not usable in a request path", ErrInvalidArgument, meterID)
	}
	var meter stripe.BillingMeter
	if err := e.call(ctx, http.MethodGet, "/v1/billing/meters/"+segment, nil, &meter); err != nil {
		return "", err
	}
	return meter.EventName, nil
}

// setSinglePrice sets StripePrice and Quantity from the only item, or clears
// both when the subscription has several items.
func (s *Subscription) setSinglePrice() {
	if len(s.Items) == 1 {
		price := s.Items[0].StripePrice
		s.StripePrice = &price
		s.Quantity = cloneInt64(s.Items[0].Quantity)
		return
	}
	s.StripePrice, s.Quantity = nil, nil
}

func cloneInt64(v *int64) *int64 {
	if v == nil {
		return nil
	}
	c := *v
	return &c
}

// nowSecond returns the current time truncated to whole seconds, which the
// timestamp columns hold.
func nowSecond() time.Time { return time.Now().Truncate(time.Second) }
