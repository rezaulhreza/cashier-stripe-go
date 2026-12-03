package cashiertest_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/stripe/stripe-go/v87"
)

func TestFakeSubscriptionLifecycle(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	c, fake, u := fakeSetup(t)
	fake.AddPrice("price_basic", "prod_app", 1000)
	fake.AddPrice("price_pro", "prod_app", 2000)
	fake.AddMeteredPrice("price_calls", "prod_api", "mtr_calls", "api_calls")

	sub, err := c.For(u).NewSubscription("", "price_basic").Create(ctx, "pm_card_visa", nil, nil)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if sub.StripeStatus != "active" || u.PMType == nil || *u.PMType != "visa" || *u.PMLastFour != "4242" {
		t.Fatalf("after create: status %s, payment method %v", sub.StripeStatus, u.PMType)
	}
	if ok, err := c.For(u).Subscribed(ctx, "", "price_basic"); !ok || err != nil {
		t.Fatalf("Subscribed = %v, %v", ok, err)
	}
	customer, _ := fake.Customer(*u.StripeID)
	if customer.InvoiceSettings == nil || customer.InvoiceSettings.DefaultPaymentMethod.ID != "pm_card_visa" {
		t.Errorf("default payment method not set on the fake customer")
	}

	if err := sub.IncrementQuantity(ctx, 2); err != nil || *sub.Quantity != 3 {
		t.Fatalf("IncrementQuantity: %v, quantity %v", err, sub.Quantity)
	}
	if err := sub.Swap(ctx, []string{"price_pro"}, nil); err != nil {
		t.Fatalf("Swap: %v", err)
	}
	if !sub.HasPrice("price_pro") || *sub.Quantity != 3 {
		t.Fatalf("after swap: price %v, quantity %v", *sub.StripePrice, *sub.Quantity)
	}
	if err := sub.AddMeteredPrice(ctx, "price_calls", nil); err != nil {
		t.Fatalf("AddMeteredPrice: %v", err)
	}
	item, err := sub.FindItem("price_calls")
	if err != nil || item.MeterEventName == nil || *item.MeterEventName != "api_calls" || item.Quantity != nil {
		t.Fatalf("metered item = %+v, %v", item, err)
	}
	if err := sub.RemovePrice(ctx, "price_calls"); err != nil || !sub.HasSinglePrice() {
		t.Fatalf("RemovePrice: %v, single price %v", err, sub.HasSinglePrice())
	}

	if err := sub.Cancel(ctx, nil); err != nil || !sub.OnGracePeriod() {
		t.Fatalf("Cancel: %v, on grace period %v", err, sub.OnGracePeriod())
	}
	if got, _ := fake.Subscription(sub.StripeID); !got.CancelAtPeriodEnd {
		t.Error("fake subscription not set to cancel at period end")
	}
	if err := sub.Resume(ctx); err != nil || sub.Canceled() {
		t.Fatalf("Resume: %v, canceled %v", err, sub.Canceled())
	}
	if err := sub.CancelNow(ctx, nil); err != nil || !sub.Ended() {
		t.Fatalf("CancelNow: %v, ended %v", err, sub.Ended())
	}
	if got, _ := fake.Subscription(sub.StripeID); got.Status != stripe.SubscriptionStatusCanceled {
		t.Errorf("fake status = %s, want canceled", got.Status)
	}
}

func TestFakeSubscriptionTrial(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	c, fake, u := fakeSetup(t)
	fake.AddPrice("price_basic", "prod_app", 1000)
	sub, err := c.For(u).NewSubscription("", "price_basic").TrialDays(14).Create(ctx, "", nil, nil)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if sub.StripeStatus != "trialing" || !sub.OnTrial() {
		t.Fatalf("status %s, on trial %v", sub.StripeStatus, sub.OnTrial())
	}
	if err := sub.EndTrial(ctx); err != nil {
		t.Fatalf("EndTrial: %v", err)
	}
	if got, _ := fake.Subscription(sub.StripeID); got.Status != stripe.SubscriptionStatusActive {
		t.Errorf("fake status after ending the trial = %s", got.Status)
	}
}

func TestFakeRejectsUnknownPrices(t *testing.T) {
	t.Parallel()
	c, _, u := fakeSetup(t)
	_, err := c.For(u).NewSubscription("", "price_missing").Create(context.Background(), "", nil, nil)
	var se *stripe.Error
	if !errors.As(err, &se) || se.HTTPStatusCode != http.StatusNotFound {
		t.Errorf("error = %v, want a 404 *stripe.Error", err)
	}
}
