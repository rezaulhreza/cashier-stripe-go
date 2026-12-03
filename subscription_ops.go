package cashier

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/stripe/stripe-go/v87"
)

// SwapItem is one price for [Subscription.SwapItems], with Stripe item
// parameters such as "quantity" or "price_data".
type SwapItem struct {
	Price   string
	Options Options
}

// UpdateStripeSubscription sends opts to Stripe as an update of the
// subscription and returns Stripe's answer. It does not change the local
// row.
func (s *Subscription) UpdateStripeSubscription(ctx context.Context, opts Options) (*stripe.Subscription, error) {
	path, err := s.path()
	if err != nil {
		return nil, err
	}
	var got stripe.Subscription
	if err := s.e.call(ctx, http.MethodPost, path, opts, &got); err != nil {
		return nil, err
	}
	return &got, nil
}

// AsStripeSubscription fetches the Stripe subscription. expand lists the
// fields that Stripe returns in full.
func (s *Subscription) AsStripeSubscription(ctx context.Context, expand ...string) (*stripe.Subscription, error) {
	path, err := s.path()
	if err != nil {
		return nil, err
	}
	var got stripe.Subscription
	if err := s.e.call(ctx, http.MethodGet, path, expandOptions(expand), &got); err != nil {
		return nil, err
	}
	return &got, nil
}

// SyncStripeStatus copies the Stripe status to the local row.
func (s *Subscription) SyncStripeStatus(ctx context.Context) error {
	got, err := s.AsStripeSubscription(ctx)
	if err != nil {
		return err
	}
	s.StripeStatus = string(got.Status)
	return s.save(ctx, false, FieldStripeStatus)
}

// UsesFlexibleBilling reports whether Stripe bills the subscription in the
// flexible billing mode.
func (s *Subscription) UsesFlexibleBilling(ctx context.Context) (bool, error) {
	got, err := s.AsStripeSubscription(ctx)
	if err != nil {
		return false, err
	}
	return usesFlexibleBilling(got), nil
}

func usesFlexibleBilling(sub *stripe.Subscription) bool {
	return sub.BillingMode != nil && sub.BillingMode.Type == stripe.SubscriptionBillingModeTypeFlexible
}

// Pending reports whether Stripe holds an update of the subscription until
// its payment succeeds.
func (s *Subscription) Pending(ctx context.Context) (bool, error) {
	got, err := s.AsStripeSubscription(ctx)
	if err != nil {
		return false, err
	}
	return got.PendingUpdate != nil, nil
}

// IncrementQuantity adds count to the quantity of a subscription with one
// price.
func (s *Subscription) IncrementQuantity(ctx context.Context, count int64) error {
	if err := s.guardSinglePriceChange(); err != nil {
		return err
	}
	return s.UpdateQuantity(ctx, derefInt(s.Quantity)+count)
}

// IncrementQuantityFor adds count to the quantity of the item for price.
func (s *Subscription) IncrementQuantityFor(ctx context.Context, price string, count int64) error {
	return s.changeItemQuantity(ctx, price, func(q int64) int64 { return q + count })
}

// IncrementAndInvoice adds count to the quantity of a subscription with one
// price and invoices the customer at once.
func (s *Subscription) IncrementAndInvoice(ctx context.Context, count int64) error {
	if err := s.guardIncomplete(); err != nil {
		return err
	}
	defer s.invoiceOnce()()
	return s.IncrementQuantity(ctx, count)
}

// IncrementAndInvoiceFor adds count to the quantity of the item for price and
// invoices the customer at once.
func (s *Subscription) IncrementAndInvoiceFor(ctx context.Context, price string, count int64) error {
	if err := s.guardIncomplete(); err != nil {
		return err
	}
	defer s.invoiceOnce()()
	return s.IncrementQuantityFor(ctx, price, count)
}

// DecrementQuantity takes count from the quantity of a subscription with one
// price. The quantity does not go below 1.
func (s *Subscription) DecrementQuantity(ctx context.Context, count int64) error {
	if err := s.guardSinglePriceChange(); err != nil {
		return err
	}
	return s.UpdateQuantity(ctx, max(1, derefInt(s.Quantity)-count))
}

// DecrementQuantityFor takes count from the quantity of the item for price.
// The quantity does not go below 1.
func (s *Subscription) DecrementQuantityFor(ctx context.Context, price string, count int64) error {
	return s.changeItemQuantity(ctx, price, func(q int64) int64 { return max(1, q-count) })
}

// UpdateQuantityFor sets the quantity of the item for price.
func (s *Subscription) UpdateQuantityFor(ctx context.Context, price string, quantity int64) error {
	return s.changeItemQuantity(ctx, price, func(int64) int64 { return quantity })
}

