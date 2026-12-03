package cashier_test

import (
	"context"
	"errors"
	"testing"
	"time"

	cashier "github.com/rezaulhreza/cashier-stripe-go"
	"github.com/stripe/stripe-go/v87"
)

// These tests call the real Stripe API in test mode, like the customer tests
// in stripe_customer_test.go, and skip without STRIPE_SECRET.

// stripePrices creates a product with three monthly prices: basic ($10),
// other ($10) and premium ($20). It archives them when the test ends.
type stripePrices struct{ basic, other, premium string }

func newStripePrices(t *testing.T, c *cashier.Cashier[*stripeUser]) stripePrices {
	t.Helper()
	ctx := t.Context()
	product, err := c.Stripe().V1Products.Create(ctx, &stripe.ProductCreateParams{Name: stripe.String("Test product")})
	if err != nil {
		t.Fatalf("create product: %v", err)
	}
	price := func(nickname string, amount int64) string {
		p, err := c.Stripe().V1Prices.Create(ctx, &stripe.PriceCreateParams{
			Product: stripe.String(product.ID), Nickname: stripe.String(nickname), Currency: stripe.String("usd"),
			UnitAmount: stripe.Int64(amount), Recurring: &stripe.PriceCreateRecurringParams{Interval: stripe.String("month")},
		})
		if err != nil {
			t.Fatalf("create price %s: %v", nickname, err)
		}
		return p.ID
	}
	prices := stripePrices{basic: price("Basic", 1000), other: price("Other", 1000), premium: price("Premium", 2000)}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		for _, id := range []string{prices.basic, prices.other, prices.premium} {
			if _, err := c.Stripe().V1Prices.Update(ctx, id, &stripe.PriceUpdateParams{Active: stripe.Bool(false)}); err != nil {
				t.Errorf("archive price %s: %v", id, err)
			}
		}
		if _, err := c.Stripe().V1Products.Update(ctx, product.ID, &stripe.ProductUpdateParams{Active: stripe.Bool(false)}); err != nil {
			t.Errorf("archive product %s: %v", product.ID, err)
		}
	})
	return prices
}

func TestStripeSubscriptionLifecycle(t *testing.T) {
	ctx := t.Context()
	u := &stripeUser{Name: "Ada Lovelace", Email: "ada@example.com"}
	c := newStripeClient(t, u)
	prices := newStripePrices(t, c)
	cu := c.For(u)

	sub, err := cu.NewSubscription("main", prices.basic).Create(ctx, "pm_card_visa", nil, nil)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if ok, err := cu.Subscribed(ctx, "main", prices.basic); !ok || err != nil {
		t.Fatalf("Subscribed = %v, %v", ok, err)
	}
	if !sub.Active() || sub.OnTrial() || u.PMType == nil || *u.PMType != "visa" || *u.PMLastFour != "4242" {
		t.Fatalf("after create: active %v, trial %v, payment method %v", sub.Active(), sub.OnTrial(), u.PMType)
	}

	if err := sub.Swap(ctx, []string{prices.other}, nil); err != nil {
		t.Fatalf("Swap: %v", err)
	}
	got, err := sub.AsStripeSubscription(ctx)
	if err != nil || got.Items.Data[0].Price.ID != prices.other || len(got.Items.Data) != 1 {
		t.Fatalf("after swap: Stripe items %v, %v", got.Items.Data, err)
	}

	if err := sub.UpdateQuantity(ctx, 3); err != nil || *sub.Quantity != 3 || *sub.Items[0].Quantity != 3 {
		t.Fatalf("UpdateQuantity: %v, quantity %v", err, sub.Quantity)
	}
	if err := sub.DecrementQuantity(ctx, 1); err != nil || *sub.Quantity != 2 {
		t.Fatalf("DecrementQuantity: %v, quantity %v", err, sub.Quantity)
	}
	// Swapping to one price keeps the quantity.
	if err := sub.Swap(ctx, []string{prices.premium}, nil); err != nil || *sub.Quantity != 2 {
		t.Fatalf("Swap to premium: %v, quantity %v", err, sub.Quantity)
	}

	if err := sub.Cancel(ctx, cashier.Options{"cancellation_details": cashier.Options{"comment": "Testing"}}); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	if !sub.OnGracePeriod() || !sub.Valid() || sub.Ended() {
		t.Fatalf("after cancel: grace %v, valid %v, ended %v", sub.OnGracePeriod(), sub.Valid(), sub.Ended())
	}
	if err := sub.Resume(ctx); err != nil || sub.Canceled() {
		t.Fatalf("Resume: %v, canceled %v", err, sub.Canceled())
	}
	pending, err := sub.Pending(ctx)
	if err != nil || pending {
		t.Errorf("Pending = %v, %v", pending, err)
	}
	if err := sub.CancelNow(ctx, nil); err != nil || !sub.Ended() {
		t.Fatalf("CancelNow: %v, ended %v", err, sub.Ended())
	}
	if ok, _ := cu.Subscribed(ctx, "main"); ok {
		t.Error("still subscribed after CancelNow")
	}
}

