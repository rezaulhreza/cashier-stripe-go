package cashier

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/stripe/stripe-go/v87"
)

// Coupon is a Stripe coupon. Read any other field through Coupon. It is safe
// for concurrent reads.
type Coupon struct {
	Coupon *stripe.Coupon

	e *engine
}

// Name returns the coupon's name, or its ID when it has no name.
func (c *Coupon) Name() string {
	if c.Coupon.Name != "" {
		return c.Coupon.Name
	}
	return c.Coupon.ID
}

// IsPercentage reports whether the coupon takes a percentage off.
func (c *Coupon) IsPercentage() bool { return c.Coupon.PercentOff != 0 }

// PercentOff returns the percentage that the coupon takes off, or 0.
func (c *Coupon) PercentOff() float64 { return c.Coupon.PercentOff }

// AmountOff returns the amount that the coupon takes off, formatted, or ""
// when the coupon takes a percentage off.
func (c *Coupon) AmountOff() string {
	if c.Coupon.AmountOff == 0 {
		return ""
	}
	return formatWith(c.e, c.Coupon.AmountOff, string(c.Coupon.Currency))
}

// RawAmountOff returns the amount that the coupon takes off in the smallest
// unit of its currency, or 0.
func (c *Coupon) RawAmountOff() int64 { return c.Coupon.AmountOff }

// IsForeverAmountOff reports whether the coupon takes an amount off every
// invoice for ever.
func (c *Coupon) IsForeverAmountOff() bool {
	return c.Coupon.AmountOff != 0 && c.Coupon.Duration == stripe.CouponDurationForever
}

// Duration returns how long the coupon applies: "once", "repeating" or
// "forever".
func (c *Coupon) Duration() string { return string(c.Coupon.Duration) }

// Discount is a coupon or promotion code applied to a subscription or an
// invoice. Read any other field through Discount. It is safe for concurrent
// reads.
type Discount struct {
	Discount *stripe.Discount

	e *engine
}

// Coupon returns the discount's coupon. It fetches the coupon when Stripe
// sent only its ID. It returns an error that wraps [ErrInvalidArgument]
// when the discount names no coupon.
func (d *Discount) Coupon(ctx context.Context) (*Coupon, error) {
	if d.Discount.Source == nil || d.Discount.Source.Coupon == nil || d.Discount.Source.Coupon.ID == "" {
		return nil, fmt.Errorf("%w: discount %s has no coupon", ErrInvalidArgument, d.Discount.ID)
	}
	return d.e.coupon(ctx, d.Discount.Source.Coupon)
}

// PromotionCode returns the promotion code that applied the discount, or nil
// when a coupon was applied directly. It fetches the promotion code when
// Stripe sent only its ID.
func (d *Discount) PromotionCode(ctx context.Context) (*PromotionCode, error) {
	pc := d.Discount.PromotionCode
	if pc == nil || pc.ID == "" {
		return nil, nil
	}
	if pc.Object != "" {
		return &PromotionCode{PromotionCode: pc, e: d.e}, nil
	}
	if d.e == nil {
		return nil, fmt.Errorf("%w: promotion code %s", ErrDetached, pc.ID)
	}
	segment, ok := pathSegment(pc.ID)
	if !ok {
		return nil, fmt.Errorf("%w: promotion code ID %q is not usable in a request path", ErrInvalidArgument, pc.ID)
	}
	var got stripe.PromotionCode
	if err := d.e.call(ctx, http.MethodGet, "/v1/promotion_codes/"+segment, nil, &got); err != nil {
		return nil, err
	}
	return &PromotionCode{PromotionCode: &got, e: d.e}, nil
}

// Start returns when the discount started applying.
func (d *Discount) Start() time.Time { return time.Unix(d.Discount.Start, 0).UTC() }

// End returns when the discount stops applying, or nil when it applies for
// ever.
func (d *Discount) End() *time.Time {
	if d.Discount.End == 0 {
		return nil
	}
	t := time.Unix(d.Discount.End, 0).UTC()
	return &t
}

// PromotionCode is a customer-facing code for a coupon. Read any other field,
// such as Code or Active, through PromotionCode. It is safe for concurrent
// reads.
type PromotionCode struct {
	PromotionCode *stripe.PromotionCode

	e *engine
}

// Coupon returns the coupon that the promotion code applies. It fetches the
// coupon when Stripe sent only its ID. It returns an error that wraps
// [ErrInvalidArgument] when the promotion code names no coupon.
func (p *PromotionCode) Coupon(ctx context.Context) (*Coupon, error) {
	promo := p.PromotionCode.Promotion
	if promo == nil || promo.Coupon == nil || promo.Coupon.ID == "" {
		return nil, fmt.Errorf("%w: promotion code %s has no coupon", ErrInvalidArgument, p.PromotionCode.ID)
	}
	return p.e.coupon(ctx, promo.Coupon)
}