// UpdateQuantity sets the quantity of a subscription with one price. It
// returns an error that wraps [ErrSubscriptionUpdate] when the subscription is
// incomplete, and one that wraps [ErrInvalidArgument] when it has several
// prices; use [Subscription.UpdateQuantityFor] then.
func (s *Subscription) UpdateQuantity(ctx context.Context, quantity int64) error {
	if err := s.guardSinglePriceChange(); err != nil {
		return err
	}
	if len(s.Items) != 1 {
		return fmt.Errorf("%w: subscription %s has %d local items, want 1", ErrSubscriptionItemNotFound, s.StripeID, len(s.Items))
	}
	item := s.Items[0]
	// The quantity of a one-price subscription is the quantity of its item.
	got, err := s.UpdateStripeSubscription(ctx, Options{
		"expand":             []string{"latest_invoice.confirmation_secret"},
		"items":              []any{Options{"id": item.StripeID, "quantity": quantity}},
		"payment_behavior":   s.paymentBehavior(),
		"proration_behavior": s.prorationBehavior(),
	})
	if err != nil {
		return err
	}
	s.StripeStatus = string(got.Status)
	q := stripeItemQuantity(got, item.StripeID, quantity)
	s.Quantity, item.Quantity = &q, cloneInt64(&q)
	if err := s.save(ctx, true, FieldStripeStatus, FieldQuantity); err != nil {
		return err
	}
	return s.handlePaymentFailure(ctx, "", &s.behaviour)
}

func (s *Subscription) changeItemQuantity(ctx context.Context, price string, next func(int64) int64) error {
	if err := s.guardIncomplete(); err != nil {
		return err
	}
	item, err := s.FindItem(price)
	if err != nil {
		return err
	}
	// The item takes the subscription's settings for this one change. The
	// confirmation settings apply once, so they are reset on s too.
	saved := item.behaviour
	item.behaviour = s.behaviour
	s.skipConfirm, s.confirmOpts = false, nil
	defer func() { item.behaviour = saved }()
	return item.UpdateQuantity(ctx, next(derefInt(item.Quantity)))
}

// AnchorBillingCycleOn sets the billing cycle anchor that the next swap
// sends. The setting is used once.
func (s *Subscription) AnchorBillingCycleOn(t time.Time) *Subscription {
	s.anchor = t.Unix()
	return s
}

// AnchorBillingCycleNow makes the next swap start a new billing period now.
// The setting is used once.
func (s *Subscription) AnchorBillingCycleNow() *Subscription {
	s.anchor = "now"
	return s
}

// WithBillingThresholds sets the billing thresholds that the next swap sends.
// The setting is used once.
func (s *Subscription) WithBillingThresholds(thresholds Options) *Subscription {
	s.thresholds = thresholds
	return s
}

// WithPromotionCode sets a promotion code, by its ID, that the next swap
// applies. The setting is used once.
func (s *Subscription) WithPromotionCode(promotionCodeID string) *Subscription {
	s.promotion = promotionCodeID
	return s
}

// SkipTrial clears the trial end in memory, so the next swap ends the trial.
// It does not save.
func (s *Subscription) SkipTrial() *Subscription {
	s.TrialEndsAt = nil
	return s
}

// EndTrial ends the trial now in Stripe and in the local row. It does
// nothing when the subscription has no trial.
func (s *Subscription) EndTrial(ctx context.Context) error {
	if s.TrialEndsAt == nil {
		return nil
	}
	if _, err := s.UpdateStripeSubscription(ctx, Options{
		"trial_end":          "now",
		"proration_behavior": s.prorationBehavior(),
	}); err != nil {
		return err
	}
	s.TrialEndsAt = nil
	return s.save(ctx, false, FieldTrialEndsAt)
}

// ExtendTrial moves the end of the trial to t. It returns an error that wraps
// [ErrInvalidArgument], without a request, when t is not in the future.
func (s *Subscription) ExtendTrial(ctx context.Context, t time.Time) error {
	if !t.After(time.Now()) {
		return fmt.Errorf("%w: a trial can only be extended to a time in the future", ErrInvalidArgument)
	}
	if _, err := s.UpdateStripeSubscription(ctx, Options{
		"trial_end":          t.Unix(),
		"proration_behavior": s.prorationBehavior(),
	}); err != nil {
		return err
	}
	trial := t.Truncate(time.Second)
	s.TrialEndsAt = &trial
	return s.save(ctx, false, FieldTrialEndsAt)
}

// Swap replaces the prices of the subscription with prices. A
// one-price subscription that swaps to one price keeps its quantity. Keys in
// opts replace the request's own.
func (s *Subscription) Swap(ctx context.Context, prices []string, opts Options) error {
	items := make([]SwapItem, len(prices))
	for i, p := range prices {
		items[i] = SwapItem{Price: p}
	}
	return s.SwapItems(ctx, items, opts)
}