func TestStripeSubscriptionTrials(t *testing.T) {
	ctx := t.Context()
	u := &stripeUser{Name: "Ada Lovelace", Email: "ada@example.com"}
	c := newStripeClient(t, u)
	prices := newStripePrices(t, c)
	cu := c.For(u)

	sub, err := cu.NewSubscription("", prices.basic).TrialDays(5).Create(ctx, "pm_card_visa", nil, nil)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if !sub.OnTrial() || sub.StripeStatus != "trialing" {
		t.Fatalf("status %s, on trial %v", sub.StripeStatus, sub.OnTrial())
	}
	if ok, _ := cu.OnTrial(ctx, ""); !ok {
		t.Error("OnTrial = false")
	}
	end, err := cu.TrialEndsAt(ctx, "")
	if err != nil || end == nil || end.Before(time.Now().Add(4*24*time.Hour)) {
		t.Errorf("TrialEndsAt = %v, %v", end, err)
	}

	later := time.Now().Add(10 * 24 * time.Hour)
	if err := sub.ExtendTrial(ctx, later); err != nil {
		t.Fatalf("ExtendTrial: %v", err)
	}
	got, err := sub.AsStripeSubscription(ctx)
	if err != nil || got.TrialEnd != later.Unix() {
		t.Errorf("Stripe trial end = %d, want %d (%v)", got.TrialEnd, later.Unix(), err)
	}

	// Cancelling on trial ends the subscription when the trial ends.
	if err := sub.Cancel(ctx, nil); err != nil || !sub.EndsAt.Equal(*sub.TrialEndsAt) {
		t.Fatalf("Cancel on trial: %v, ends %v, trial %v", err, sub.EndsAt, sub.TrialEndsAt)
	}
	if err := sub.Resume(ctx); err != nil || !sub.OnTrial() {
		t.Fatalf("Resume on trial: %v, on trial %v", err, sub.OnTrial())
	}
	if err := sub.EndTrial(ctx); err != nil || sub.OnTrial() {
		t.Fatalf("EndTrial: %v, on trial %v", err, sub.OnTrial())
	}
	if err := sub.SyncStripeStatus(ctx); err != nil || sub.StripeStatus != "active" {
		t.Errorf("status after the trial = %s, %v", sub.StripeStatus, err)
	}
}

func TestStripeSubscriptionWithMultiplePrices(t *testing.T) {
	ctx := t.Context()
	u := &stripeUser{Name: "Ada Lovelace", Email: "ada@example.com"}
	c := newStripeClient(t, u)
	prices := newStripePrices(t, c)
	cu := c.For(u)

	sub, err := cu.NewSubscription("", prices.basic).PriceWithQuantity(prices.premium, 2).Create(ctx, "pm_card_visa", nil, nil)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if !sub.HasMultiplePrices() || len(sub.Items) != 2 {
		t.Fatalf("multiple prices %v, %d items", sub.HasMultiplePrices(), len(sub.Items))
	}
	if err := sub.UpdateQuantity(ctx, 3); !errors.Is(err, cashier.ErrInvalidArgument) {
		t.Errorf("UpdateQuantity without a price: %v", err)
	}
	if err := sub.IncrementQuantityFor(ctx, prices.premium, 3); err != nil {
		t.Fatalf("IncrementQuantityFor: %v", err)
	}
	item, _ := sub.FindItem(prices.premium)
	if *item.Quantity != 5 {
		t.Errorf("premium quantity = %d, want 5", *item.Quantity)
	}
	if err := sub.AddPrice(ctx, prices.other, 1, nil); err != nil || len(sub.Items) != 3 {
		t.Fatalf("AddPrice: %v, %d items", err, len(sub.Items))
	}
	if err := sub.RemovePrice(ctx, prices.basic); err != nil {
		t.Fatalf("RemovePrice: %v", err)
	}
	if err := sub.RemovePrice(ctx, prices.other); err != nil {
		t.Fatalf("RemovePrice: %v", err)
	}
	if !sub.HasSinglePrice() || *sub.StripePrice != prices.premium || *sub.Quantity != 5 {
		t.Fatalf("after removing to one price: single %v, price %v, quantity %v", sub.HasSinglePrice(), sub.StripePrice, sub.Quantity)
	}
	if err := sub.RemovePrice(ctx, prices.premium); !errors.Is(err, cashier.ErrSubscriptionUpdate) {
		t.Errorf("removing the last price: %v", err)
	}
}

func TestStripeSubscriptionIncompletePayments(t *testing.T) {
	tests := []struct {
		name          string
		paymentMethod string
		check         func(*cashier.Payment) bool
	}{
		{"declined card", "pm_card_chargeCustomerFail", (*cashier.Payment).RequiresPaymentMethod},
		{"3D Secure", "pm_card_threeDSecure2Required", (*cashier.Payment).RequiresAction},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := t.Context()
			u := &stripeUser{Name: "Ada Lovelace", Email: "ada@example.com"}
			c := newStripeClient(t, u)
			prices := newStripePrices(t, c)
			cu := c.For(u)

			sub, err := cu.NewSubscription("", prices.basic).Create(ctx, tt.paymentMethod, nil, nil)
			var ipe *cashier.IncompletePaymentError
			if !errors.As(err, &ipe) {
				t.Fatalf("Create error = %v, want an IncompletePaymentError", err)
			}
			if !tt.check(ipe.Payment) || ipe.Payment.Amount() != "$10.00" {
				t.Errorf("payment status %s, amount %s", ipe.Payment.PaymentIntent.Status, ipe.Payment.Amount())
			}
			if sub == nil || !sub.Incomplete() || !sub.HasIncompletePayment() {
				t.Fatalf("subscription = %v; want the stored incomplete subscription", sub)
			}
			if ok, _ := cu.Subscribed(ctx, ""); ok {
				t.Error("Subscribed = true for an incomplete subscription")
			}
			if ok, _ := cu.HasIncompletePayment(ctx, ""); !ok {
				t.Error("HasIncompletePayment = false")
			}
			if err := sub.Swap(ctx, []string{prices.premium}, nil); !errors.Is(err, cashier.ErrSubscriptionUpdate) {
				t.Errorf("Swap while incomplete: %v", err)
			}
		})
	}
}