// coupon returns c when Stripe sent it in full, and fetches it otherwise.
func (e *engine) coupon(ctx context.Context, c *stripe.Coupon) (*Coupon, error) {
	if c.Object != "" {
		return &Coupon{Coupon: c, e: e}, nil
	}
	if e == nil {
		return nil, fmt.Errorf("%w: coupon %s", ErrDetached, c.ID)
	}
	segment, ok := pathSegment(c.ID)
	if !ok {
		return nil, fmt.Errorf("%w: coupon ID %q is not usable in a request path", ErrInvalidArgument, c.ID)
	}
	var got stripe.Coupon
	if err := e.call(ctx, http.MethodGet, "/v1/coupons/"+segment, nil, &got); err != nil {
		return nil, err
	}
	return &Coupon{Coupon: &got, e: e}, nil
}

func (e *engine) wrapDiscounts(data []*stripe.Discount) []*Discount {
	out := make([]*Discount, len(data))
	for i, d := range data {
		out[i] = &Discount{Discount: d, e: e}
	}
	return out
}

// Discount returns the first discount on the subscription, or nil.
func (s *Subscription) Discount(ctx context.Context) (*Discount, error) {
	discounts, err := s.Discounts(ctx)
	if err != nil || len(discounts) == 0 {
		return nil, err
	}
	return discounts[0], nil
}

// Discounts returns the discounts on the subscription, with their
// promotion codes.
func (s *Subscription) Discounts(ctx context.Context) ([]*Discount, error) {
	got, err := s.AsStripeSubscription(ctx, "discounts.promotion_code")
	if err != nil {
		return nil, err
	}
	return s.e.wrapDiscounts(got.Discounts), nil
}

// ApplyCoupon replaces the subscription's discounts with the coupon of the
// given ID.
func (s *Subscription) ApplyCoupon(ctx context.Context, couponID string) error {
	_, err := s.UpdateStripeSubscription(ctx, Options{"discounts": []any{Options{"coupon": couponID}}})
	return err
}

// ApplyPromotionCode replaces the subscription's discounts with the
// promotion code of the given ID.
func (s *Subscription) ApplyPromotionCode(ctx context.Context, promotionCodeID string) error {
	_, err := s.UpdateStripeSubscription(ctx, Options{"discounts": []any{Options{"promotion_code": promotionCodeID}}})
	return err
}

// Discount returns the first discount on the model's primary subscription:
// the newest one of type [DefaultSubscription], or else the newest active
// one. It returns nil when the model has neither, or the subscription has no
// discount. Stripe no longer keeps discounts on customers.
func (cu *Customer[M]) Discount(ctx context.Context) (*Discount, error) {
	sub, err := cu.primarySubscription(ctx)
	if err != nil || sub == nil {
		return nil, err
	}
	return sub.Discount(ctx)
}

// Discounts returns the discounts on all the model's subscriptions. It
// fetches each subscription from Stripe.
func (cu *Customer[M]) Discounts(ctx context.Context) ([]*Discount, error) {
	subs, err := cu.Subscriptions(ctx)
	if err != nil {
		return nil, err
	}
	var out []*Discount
	for _, sub := range subs {
		discounts, err := sub.Discounts(ctx)
		if err != nil {
			return nil, err
		}
		out = append(out, discounts...)
	}
	return out, nil
}

// ApplyCoupon applies the coupon of the given ID to the model's active
// subscriptions of the given types. With no types, it applies the coupon to
// the primary subscription only, as [Customer.Discount] finds it. The coupon
// replaces the subscriptions' discounts. It returns an error that wraps
// [ErrInvalidCustomer] when the model has no Stripe ID.
func (cu *Customer[M]) ApplyCoupon(ctx context.Context, couponID string, types ...string) error {
	return cu.applyDiscount(ctx, Options{"coupon": couponID}, false, types)
}

// ApplyPromotionCode applies the promotion code of the given ID as
// [Customer.ApplyCoupon] applies a coupon.
func (cu *Customer[M]) ApplyPromotionCode(ctx context.Context, promotionCodeID string, types ...string) error {
	return cu.applyDiscount(ctx, Options{"promotion_code": promotionCodeID}, false, types)
}

// ApplyCouponToAllSubscriptions applies the coupon of the given ID to every
// active subscription of the model.
func (cu *Customer[M]) ApplyCouponToAllSubscriptions(ctx context.Context, couponID string) error {
	return cu.applyDiscount(ctx, Options{"coupon": couponID}, true, nil)
}

// ApplyPromotionCodeToAllSubscriptions applies the promotion code of the
// given ID to every active subscription of the model.
func (cu *Customer[M]) ApplyPromotionCodeToAllSubscriptions(ctx context.Context, promotionCodeID string) error {
	return cu.applyDiscount(ctx, Options{"promotion_code": promotionCodeID}, true, nil)
}