// SwapAndInvoice swaps the prices and invoices the customer at once.
func (s *Subscription) SwapAndInvoice(ctx context.Context, prices []string, opts Options) error {
	defer s.invoiceOnce()()
	return s.Swap(ctx, prices, opts)
}

// SwapItemsAndInvoice swaps the items and invoices the customer at once.
func (s *Subscription) SwapItemsAndInvoice(ctx context.Context, items []SwapItem, opts Options) error {
	defer s.invoiceOnce()()
	return s.SwapItems(ctx, items, opts)
}

// SwapItems replaces the items of the subscription with items. Prices that
// the subscription has and items does not are removed. The trial end stays
// while the subscription is on trial; otherwise the trial ends now. A
// cancelled subscription on its grace period is no longer cancelled after a
// swap.
//
// It returns an error that wraps [ErrInvalidArgument] for no items and one
// that wraps [ErrSubscriptionUpdate] when the subscription is incomplete,
// both without a request. When the swap's payment needs the customer, it
// returns an [*IncompletePaymentError] after saving the new state.
func (s *Subscription) SwapItems(ctx context.Context, items []SwapItem, opts Options) error {
	if len(items) == 0 {
		return fmt.Errorf("%w: swap needs at least one price", ErrInvalidArgument)
	}
	for _, it := range items {
		if it.Price == "" {
			return fmt.Errorf("%w: every swap item needs a Price; for price_data, use a label of your own", ErrInvalidArgument)
		}
	}
	if err := s.guardIncomplete(); err != nil {
		return err
	}
	if _, err := s.path(); err != nil {
		return err
	}
	payload, err := s.swapPayload(ctx, items, opts)
	if err != nil {
		return err
	}
	s.anchor, s.thresholds, s.promotion = nil, nil, ""
	got, err := s.UpdateStripeSubscription(ctx, payload)
	if err != nil {
		return err
	}
	s.StripeStatus = string(got.Status)
	fields := []SubscriptionField{FieldStripeStatus}
	// A cancellation ends only when the swap told Stripe so and Stripe
	// applied the swap; a pending update keeps it.
	if payload["cancel_at_period_end"] == false && got.PendingUpdate == nil {
		s.EndsAt = nil
		fields = append(fields, FieldEndsAt)
	}
	if err := s.syncItems(ctx, got, fields...); err != nil {
		return err
	}
	return s.handlePaymentFailure(ctx, "", &s.behaviour)
}

// swapPayload builds the update for a swap. It fetches the Stripe
// subscription to remove the items that the swap leaves out.
func (s *Subscription) swapPayload(ctx context.Context, items []SwapItem, opts Options) (Options, error) {
	singleSwap := s.HasSinglePrice() && len(items) == 1
	type keyed struct {
		price string
		item  Options
	}
	var list []keyed
	index := map[string]int{}
	for _, it := range items {
		item := Options{}
		if rates := priceTaxRates(s.owner, it.Price); rates != nil {
			item["tax_rates"] = rates
		}
		if _, ok := it.Options["price_data"]; !ok {
			item["price"] = it.Price
		}
		if singleSwap && s.Quantity != nil {
			item["quantity"] = *s.Quantity
		}
		item = mergeOptions(item, it.Options)
		if i, ok := index[it.Price]; ok {
			list[i].item = item
			continue
		}
		index[it.Price] = len(list)
		list = append(list, keyed{it.Price, item})
	}

	current, err := s.AsStripeSubscription(ctx)
	if err != nil {
		return nil, err
	}
	flexible := usesFlexibleBilling(current)
	if current.Items != nil {
		for _, si := range current.Items.Data {
			priceID := ""
			if si.Price != nil {
				priceID = si.Price.ID
			}
			if i, ok := index[priceID]; ok {
				if _, has := list[i].item["id"]; !has {
					list[i].item["id"] = si.ID
				}
				continue
			}
			removed := Options{"id": si.ID, "deleted": true}
			if isMetered(si.Price) && !flexible {
				removed["clear_usage"] = true
			}
			index[priceID] = len(list)
			list = append(list, keyed{priceID, removed})
		}
	}

	itemList := make([]any, len(list))
	for i, k := range list {
		itemList[i] = k.item
	}
	payload := Options{
		"items":              itemList,
		"payment_behavior":   s.paymentBehavior(),
		"proration_behavior": s.prorationBehavior(),
		"expand":             []string{"latest_invoice.confirmation_secret"},
	}
	if s.promotion != "" {
		payload["discounts"] = []any{Options{"promotion_code": s.promotion}}
	}
	if s.paymentBehavior() != PaymentPendingIfIncomplete {
		payload["cancel_at_period_end"] = false
	}
	payload = mergeOptions(payload, opts)
	if s.anchor != nil {
		payload["billing_cycle_anchor"] = s.anchor
	}
	if s.thresholds != nil {
		payload["billing_thresholds"] = s.thresholds
	}
	if s.OnTrial() {
		payload["trial_end"] = s.TrialEndsAt.Unix()
	} else {
		payload["trial_end"] = "now"
	}
	return payload, nil
}

