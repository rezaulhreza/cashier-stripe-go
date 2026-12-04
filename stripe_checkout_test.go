package cashier_test

import (
	"context"
	"testing"
	"time"

	cashier "github.com/rezaulhreza/cashier-stripe-go"
	"github.com/stripe/stripe-go/v87"
)

// These tests call the real Stripe API in test mode and skip without
// STRIPE_SECRET.

// newStripeOneTimePrice creates a price with a new product and archives the
// product when the test ends. A nil recurring makes a one-time price.
func newStripeOneTimePrice(t *testing.T, c *cashier.Cashier[*stripeUser], name string, amount int64, recurring *stripe.PriceCreateRecurringParams) string {
	t.Helper()
	price, err := c.Stripe().V1Prices.Create(t.Context(), &stripe.PriceCreateParams{
		Currency: stripe.String("usd"), UnitAmount: stripe.Int64(amount), Recurring: recurring,
		ProductData: &stripe.PriceCreateProductDataParams{Name: stripe.String(name)},
	})
	if err != nil {
		t.Fatalf("create price: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		// The price is the product's default price, so the product is
		// archived instead.
		if _, err := c.Stripe().V1Products.Update(ctx, price.Product.ID, &stripe.ProductUpdateParams{Active: stripe.Bool(false)}); err != nil {
			t.Errorf("archive product %s: %v", price.Product.ID, err)
		}
	})
	return price.ID
}

func stripeCheckoutURLs() cashier.Options {
	return cashier.Options{"success_url": "https://example.com/done", "cancel_url": "https://example.com/cart"}
}

func TestStripeProductCheckout(t *testing.T) {
	ctx := t.Context()
	u := &stripeUser{Name: "Ada Lovelace", Email: "ada@example.com"}
	c := newStripeClient(t, u)
	shirt := newStripeOneTimePrice(t, c, "T-shirt", 1500, nil)
	car := newStripeOneTimePrice(t, c, "Car", 30000, nil)

	checkout, err := c.For(u).Checkout(ctx, []cashier.Options{{"price": shirt, "quantity": 5}, {"price": car}}, stripeCheckoutURLs(), nil)
	if err != nil || checkout.URL() == "" || checkout.Session.AmountTotal != 37500 {
		t.Fatalf("Checkout = %+v, %v", checkout, err)
	}

	forever := newStripeCoupon(t, c, &stripe.CouponCreateParams{Duration: stripe.String("forever"), AmountOff: stripe.Int64(500), Currency: stripe.String("usd")})
	checkout, err = c.For(u).WithCoupon(forever).Checkout(ctx, []cashier.Options{{"price": shirt}}, stripeCheckoutURLs(), nil)
	if err != nil || checkout.URL() == "" || checkout.Session.AmountTotal != 1000 {
		t.Fatalf("Checkout with a coupon = %+v, %v", checkout, err)
	}
}

func TestStripeOneOffChargeCheckout(t *testing.T) {
	u := &stripeUser{Name: "Ada Lovelace", Email: "ada@example.com"}
	c := newStripeClient(t, u)
	checkout, err := c.For(u).CheckoutCharge(t.Context(), 1200, "T-shirt", 1, stripeCheckoutURLs(), nil, nil)
	if err != nil || checkout.URL() == "" || checkout.Session.AmountTotal != 1200 {
		t.Fatalf("CheckoutCharge = %+v, %v", checkout, err)
	}
}