func (cu *Customer[M]) applyDiscount(ctx context.Context, discount Options, all bool, types []string) error {
	if _, err := cu.customerPath(); err != nil {
		return err
	}
	var targets []*Subscription
	if !all && len(types) == 0 {
		sub, err := cu.primarySubscription(ctx)
		if err != nil {
			return err
		}
		if sub != nil {
			targets = append(targets, sub)
		}
	} else {
		subs, err := cu.Subscriptions(ctx)
		if err != nil {
			return err
		}
		for _, sub := range subs {
			if sub.StripeStatus == string(stripe.SubscriptionStatusActive) && (all || slices.Contains(types, sub.Type)) {
				targets = append(targets, sub)
			}
		}
	}
	for _, sub := range targets {
		if _, err := sub.UpdateStripeSubscription(ctx, Options{"discounts": []any{discount}}); err != nil {
			return err
		}
	}
	return nil
}

// primarySubscription returns the newest subscription of the default type,
// or else the newest active one, or nil.
func (cu *Customer[M]) primarySubscription(ctx context.Context) (*Subscription, error) {
	sub, err := cu.Subscription(ctx, DefaultSubscription)
	if err != nil || sub != nil {
		return sub, err
	}
	subs, err := cu.Subscriptions(ctx)
	if err != nil {
		return nil, err
	}
	for _, s := range subs {
		if s.StripeStatus == string(stripe.SubscriptionStatusActive) {
			return s, nil
		}
	}
	return nil, nil
}

// FindPromotionCode returns the promotion code that customers enter as code,
// or nil when Stripe has none. Keys in opts go to Stripe's list request.
func (cu *Customer[M]) FindPromotionCode(ctx context.Context, code string, opts Options) (*PromotionCode, error) {
	params := mergeOptions(Options{"code": code, "limit": 1}, opts)
	var list stripe.PromotionCodeList
	if err := cu.c.call(ctx, http.MethodGet, "/v1/promotion_codes", params, &list); err != nil {
		return nil, err
	}
	if len(list.Data) == 0 {
		return nil, nil
	}
	return &PromotionCode{PromotionCode: list.Data[0], e: cu.c.engine}, nil
}

// FindActivePromotionCode is [Customer.FindPromotionCode] for a promotion
// code that customers can still use.
func (cu *Customer[M]) FindActivePromotionCode(ctx context.Context, code string, opts Options) (*PromotionCode, error) {
	return cu.FindPromotionCode(ctx, code, mergeOptions(opts, Options{"active": true}))
}

// HasDiscount reports whether a discount applies to the invoice.
func (i *Invoice) HasDiscount() bool { return len(i.Invoice.Discounts) > 0 }

// Discounts returns the discounts that apply to the invoice. It fetches the
// invoice again with its discounts expanded when Stripe sent only their IDs.
func (i *Invoice) Discounts(ctx context.Context) ([]*Discount, error) {
	if len(i.Invoice.Discounts) > 0 && i.Invoice.Discounts[0].Object == "" {
		if err := i.Refresh(ctx, "discounts"); err != nil {
			return nil, err
		}
	}
	return i.e().wrapDiscounts(i.Invoice.Discounts), nil
}

// DiscountFor returns the amount that d took off the invoice, formatted, or
// "" when d does not apply to the invoice.
func (i *Invoice) DiscountFor(d *Discount) string {
	amount, ok := i.RawDiscountFor(d)
	if !ok {
		return ""
	}
	return i.format(amount)
}

// RawDiscountFor returns the amount that d took off the invoice, and false
// when d does not apply to the invoice.
func (i *Invoice) RawDiscountFor(d *Discount) (int64, bool) {
	for _, a := range i.Invoice.TotalDiscountAmounts {
		if a.Discount != nil && a.Discount.ID == d.Discount.ID {
			return a.Amount, true
		}
	}
	return 0, false
}

// Discount returns [Invoice.RawDiscount] formatted.
func (i *Invoice) Discount() string { return i.format(i.RawDiscount()) }

// RawDiscount returns the total amount that discounts took off the invoice.
func (i *Invoice) RawDiscount() int64 {
	var sum int64
	for _, a := range i.Invoice.TotalDiscountAmounts {
		sum += a.Amount
	}
	return sum
}

// ApplyCoupon replaces the discounts of a draft invoice with the coupon of
// the given ID. Keys in opts go to Stripe and replace the request's own.
func (i *Invoice) ApplyCoupon(ctx context.Context, couponID string, opts Options) error {
	return i.update(ctx, mergeOptions(Options{"discounts": []any{Options{"coupon": couponID}}}, opts))
}

// ApplyDiscount replaces the discounts of a draft invoice with discount,
// for example Options{"promotion_code": "promo_123"}.
func (i *Invoice) ApplyDiscount(ctx context.Context, discount Options) error {
	return i.update(ctx, Options{"discounts": []any{discount}})
}

func (i *Invoice) update(ctx context.Context, opts Options) error {
	path, err := i.path()
	if err != nil {
		return err
	}
	var got stripe.Invoice
	if err := i.a.e.call(ctx, http.MethodPost, path, opts, &got); err != nil {
		return err
	}
	i.Invoice = &got
	return nil
}