// syncItems makes the local items match the items of got, sets the single
// price and quantity, and saves them with fields in one store call.
func (s *Subscription) syncItems(ctx context.Context, got *stripe.Subscription, fields ...SubscriptionField) error {
	items, err := s.e.localItems(ctx, got)
	if err != nil {
		return err
	}
	for _, item := range items {
		for _, old := range s.Items {
			if old.StripeID == item.StripeID {
				item.ID, item.CreatedAt = old.ID, old.CreatedAt
			}
		}
	}
	s.Items = items
	s.setSinglePrice()
	return s.save(ctx, true, append(fields, FieldStripePrice, FieldQuantity)...)
}

// AddPrice adds price with quantity to the subscription. It returns an error
// that wraps [ErrSubscriptionUpdate], without a request, when the
// subscription is incomplete or already has the price.
func (s *Subscription) AddPrice(ctx context.Context, price string, quantity int64, opts Options) error {
	return s.addPrice(ctx, price, &quantity, opts)
}

// AddPriceAndInvoice adds price and invoices the customer at once.
func (s *Subscription) AddPriceAndInvoice(ctx context.Context, price string, quantity int64, opts Options) error {
	defer s.invoiceOnce()()
	return s.addPrice(ctx, price, &quantity, opts)
}

// AddMeteredPrice adds a metered price, which has no quantity.
func (s *Subscription) AddMeteredPrice(ctx context.Context, price string, opts Options) error {
	return s.addPrice(ctx, price, nil, opts)
}

// AddMeteredPriceAndInvoice adds a metered price and invoices the customer at
// once.
func (s *Subscription) AddMeteredPriceAndInvoice(ctx context.Context, price string, opts Options) error {
	defer s.invoiceOnce()()
	return s.addPrice(ctx, price, nil, opts)
}

func (s *Subscription) addPrice(ctx context.Context, price string, quantity *int64, opts Options) error {
	if err := s.guardIncomplete(); err != nil {
		return err
	}
	if _, err := s.path(); err != nil {
		return err
	}
	if slices.ContainsFunc(s.Items, func(i *SubscriptionItem) bool { return i.StripePrice == price }) {
		return fmt.Errorf("%w: price %q is already on subscription %s", ErrSubscriptionUpdate, price, s.StripeID)
	}
	params := Options{
		"subscription":       s.StripeID,
		"price":              price,
		"payment_behavior":   s.paymentBehavior(),
		"proration_behavior": s.prorationBehavior(),
	}
	if quantity != nil {
		params["quantity"] = *quantity
	}
	if rates := priceTaxRates(s.owner, price); rates != nil {
		params["tax_rates"] = rates
	}
	var created stripe.SubscriptionItem
	if err := s.e.call(ctx, http.MethodPost, "/v1/subscription_items", mergeOptions(params, opts), &created); err != nil {
		return err
	}
	item, err := s.e.localItem(ctx, created.ID, created.Price, created.Quantity)
	if err != nil {
		return err
	}
	got, err := s.AsStripeSubscription(ctx)
	if err != nil {
		return err
	}
	s.Items = append(s.Items, item)
	s.StripePrice, s.Quantity = nil, nil
	s.StripeStatus = string(got.Status)
	if err := s.save(ctx, true, FieldStripeStatus, FieldStripePrice, FieldQuantity); err != nil {
		return err
	}
	return s.handlePaymentFailure(ctx, "", &s.behaviour)
}

// RemovePrice removes price from the subscription. It returns an error that
// wraps [ErrSubscriptionUpdate], without a request, when price is the last
// price.
func (s *Subscription) RemovePrice(ctx context.Context, price string) error {
	if s.HasSinglePrice() {
		return fmt.Errorf("%w: price %q is the last price on subscription %s", ErrSubscriptionUpdate, price, s.StripeID)
	}
	item, err := s.FindItem(price)
	if err != nil {
		return err
	}
	stripeItem, err := item.AsStripeSubscriptionItem(ctx)
	if err != nil {
		return err
	}
	params := Options{"proration_behavior": s.prorationBehavior()}
	if isMetered(stripeItem.Price) {
		flexible, err := s.UsesFlexibleBilling(ctx)
		if err != nil {
			return err
		}
		if !flexible {
			params["clear_usage"] = true
		}
	}
	path, err := item.path()
	if err != nil {
		return err
	}
	var deleted stripe.SubscriptionItem
	if err := s.e.call(ctx, http.MethodDelete, path, params, &deleted); err != nil {
		return err
	}

	s.Items = slices.DeleteFunc(s.Items, func(i *SubscriptionItem) bool { return i.StripePrice == price })
	if len(s.Items) < 2 {
		s.setSinglePrice()
	}
	return s.save(ctx, true, FieldStripePrice, FieldQuantity)
}