func TestStripeSubscriptionCheckout(t *testing.T) {
	ctx := t.Context()
	u := &stripeUser{Name: "Ada Lovelace", Email: "ada@example.com"}
	c := newStripeClient(t, u)
	price := newStripeOneTimePrice(t, c, "Hosting", 1500, &stripe.PriceCreateRecurringParams{Interval: stripe.String("year")})
	rate, err := c.Stripe().V1TaxRates.Create(ctx, &stripe.TaxRateCreateParams{
		DisplayName: stripe.String("VAT"), Description: stripe.String("VAT Belgium"), Jurisdiction: stripe.String("BE"),
		Percentage: stripe.Float64(21), Inclusive: stripe.Bool(false),
	})
	if err != nil {
		t.Fatalf("create tax rate: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if _, err := c.Stripe().V1TaxRates.Update(ctx, rate.ID, &stripe.TaxRateUpdateParams{Active: stripe.Bool(false)}); err != nil {
			t.Errorf("archive tax rate %s: %v", rate.ID, err)
		}
	})
	u.TaxRateIDs = []string{rate.ID}

	checkout, err := c.For(u).NewSubscription("default", price).AllowPromotionCodes().Checkout(ctx, stripeCheckoutURLs(), nil)
	if err != nil {
		t.Fatalf("Checkout: %v", err)
	}
	if !checkout.Session.AllowPromotionCodes || checkout.Session.AmountTotal != 1815 {
		t.Fatalf("session: allow promotion codes %v, total %d", checkout.Session.AllowPromotionCodes, checkout.Session.AmountTotal)
	}

	coupon := newStripeCoupon(t, c, &stripe.CouponCreateParams{
		Duration: stripe.String("repeating"), DurationInMonths: stripe.Int64(3), AmountOff: stripe.Int64(500), Currency: stripe.String("usd"),
	})
	checkout, err = c.For(u).NewSubscription("default", price).WithCoupon(coupon).TrialDays(1).Checkout(ctx, stripeCheckoutURLs(), nil)
	if err != nil {
		t.Fatalf("Checkout with a coupon: %v", err)
	}
	if checkout.Session.AllowPromotionCodes || checkout.Session.AmountTotal != 0 {
		t.Fatalf("trial session: allow promotion codes %v, total %d", checkout.Session.AllowPromotionCodes, checkout.Session.AmountTotal)
	}
	checkout, err = c.For(u).NewSubscription("default", price).WithCoupon(coupon).Checkout(ctx, stripeCheckoutURLs(), nil)
	if err != nil || checkout.Session.AmountTotal != 1210 {
		t.Fatalf("Checkout with a coupon = %+v, %v", checkout, err)
	}
}

func TestStripeGuestCheckout(t *testing.T) {
	u := &stripeUser{Name: "Ada Lovelace", Email: "ada@example.com"}
	c := newStripeClient(t, u)
	shirt := newStripeOneTimePrice(t, c, "T-shirt", 1500, nil)
	checkout, err := c.GuestCheckout().Create(t.Context(), []cashier.Options{{"price": shirt}}, stripeCheckoutURLs())
	if err != nil || checkout.URL() == "" {
		t.Fatalf("Create = %+v, %v", checkout, err)
	}
}

func TestStripeEmbeddedCheckout(t *testing.T) {
	ctx := t.Context()
	u := &stripeUser{Name: "Ada Lovelace", Email: "ada@example.com"}
	c := newStripeClient(t, u)
	shirt := newStripeOneTimePrice(t, c, "T-shirt", 1500, nil)
	items := []cashier.Options{{"price": shirt, "quantity": 5}}
	cu := c.For(u)

	checkout, err := cu.Checkout(ctx, items, cashier.Options{"ui_mode": "embedded", "return_url": "https://example.com/done"}, nil)
	if err != nil || checkout.Session.ClientSecret == "" {
		t.Fatalf("embedded Checkout = %+v, %v", checkout, err)
	}
	checkout, err = cu.Checkout(ctx, items, cashier.Options{"ui_mode": "embedded", "redirect_on_completion": "never"}, nil)
	if err != nil || checkout.Session.RedirectOnCompletion != "never" {
		t.Fatalf("Checkout without a redirect = %+v, %v", checkout, err)
	}
	checkout, err = cu.Checkout(ctx, items, cashier.Options{"ui_mode": "custom", "return_url": "https://example.com/done"}, nil)
	if err != nil || checkout.Session.ClientSecret == "" {
		t.Fatalf("custom Checkout = %+v, %v", checkout, err)
	}
}

func TestStripeCheckoutCollectsTaxIDs(t *testing.T) {
	ctx := t.Context()
	u := &stripeUser{Name: "Ada Lovelace", Email: "ada@example.com"}
	c := newStripeClient(t, u)
	price := newStripeOneTimePrice(t, c, "Test product", 1000, nil)
	cu := c.For(u).CollectTaxIDs()

	checkout, err := cu.Checkout(ctx, []cashier.Options{{"price": price}}, stripeCheckoutURLs(), nil)
	if err != nil {
		t.Fatalf("Checkout: %v", err)
	}
	if checkout.Session.TaxIDCollection == nil || !checkout.Session.TaxIDCollection.Enabled || checkout.Session.BillingAddressCollection != "required" {
		t.Fatalf("session: tax ID collection %+v, address %q", checkout.Session.TaxIDCollection, checkout.Session.BillingAddressCollection)
	}
	opts := stripeCheckoutURLs()
	opts["billing_address_collection"] = "auto"
	checkout, err = cu.Checkout(ctx, []cashier.Options{{"price": price}}, opts, nil)
	if err != nil || checkout.Session.BillingAddressCollection != "auto" {
		t.Fatalf("Checkout with an override = %+v, %v", checkout, err)
	}
}
