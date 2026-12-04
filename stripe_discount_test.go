package cashier_test

import (
	"context"
	"crypto/rand"
	"testing"
	"time"

	cashier "github.com/rezaulhreza/cashier-stripe-go"
	"github.com/stripe/stripe-go/v87"
)

// These tests call the real Stripe API in test mode and skip without
// STRIPE_SECRET.

// stripeCoupons holds a $5 coupon for three months, a 20% coupon once and an
// active promotion code for the 20% coupon.
type stripeCoupons struct {
	amount, percent string
	promoID, code   string
}

func newStripeCoupon(t *testing.T, c *cashier.Cashier[*stripeUser], params *stripe.CouponCreateParams) string {
	t.Helper()
	coupon, err := c.Stripe().V1Coupons.Create(t.Context(), params)
	if err != nil {
		t.Fatalf("create coupon: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if _, err := c.Stripe().V1Coupons.Delete(ctx, coupon.ID, nil); err != nil {
			t.Errorf("delete coupon %s: %v", coupon.ID, err)
		}
	})
	return coupon.ID
}

func newStripePromotionCode(t *testing.T, c *cashier.Cashier[*stripeUser], couponID string, active bool) (id, code string) {
	t.Helper()
	code = "TEST" + rand.Text()[:12]
	pc, err := c.Stripe().V1PromotionCodes.Create(t.Context(), &stripe.PromotionCodeCreateParams{
		Code: stripe.String(code), Active: stripe.Bool(active),
		Promotion: &stripe.PromotionCodeCreatePromotionParams{Type: stripe.String("coupon"), Coupon: stripe.String(couponID)},
	})
	if err != nil {
		t.Fatalf("create promotion code: %v", err)
	}
	return pc.ID, code
}

func newStripeCoupons(t *testing.T, c *cashier.Cashier[*stripeUser]) stripeCoupons {
	t.Helper()
	out := stripeCoupons{
		amount: newStripeCoupon(t, c, &stripe.CouponCreateParams{
			Duration: stripe.String("repeating"), DurationInMonths: stripe.Int64(3),
			AmountOff: stripe.Int64(500), Currency: stripe.String("usd"),
		}),
		percent: newStripeCoupon(t, c, &stripe.CouponCreateParams{Duration: stripe.String("once"), PercentOff: stripe.Float64(20)}),
	}
	out.promoID, out.code = newStripePromotionCode(t, c, out.percent, true)
	return out
}

func stripeCouponID(t *testing.T, d *cashier.Discount) string {
	t.Helper()
	if d == nil {
		t.Fatal("no discount")
	}
	coupon, err := d.Coupon(t.Context())
	if err != nil {
		t.Fatalf("Coupon: %v", err)
	}
	return coupon.Coupon.ID
}

func TestStripeApplyingDiscountsToTheCustomer(t *testing.T) {
	ctx := t.Context()
	u := &stripeUser{Name: "Ada Lovelace", Email: "ada@example.com"}
	c := newStripeClient(t, u)
	prices := newStripePrices(t, c)
	coupons := newStripeCoupons(t, c)
	cu := c.For(u)
	if _, err := cu.NewSubscription("main", prices.basic).Create(ctx, "pm_card_visa", nil, nil); err != nil {
		t.Fatal(err)
	}

	if err := cu.ApplyCoupon(ctx, coupons.amount); err != nil {
		t.Fatalf("ApplyCoupon: %v", err)
	}
	if d, err := cu.Discount(ctx); err != nil || stripeCouponID(t, d) != coupons.amount {
		t.Fatalf("Discount after ApplyCoupon: %v", err)
	}
	if err := cu.ApplyPromotionCode(ctx, coupons.promoID); err != nil {
		t.Fatalf("ApplyPromotionCode: %v", err)
	}
	d, err := cu.Discount(ctx)
	if err != nil || stripeCouponID(t, d) != coupons.percent {
		t.Fatalf("Discount after ApplyPromotionCode: %v", err)
	}
	pc, err := d.PromotionCode(ctx)
	if err != nil || pc == nil || pc.PromotionCode.ID != coupons.promoID || pc.PromotionCode.Code != coupons.code {
		t.Fatalf("PromotionCode = %+v, %v", pc, err)
	}
	if coupon, err := pc.Coupon(ctx); err != nil || coupon.Coupon.ID != coupons.percent {
		t.Fatalf("promotion code coupon = %+v, %v", coupon, err)
	}
}