// Cancel cancels the subscription at the end of its period. A subscription
// on trial ends when its trial ends. Until then it is on its grace period and
// can be resumed. Keys in opts, such as "cancellation_details", go to Stripe.
func (s *Subscription) Cancel(ctx context.Context, opts Options) error {
	params := mergeOptions(opts, nil)
	params["cancel_at_period_end"] = true
	got, err := s.UpdateStripeSubscription(ctx, params)
	if err != nil {
		return err
	}
	s.StripeStatus = string(got.Status)
	switch {
	case s.OnTrial():
		s.EndsAt = cloneTimePtr(s.TrialEndsAt)
	case periodEnd(got) != nil:
		s.EndsAt = periodEnd(got)
	case got.CancelAt != 0:
		s.EndsAt = unixTime(got.CancelAt)
	default:
		if s.EndsAt, err = s.CurrentPeriodEnd(ctx); err != nil {
			return err
		}
	}
	if s.EndsAt == nil {
		return fmt.Errorf("%w: Stripe gave no end for the period of subscription %s", ErrSubscriptionUpdate, s.StripeID)
	}
	return s.save(ctx, false, FieldStripeStatus, FieldEndsAt)
}

// CancelAt cancels the subscription at t. Keys in opts go to Stripe.
func (s *Subscription) CancelAt(ctx context.Context, t time.Time, opts Options) error {
	params := mergeOptions(opts, nil)
	params["cancel_at"] = t.Unix()
	params["proration_behavior"] = s.prorationBehavior()
	got, err := s.UpdateStripeSubscription(ctx, params)
	if err != nil {
		return err
	}
	s.StripeStatus = string(got.Status)
	s.EndsAt = unixTime(got.CancelAt)
	if s.EndsAt == nil {
		ends := t.Truncate(time.Second)
		s.EndsAt = &ends
	}
	return s.save(ctx, false, FieldStripeStatus, FieldEndsAt)
}

// CancelNow cancels the subscription at once. With the default proration
// behaviour, Stripe credits the unused time. Keys in opts go to Stripe.
func (s *Subscription) CancelNow(ctx context.Context, opts Options) error {
	return s.cancelNow(ctx, opts, false)
}

// CancelNowAndInvoice cancels the subscription at once and invoices any
// pending usage and prorations.
func (s *Subscription) CancelNowAndInvoice(ctx context.Context, opts Options) error {
	return s.cancelNow(ctx, opts, true)
}

func (s *Subscription) cancelNow(ctx context.Context, opts Options, invoice bool) error {
	path, err := s.path()
	if err != nil {
		return err
	}
	params := mergeOptions(opts, nil)
	params["prorate"] = s.prorationBehavior() == ProrationCreateProrations
	if invoice {
		params["invoice_now"] = true
	}
	var got stripe.Subscription
	if err := s.e.call(ctx, http.MethodDelete, path, params, &got); err != nil {
		return err
	}
	return s.MarkAsCanceled(ctx)
}

// MarkAsCanceled records in the local row that the subscription was cancelled
// now. It sends nothing to Stripe.
func (s *Subscription) MarkAsCanceled(ctx context.Context) error {
	now := nowSecond()
	s.StripeStatus = string(stripe.SubscriptionStatusCanceled)
	s.EndsAt = &now
	return s.save(ctx, false, FieldStripeStatus, FieldEndsAt)
}

// Resume undoes a cancellation while the subscription is on its grace period.
// It returns an error that wraps [ErrNotOnGracePeriod], without a request,
// otherwise.
func (s *Subscription) Resume(ctx context.Context) error {
	if !s.OnGracePeriod() {
		return fmt.Errorf("%w: subscription %s", ErrNotOnGracePeriod, s.StripeID)
	}
	params := Options{"cancel_at_period_end": false, "trial_end": "now"}
	if s.OnTrial() {
		params["trial_end"] = s.TrialEndsAt.Unix()
	}
	got, err := s.UpdateStripeSubscription(ctx, params)
	if err != nil {
		return err
	}
	s.StripeStatus = string(got.Status)
	s.EndsAt = nil
	return s.save(ctx, false, FieldStripeStatus, FieldEndsAt)
}

// CurrentPeriodStart returns the earliest start of the current period among
// the subscription's items, or nil when Stripe gives none. It fetches each
// item.
func (s *Subscription) CurrentPeriodStart(ctx context.Context) (*time.Time, error) {
	return s.period(ctx, func(si *stripe.SubscriptionItem) int64 { return si.CurrentPeriodStart }, func(a, b time.Time) bool { return a.Before(b) })
}

