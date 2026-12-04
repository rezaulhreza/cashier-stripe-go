package cashier_test

import (
	"errors"
	"testing"

	cashier "github.com/rezaulhreza/cashier-stripe-go"
	"github.com/rezaulhreza/cashier-stripe-go/cashiertest"
	"github.com/stripe/stripe-go/v87"
)

// discountSetup returns a fake client and a paying user, with a $10 monthly
// price, a $5 coupon for three months, a 20% coupon once and an active
// promotion code SPRING for the 20% coupon.
func discountSetup(t *testing.T) (*cashier.Cashier[*user], *cashiertest.FakeStripe, *user) {
	t.Helper()
	c, fake, u := payingCustomer(t, "pm_card_visa")
	fake.AddPrice("price_monthly", "prod_app", 1000)
	fake.AddAmountCoupon("coupon_five", 500, "usd", "repeating")
	fake.AddPercentCoupon("coupon_twenty", 20, "once")
	fake.AddPromotionCode("promo_spring", "SPRING", "coupon_twenty", true)
	return c, fake, u
}

func couponID(t *testing.T, d *cashier.Discount) string {
	t.Helper()
	if d == nil {
		t.Fatal("no discount")
	}
	c, err := d.Coupon(t.Context())
	if err != nil {
		t.Fatalf("Coupon: %v", err)
	}
	return c.Coupon.ID
}

func TestApplyingDiscountsToTheCustomer(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	c, _, u := discountSetup(t)
	cu := c.For(u)
	if _, err := cu.NewSubscription("main", "price_monthly").Create(ctx, "", nil, nil); err != nil {
		t.Fatal(err)
	}

	if err := cu.ApplyCoupon(ctx, "coupon_five"); err != nil {
		t.Fatalf("ApplyCoupon: %v", err)
	}
	d, err := cu.Discount(ctx)
	if err != nil || couponID(t, d) != "coupon_five" {
		t.Fatalf("Discount = %+v, %v", d, err)
	}
	if d.End() == nil || !d.End().After(d.Start()) {
		t.Fatalf("repeating discount ends %v", d.End())
	}

	if err := cu.ApplyPromotionCode(ctx, "promo_spring"); err != nil {
		t.Fatalf("ApplyPromotionCode: %v", err)
	}
	d, err = cu.Discount(ctx)
	if err != nil || couponID(t, d) != "coupon_twenty" {
		t.Fatalf("Discount = %+v, %v", d, err)
	}
	pc, err := d.PromotionCode(ctx)
	if err != nil || pc.PromotionCode.ID != "promo_spring" || pc.PromotionCode.Code != "SPRING" {
		t.Fatalf("PromotionCode = %+v, %v", pc, err)
	}
	coupon, err := pc.Coupon(ctx)
	if err != nil || coupon.Coupon.ID != "coupon_twenty" || !coupon.IsPercentage() || coupon.PercentOff() != 20 {
		t.Fatalf("promotion code coupon = %+v, %v", coupon, err)
	}
	all, err := cu.Discounts(ctx)
	if err != nil || len(all) != 1 {
		t.Fatalf("Discounts = %v, %v", all, err)
	}
}

func TestApplyingDiscountsToSubscriptionTypes(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	c, _, u := discountSetup(t)
	cu := c.For(u)
	main, err := cu.NewSubscription("main", "price_monthly").Create(ctx, "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	premium, err := cu.NewSubscription("premium", "price_monthly").Create(ctx, "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}

	if err := cu.ApplyCoupon(ctx, "coupon_five", "premium"); err != nil {
		t.Fatalf("ApplyCoupon: %v", err)
	}
	if d, err := main.Discount(ctx); d != nil || err != nil {
		t.Fatalf("main discount = %+v, %v", d, err)
	}
	if d, _ := premium.Discount(ctx); couponID(t, d) != "coupon_five" {
		t.Fatal("premium has no coupon")
	}

	if err := cu.ApplyPromotionCode(ctx, "promo_spring", "main", "premium"); err != nil {
		t.Fatalf("ApplyPromotionCode: %v", err)
	}
	for _, sub := range []*cashier.Subscription{main, premium} {
		if d, _ := sub.Discount(ctx); couponID(t, d) != "coupon_twenty" {
			t.Fatalf("%s has no promotion code", sub.Type)
		}
	}

	if err := cu.ApplyCouponToAllSubscriptions(ctx, "coupon_five"); err != nil {
		t.Fatalf("ApplyCouponToAllSubscriptions: %v", err)
	}
	for _, sub := range []*cashier.Subscription{main, premium} {
		if d, _ := sub.Discount(ctx); couponID(t, d) != "coupon_five" {
			t.Fatalf("%s has no coupon", sub.Type)
		}
	}
	if err := cu.ApplyPromotionCodeToAllSubscriptions(ctx, "promo_spring"); err != nil {
		t.Fatalf("ApplyPromotionCodeToAllSubscriptions: %v", err)
	}
	if d, _ := main.Discount(ctx); couponID(t, d) != "coupon_twenty" {
		t.Fatal("main has no promotion code")
	}
}