func TestStripeApplyingDiscountsToSubscriptionTypes(t *testing.T) {
	ctx := t.Context()
	u := &stripeUser{Name: "Ada Lovelace", Email: "ada@example.com"}
	c := newStripeClient(t, u)
	prices := newStripePrices(t, c)
	coupons := newStripeCoupons(t, c)
	cu := c.For(u)
	main, err := cu.NewSubscription("main", prices.basic).Create(ctx, "pm_card_visa", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	premium, err := cu.NewSubscription("premium", prices.basic).Create(ctx, "pm_card_visa", nil, nil)
	if err != nil {
		t.Fatal(err)
	}

	if err := cu.ApplyCoupon(ctx, coupons.amount, "premium"); err != nil {
		t.Fatalf("ApplyCoupon: %v", err)
	}
	if d, err := main.Discount(ctx); d != nil || err != nil {
		t.Fatalf("main discount = %+v, %v", d, err)
	}
	if d, _ := premium.Discount(ctx); stripeCouponID(t, d) != coupons.amount {
		t.Fatal("premium has no coupon")
	}
	if err := cu.ApplyPromotionCodeToAllSubscriptions(ctx, coupons.promoID); err != nil {
		t.Fatalf("ApplyPromotionCodeToAllSubscriptions: %v", err)
	}
	for _, sub := range []*cashier.Subscription{main, premium} {
		if d, _ := sub.Discount(ctx); stripeCouponID(t, d) != coupons.percent {
			t.Fatalf("%s has no promotion code", sub.Type)
		}
	}
}

func TestStripeForeverAmountOffCoupon(t *testing.T) {
	ctx := t.Context()
	u := &stripeUser{Name: "Ada Lovelace", Email: "ada@example.com"}
	c := newStripeClient(t, u)
	prices := newStripePrices(t, c)
	coupons := newStripeCoupons(t, c)
	forever := newStripeCoupon(t, c, &stripe.CouponCreateParams{
		Duration: stripe.String("forever"), AmountOff: stripe.Int64(500), Currency: stripe.String("usd"),
	})
	sub, err := c.For(u).NewSubscription("main", prices.basic).WithCoupon(forever).Create(ctx, "pm_card_visa", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if d, _ := sub.Discount(ctx); stripeCouponID(t, d) != forever {
		t.Fatal("forever coupon not applied")
	}
	if err := sub.ApplyCoupon(ctx, coupons.amount); err != nil {
		t.Fatal(err)
	}
	if err := sub.ApplyCoupon(ctx, forever); err != nil {
		t.Fatal(err)
	}
	d, _ := sub.Discount(ctx)
	coupon, err := d.Coupon(ctx)
	if err != nil || coupon.Coupon.ID != forever || !coupon.IsForeverAmountOff() || coupon.AmountOff() != "$5.00" {
		t.Fatalf("coupon = %+v, %v", coupon, err)
	}
}

func TestStripeFindPromotionCode(t *testing.T) {
	ctx := t.Context()
	u := &stripeUser{Name: "Ada Lovelace", Email: "ada@example.com"}
	c := newStripeClient(t, u)
	coupons := newStripeCoupons(t, c)
	cu := c.For(u)

	pc, err := cu.FindPromotionCode(ctx, coupons.code, nil)
	if err != nil || pc == nil || pc.PromotionCode.Code != coupons.code {
		t.Fatalf("FindPromotionCode = %+v, %v", pc, err)
	}
	if pc, err := cu.FindActivePromotionCode(ctx, coupons.code, nil); pc == nil || err != nil {
		t.Fatalf("FindActivePromotionCode = %v, %v", pc, err)
	}
	_, inactive := newStripePromotionCode(t, c, coupons.amount, false)
	if pc, err := cu.FindActivePromotionCode(ctx, inactive, nil); pc != nil || err != nil {
		t.Fatalf("FindActivePromotionCode(inactive) = %+v, %v", pc, err)
	}
}