// CurrentPeriodEnd returns the latest end of the current period among the
// subscription's items, or nil when Stripe gives none. It fetches each item.
func (s *Subscription) CurrentPeriodEnd(ctx context.Context) (*time.Time, error) {
	return s.period(ctx, func(si *stripe.SubscriptionItem) int64 { return si.CurrentPeriodEnd }, func(a, b time.Time) bool { return a.After(b) })
}

func (s *Subscription) period(ctx context.Context, field func(*stripe.SubscriptionItem) int64, better func(a, b time.Time) bool) (*time.Time, error) {
	var out *time.Time
	for _, item := range s.Items {
		item.sub = s
		si, err := item.AsStripeSubscriptionItem(ctx)
		if err != nil {
			return nil, err
		}
		if t := unixTime(field(si)); t != nil && (out == nil || better(*t, *out)) {
			out = t
		}
	}
	return out, nil
}

// SyncTaxRates sends the model's current tax rates to the subscription and
// its items. Rates that the model no longer has are removed.
//
// It returns an error that wraps [ErrDetached], without a request, for a
// subscription loaded without its owner, such as one from
// [Cashier.Subscriptions], because it cannot read the owner's rates.
func (s *Subscription) SyncTaxRates(ctx context.Context) error {
	if s.owner == nil {
		return fmt.Errorf("%w: subscription %s was loaded without its owner; load it with Customer.Subscription", ErrDetached, s.StripeID)
	}
	var rates any
	if r := taxRates(s.owner); r != nil {
		rates = r
	}
	if _, err := s.UpdateStripeSubscription(ctx, Options{
		"default_tax_rates":  rates,
		"proration_behavior": s.prorationBehavior(),
	}); err != nil {
		return err
	}
	for _, item := range s.Items {
		item.sub = s
		var itemRates any
		if r := priceTaxRates(s.owner, item.StripePrice); r != nil {
			itemRates = r
		}
		if _, err := item.UpdateStripeSubscriptionItem(ctx, Options{
			"tax_rates":          itemRates,
			"proration_behavior": s.prorationBehavior(),
		}); err != nil {
			return err
		}
	}
	return nil
}

// LatestPayment returns the payment of the subscription's latest invoice, or
// nil when the invoice has no payment intent.
func (s *Subscription) LatestPayment(ctx context.Context) (*Payment, error) {
	got, err := s.AsStripeSubscription(ctx, "latest_invoice.payments")
	if err != nil {
		return nil, err
	}
	inv := got.LatestInvoice
	if inv == nil || inv.Payments == nil || len(inv.Payments.Data) == 0 {
		return nil, nil
	}
	last := inv.Payments.Data[len(inv.Payments.Data)-1]
	if last.Payment == nil || last.Payment.PaymentIntent == nil || last.Payment.PaymentIntent.ID == "" {
		return nil, nil
	}
	p := newPayment(s.e, &stripe.PaymentIntent{ID: last.Payment.PaymentIntent.ID})
	if err := p.Refresh(ctx); err != nil {
		return nil, err
	}
	return p, nil
}

// handlePaymentFailure checks the latest payment after a change that may
// charge the customer. A payment that only needs confirmation is confirmed,
// with paymentMethod when it is set. It returns an [*IncompletePaymentError]
// when the payment still needs the customer. The confirmation settings of b
// apply once and are then reset.
func (s *Subscription) handlePaymentFailure(ctx context.Context, paymentMethod string, b *behaviour) error {
	skip, confirmOpts := b.skipConfirm, b.confirmOpts
	b.skipConfirm, b.confirmOpts = false, nil
	if skip || !s.HasIncompletePayment() {
		return nil
	}
	payment, err := s.LatestPayment(ctx)
	if err != nil || payment == nil {
		return err
	}
	verr := payment.Validate()
	if verr == nil || !payment.RequiresConfirmation() {
		return verr
	}

	opts := mergeOptions(confirmOpts, nil)
	if paymentMethod != "" {
		opts["payment_method"] = paymentMethod
	}
	if err := payment.Confirm(ctx, opts); err != nil {
		var se *stripe.Error
		if !errors.As(err, &se) || se.Type != stripe.ErrorTypeCard {
			return err
		}
		// A declined card changes the payment's status at Stripe, but the
		// confirm call returns only the error.
		if err := payment.Refresh(ctx); err != nil {
			return err
		}
	}
	if err := s.SyncStripeStatus(ctx); err != nil {
		return err
	}
	if s.HasIncompletePayment() {
		return payment.Validate()
	}
	return nil
}