func TestApplyingDiscountsDirectlyToSubscriptions(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	c, fake, u := discountSetup(t)
	fake.AddAmountCoupon("coupon_forever", 500, "usd", "forever")
	sub, err := c.For(u).NewSubscription("main", "price_monthly").WithCoupon("coupon_forever").Create(ctx, "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	d, err := sub.Discount(ctx)
	if couponID(t, d) != "coupon_forever" || err != nil || d.End() != nil {
		t.Fatalf("Discount = %+v, %v", d, err)
	}

	if err := sub.ApplyCoupon(ctx, "coupon_five"); err != nil {
		t.Fatalf("ApplyCoupon: %v", err)
	}
	if d, _ := sub.Discount(ctx); couponID(t, d) != "coupon_five" {
		t.Fatal("coupon not applied")
	}
	if err := sub.ApplyPromotionCode(ctx, "promo_spring"); err != nil {
		t.Fatalf("ApplyPromotionCode: %v", err)
	}
	d, _ = sub.Discount(ctx)
	if pc, err := d.PromotionCode(ctx); err != nil || pc.PromotionCode.Code != "SPRING" {
		t.Fatalf("PromotionCode = %+v, %v", pc, err)
	}
	if err := sub.ApplyCoupon(ctx, "coupon_missing"); err == nil {
		t.Fatal("ApplyCoupon with an unknown coupon succeeded")
	}
}

func TestApplyingDiscountsNeedsACustomer(t *testing.T) {
	t.Parallel()
	c, _ := cashiertest.New[*user](t, storeWithKey1())
	if err := c.For(&user{ID: 1}).ApplyCoupon(t.Context(), "coupon_five"); !errors.Is(err, cashier.ErrInvalidCustomer) {
		t.Fatalf("ApplyCoupon = %v, want ErrInvalidCustomer", err)
	}
	if d, err := c.For(&user{ID: 1}).Discount(t.Context()); d != nil || err != nil {
		t.Fatalf("Discount without subscriptions = %v, %v", d, err)
	}
}

func TestFindPromotionCode(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	c, fake, u := discountSetup(t)
	cu := c.For(u)
	fake.AddPromotionCode("promo_newyear", "NEWYEAR", "coupon_five", false)

	pc, err := cu.FindPromotionCode(ctx, "SPRING", nil)
	if err != nil || pc == nil || pc.PromotionCode.Code != "SPRING" {
		t.Fatalf("FindPromotionCode = %+v, %v", pc, err)
	}
	if pc, err := cu.FindActivePromotionCode(ctx, "SPRING", nil); pc == nil || err != nil {
		t.Fatalf("FindActivePromotionCode(SPRING) = %v, %v", pc, err)
	}
	if pc, err := cu.FindPromotionCode(ctx, "NEWYEAR", nil); pc == nil || err != nil || pc.PromotionCode.Active {
		t.Fatalf("FindPromotionCode(NEWYEAR) = %+v, %v", pc, err)
	}
	if pc, err := cu.FindActivePromotionCode(ctx, "NEWYEAR", nil); pc != nil || err != nil {
		t.Fatalf("FindActivePromotionCode(NEWYEAR) = %+v, %v", pc, err)
	}
}

func TestCouponFormatting(t *testing.T) {
	t.Parallel()
	amount := &cashier.Coupon{Coupon: &stripe.Coupon{ID: "coupon_1", AmountOff: 500, Currency: "eur", Duration: stripe.CouponDurationForever}}
	if amount.AmountOff() != "€5.00" || amount.RawAmountOff() != 500 || amount.IsPercentage() || !amount.IsForeverAmountOff() {
		t.Errorf("amount coupon: %s %d %v %v", amount.AmountOff(), amount.RawAmountOff(), amount.IsPercentage(), amount.IsForeverAmountOff())
	}
	if amount.Name() != "coupon_1" || amount.Duration() != "forever" {
		t.Errorf("name %q, duration %q", amount.Name(), amount.Duration())
	}
	percent := &cashier.Coupon{Coupon: &stripe.Coupon{ID: "coupon_2", Name: "Spring sale", PercentOff: 12.5, Duration: stripe.CouponDurationOnce}}
	if percent.AmountOff() != "" || !percent.IsPercentage() || percent.PercentOff() != 12.5 || percent.IsForeverAmountOff() || percent.Name() != "Spring sale" {
		t.Errorf("percent coupon: %q %v %v", percent.AmountOff(), percent.IsPercentage(), percent.PercentOff())
	}
}

func TestInvoiceDiscounts(t *testing.T) {
	t.Parallel()
	first := &stripe.Discount{ID: "di_foo", Object: "discount"}
	second := &stripe.Discount{ID: "di_bar", Object: "discount"}
	inv := unitInvoice(t, &stripe.Invoice{
		Discounts: []*stripe.Discount{first, second},
		TotalDiscountAmounts: []*stripe.InvoiceTotalDiscountAmount{
			{Amount: 50, Discount: &stripe.Discount{ID: "di_foo"}},
			{Amount: 100, Discount: &stripe.Discount{ID: "di_bar"}},
		},
	})
	if !inv.HasDiscount() || inv.RawDiscount() != 150 || inv.Discount() != "$1.50" {
		t.Fatalf("discount = %v %d %s", inv.HasDiscount(), inv.RawDiscount(), inv.Discount())
	}
	discounts, err := inv.Discounts(t.Context())
	if err != nil || len(discounts) != 2 {
		t.Fatalf("Discounts = %v, %v", discounts, err)
	}
	if amount, ok := inv.RawDiscountFor(discounts[0]); amount != 50 || !ok || inv.DiscountFor(discounts[0]) != "$0.50" {
		t.Fatalf("RawDiscountFor = %d, %v", amount, ok)
	}
	other := &cashier.Discount{Discount: &stripe.Discount{ID: "di_baz"}}
	if _, ok := inv.RawDiscountFor(other); ok || inv.DiscountFor(other) != "" {
		t.Fatal("a discount that does not apply has an amount")
	}
}

func TestInvoiceApplyCoupon(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	c, _, u := discountSetup(t)
	cu := c.For(u)
	if _, err := cu.Tab(ctx, "Consulting", 2000, nil); err != nil {
		t.Fatal(err)
	}
	inv, err := cu.CreateInvoice(ctx, cashier.Options{"pending_invoice_items_behavior": "include"})
	if err != nil {
		t.Fatal(err)
	}
	if err := inv.ApplyCoupon(ctx, "coupon_five", nil); err != nil {
		t.Fatalf("ApplyCoupon: %v", err)
	}
	if !inv.HasDiscount() || inv.RawDiscount() != 500 || inv.RawTotal() != 1500 {
		t.Fatalf("after coupon: discount %d, total %d", inv.RawDiscount(), inv.RawTotal())
	}
	discounts, err := inv.Discounts(ctx)
	if err != nil || len(discounts) != 1 || couponID(t, discounts[0]) != "coupon_five" || inv.DiscountFor(discounts[0]) != "$5.00" {
		t.Fatalf("Discounts = %v, %v", discounts, err)
	}
	if err := inv.ApplyDiscount(ctx, cashier.Options{"promotion_code": "promo_spring"}); err != nil {
		t.Fatalf("ApplyDiscount: %v", err)
	}
	if inv.RawDiscount() != 400 || inv.RawTotal() != 1600 {
		t.Fatalf("after promotion code: discount %d, total %d", inv.RawDiscount(), inv.RawTotal())
	}
}