// UpdateQuantity sets the item's quantity. It returns an error that wraps
// [ErrSubscriptionUpdate], without a request, when the subscription is
// incomplete.
func (i *SubscriptionItem) UpdateQuantity(ctx context.Context, quantity int64) error {
	sub, err := i.subscription()
	if err != nil {
		return err
	}
	if err := sub.guardIncomplete(); err != nil {
		return err
	}
	got, err := i.UpdateStripeSubscriptionItem(ctx, Options{
		"payment_behavior":   i.paymentBehavior(),
		"proration_behavior": i.prorationBehavior(),
		"quantity":           quantity,
	})
	if err != nil {
		return err
	}
	q := got.Quantity
	i.Quantity = &q
	return sub.afterItemChange(ctx, i, &i.behaviour)
}

// IncrementQuantity adds count to the item's quantity.
func (i *SubscriptionItem) IncrementQuantity(ctx context.Context, count int64) error {
	return i.UpdateQuantity(ctx, derefInt(i.Quantity)+count)
}

// IncrementAndInvoice adds count to the item's quantity and invoices the
// customer at once.
func (i *SubscriptionItem) IncrementAndInvoice(ctx context.Context, count int64) error {
	saved := i.proration
	i.AlwaysInvoice()
	defer func() { i.proration = saved }()
	return i.IncrementQuantity(ctx, count)
}

// DecrementQuantity takes count from the item's quantity. The quantity does
// not go below 1.
func (i *SubscriptionItem) DecrementQuantity(ctx context.Context, count int64) error {
	return i.UpdateQuantity(ctx, max(1, derefInt(i.Quantity)-count))
}

// Swap moves the item to price and keeps its quantity. Keys in opts replace
// the request's own.
func (i *SubscriptionItem) Swap(ctx context.Context, price string, opts Options) error {
	sub, err := i.subscription()
	if err != nil {
		return err
	}
	if err := sub.guardIncomplete(); err != nil {
		return err
	}
	params := Options{
		"price":              price,
		"payment_behavior":   i.paymentBehavior(),
		"proration_behavior": i.prorationBehavior(),
	}
	if i.Quantity != nil {
		params["quantity"] = *i.Quantity
	}
	if rates := priceTaxRates(sub.owner, price); rates != nil {
		params["tax_rates"] = rates
	}
	got, err := i.UpdateStripeSubscriptionItem(ctx, mergeOptions(params, opts))
	if err != nil {
		return err
	}
	local, err := sub.e.localItem(ctx, got.ID, got.Price, got.Quantity)
	if err != nil {
		return err
	}
	i.StripeProduct, i.StripePrice = local.StripeProduct, local.StripePrice
	i.Quantity, i.MeterID, i.MeterEventName = local.Quantity, local.MeterID, local.MeterEventName
	return sub.afterItemChange(ctx, i, &i.behaviour)
}

// SwapAndInvoice moves the item to price and invoices the customer at once.
func (i *SubscriptionItem) SwapAndInvoice(ctx context.Context, price string, opts Options) error {
	saved := i.proration
	i.AlwaysInvoice()
	defer func() { i.proration = saved }()
	return i.Swap(ctx, price, opts)
}

// afterItemChange copies an item change to a one-price subscription, syncs
// the status, saves the subscription with its items and checks the payment.
func (s *Subscription) afterItemChange(ctx context.Context, item *SubscriptionItem, b *behaviour) error {
	got, err := s.AsStripeSubscription(ctx)
	if err != nil {
		return err
	}
	if s.HasSinglePrice() {
		price := item.StripePrice
		s.StripePrice, s.Quantity = &price, cloneInt64(item.Quantity)
	}
	s.StripeStatus = string(got.Status)
	if !slices.Contains(s.Items, item) {
		return fmt.Errorf("%w: item %s is not one of the items of subscription %s", ErrSubscriptionItemNotFound, item.StripeID, s.StripeID)
	}
	if err := s.save(ctx, true, FieldStripeStatus, FieldStripePrice, FieldQuantity); err != nil {
		return err
	}
	return s.handlePaymentFailure(ctx, "", b)
}

// CurrentPeriodStart returns the start of the item's current period, or nil.
func (i *SubscriptionItem) CurrentPeriodStart(ctx context.Context) (*time.Time, error) {
	got, err := i.AsStripeSubscriptionItem(ctx)
	if err != nil {
		return nil, err
	}
	return unixTime(got.CurrentPeriodStart), nil
}

// CurrentPeriodEnd returns the end of the item's current period, or nil.
func (i *SubscriptionItem) CurrentPeriodEnd(ctx context.Context) (*time.Time, error) {
	got, err := i.AsStripeSubscriptionItem(ctx)
	if err != nil {
		return nil, err
	}
	return unixTime(got.CurrentPeriodEnd), nil
}

// UpdateStripeSubscriptionItem sends opts to Stripe as an update of the item
// and returns Stripe's answer. It does not change the local row.
func (i *SubscriptionItem) UpdateStripeSubscriptionItem(ctx context.Context, opts Options) (*stripe.SubscriptionItem, error) {
	return i.callItem(ctx, http.MethodPost, opts)
}

// AsStripeSubscriptionItem fetches the Stripe subscription item. expand lists
// the fields that Stripe returns in full.
func (i *SubscriptionItem) AsStripeSubscriptionItem(ctx context.Context, expand ...string) (*stripe.SubscriptionItem, error) {
	return i.callItem(ctx, http.MethodGet, expandOptions(expand))
}

func (i *SubscriptionItem) callItem(ctx context.Context, method string, opts Options) (*stripe.SubscriptionItem, error) {
	sub, err := i.subscription()
	if err != nil {
		return nil, err
	}
	path, err := i.path()
	if err != nil {
		return nil, err
	}
	var got stripe.SubscriptionItem
	if err := sub.e.call(ctx, method, path, opts, &got); err != nil {
		return nil, err
	}
	return &got, nil
}

func (i *SubscriptionItem) subscription() (*Subscription, error) {
	if i.sub == nil || i.sub.e == nil {
		return nil, fmt.Errorf("%w: item %s was not reached through a loaded subscription", ErrDetached, i.StripeID)
	}
	return i.sub, nil
}

func (i *SubscriptionItem) path() (string, error) {
	segment, ok := pathSegment(i.StripeID)
	if !ok {
		return "", fmt.Errorf("%w: subscription item ID %q is not usable in a request path", ErrInvalidSubscription, i.StripeID)
	}
	return "/v1/subscription_items/" + segment, nil
}

func (s *Subscription) path() (string, error) {
	if s.e == nil {
		return "", fmt.Errorf("%w: subscription %s", ErrDetached, s.StripeID)
	}
	segment, ok := pathSegment(s.StripeID)
	if !ok {
		return "", fmt.Errorf("%w: subscription ID %q is not usable in a request path", ErrInvalidSubscription, s.StripeID)
	}
	return "/v1/subscriptions/" + segment, nil
}

// save writes fields and a new update time, and with items also the items,
// in one store call.
func (s *Subscription) save(ctx context.Context, items bool, fields ...SubscriptionField) error {
	if s.e == nil {
		return fmt.Errorf("%w: subscription %s", ErrDetached, s.StripeID)
	}
	now := nowSecond()
	s.UpdatedAt = &now
	if items {
		for _, item := range s.Items {
			item.sub, item.UpdatedAt = s, &now
			if item.CreatedAt == nil {
				item.CreatedAt = &now
			}
		}
	}
	if err := s.e.store.UpdateSubscription(ctx, s, SubscriptionUpdate{Fields: fields, Items: items}); err != nil {
		return fmt.Errorf("cashier: save subscription %s: %w", s.StripeID, err)
	}
	return nil
}

// invoiceOnce sets the proration behaviour to always invoice and returns a
// function that restores the earlier setting.
func (s *Subscription) invoiceOnce() func() {
	saved := s.proration
	s.AlwaysInvoice()
	return func() { s.proration = saved }
}

func (s *Subscription) guardIncomplete() error {
	if s.Incomplete() {
		return fmt.Errorf("%w: the first payment of subscription %s is incomplete", ErrSubscriptionUpdate, s.StripeID)
	}
	return nil
}

func (s *Subscription) guardSinglePriceChange() error {
	if err := s.guardIncomplete(); err != nil {
		return err
	}
	if s.HasMultiplePrices() {
		return fmt.Errorf("%w: subscription %s has several prices; name the price", ErrInvalidArgument, s.StripeID)
	}
	return nil
}

// stripeItemQuantity returns the quantity of the item with id in sub, or
// fallback when Stripe's answer does not list it.
func stripeItemQuantity(sub *stripe.Subscription, id string, fallback int64) int64 {
	if sub.Items != nil {
		for _, si := range sub.Items.Data {
			if si.ID == id {
				return si.Quantity
			}
		}
	}
	return fallback
}

// periodEnd returns the latest end of the current period among the items
// of sub.
func periodEnd(sub *stripe.Subscription) *time.Time {
	var latest int64
	if sub.Items != nil {
		for _, si := range sub.Items.Data {
			latest = max(latest, si.CurrentPeriodEnd)
		}
	}
	return unixTime(latest)
}

func isMetered(p *stripe.Price) bool {
	return p != nil && p.Recurring != nil && p.Recurring.UsageType == stripe.PriceRecurringUsageTypeMetered
}

func unixTime(sec int64) *time.Time {
	if sec == 0 {
		return nil
	}
	t := time.Unix(sec, 0)
	return &t
}

func derefInt(v *int64) int64 {
	if v == nil {
		return 0
	}
	return *v
}

func cloneTimePtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	c := *t
	return &c
}
