package cashier_test

import (
	"context"
	"errors"
	"testing"
	"time"

	cashier "github.com/rezaulhreza/cashier-stripe-go"
)

func pastDueWithPayment(id string, items ...stripeItem) string {
	return subscriptionJSON(id, "past_due", map[string]any{
		"latest_invoice": map[string]any{"id": "in_1", "object": "invoice", "payments": map[string]any{"object": "list", "data": []any{
			map[string]any{"id": "inpay_1", "object": "invoice_payment", "payment": map[string]any{"type": "payment_intent", "payment_intent": "pi_1"}},
		}}},
	}, items...)
}

func TestIgnoringIncompletePaymentsAppliesToOneChange(t *testing.T) {
	t.Parallel()
	multi := &cashier.Subscription{StripeID: "sub_1", StripeStatus: "past_due", Items: []*cashier.SubscriptionItem{
		{StripeID: "si_a", StripeProduct: "prod_1", StripePrice: "price_a", Quantity: ptr(int64(1))},
		{StripeID: "si_b", StripeProduct: "prod_1", StripePrice: "price_b", Quantity: ptr(int64(1))},
	}}
	fake, _, _, sub := customerWithSubscription(t, multi)
	items := []stripeItem{{ID: "si_a", Price: "price_a", Quantity: 1}, {ID: "si_b", Price: "price_b", Quantity: 2}}
	fake.on("POST", "/v1/subscription_items/si_b", 200, `{"id":"si_b","object":"subscription_item","quantity":2}`)
	fake.on("GET", "/v1/subscriptions/sub_1", 200, pastDueWithPayment("sub_1", items...))
	fake.on("POST", "/v1/subscriptions/sub_1", 200, pastDueWithPayment("sub_1", items...))
	fake.on("GET", "/v1/payment_intents/pi_1", 200, `{"id":"pi_1","object":"payment_intent","status":"requires_action"}`)
	ctx := context.Background()

	if err := sub.IgnoreIncompletePayments().UpdateQuantityFor(ctx, "price_b", 2); err != nil {
		t.Fatalf("UpdateQuantityFor with incomplete payments ignored: %v", err)
	}
	err := sub.SwapItems(ctx, []cashier.SwapItem{{Price: "price_a"}, {Price: "price_b"}}, nil)
	if !errors.Is(err, cashier.ErrIncompletePayment) {
		t.Errorf("the next swap: error = %v, want ErrIncompletePayment", err)
	}
}

func TestPendingSwapKeepsCancellation(t *testing.T) {
	t.Parallel()
	s := singlePriceSubscription("active")
	ends := time.Now().Add(48 * time.Hour).Truncate(time.Second)
	s.EndsAt = &ends
	fake, store, _, sub := customerWithSubscription(t, s)
	fake.on("GET", "/v1/subscriptions/sub_1", 200, subscriptionJSON("sub_1", "active", nil, stripeItem{ID: "si_a", Price: "price_a", Quantity: 3}))
	fake.on("POST", "/v1/subscriptions/sub_1", 200, subscriptionJSON("sub_1", "active", map[string]any{"pending_update": map[string]any{"expires_at": 1}},
		stripeItem{ID: "si_a", Price: "price_a", Quantity: 3}))
	if err := sub.PendingIfPaymentFails().Swap(context.Background(), []string{"price_b"}, nil); err != nil {
		t.Fatalf("Swap: %v", err)
	}
	if stored := reload(t, store, "sub_1"); stored.EndsAt == nil || !stored.EndsAt.Equal(ends) || !sub.OnGracePeriod() {
		t.Errorf("EndsAt = %v, want the grace period %v to stay", stored.EndsAt, ends)
	}
}

func TestInvoiceVariantsDoNotStick(t *testing.T) {
	t.Parallel()
	fake, _, _, sub := customerWithSubscription(t, singlePriceSubscription("active"))
	fake.on("GET", "/v1/subscriptions/sub_1", 200, subscriptionJSON("sub_1", "active", nil, stripeItem{ID: "si_a", Price: "price_a", Quantity: 3}))
	fake.on("POST", "/v1/subscriptions/sub_1", 200, subscriptionJSON("sub_1", "active", nil, stripeItem{ID: "si_b", Price: "price_b", Quantity: 3}))
	if err := sub.NoProrate().AnchorBillingCycleNow().SwapAndInvoice(context.Background(), []string{"price_b"}, nil); err != nil {
		t.Fatalf("SwapAndInvoice: %v", err)
	}
	form := fake.requests()[1].Form
	if form.Get("proration_behavior") != "always_invoice" || form.Get("billing_cycle_anchor") != "now" {
		t.Errorf("form = %v", form)
	}
	if got := sub.ProrationBehavior(); got != cashier.ProrationNone {
		t.Errorf("ProrationBehavior after the call = %s, want none", got)
	}
	if err := sub.Swap(context.Background(), []string{"price_b"}, nil); err != nil {
		t.Fatal(err)
	}
	if fake.requests()[3].Form.Has("billing_cycle_anchor") {
		t.Error("the anchor was sent again on the next swap")
	}
}

func TestSwapItemsNeedAPrice(t *testing.T) {
	t.Parallel()
	fake, _, _, sub := customerWithSubscription(t, singlePriceSubscription("active"))
	err := sub.SwapItems(context.Background(), []cashier.SwapItem{{Options: cashier.Options{"price_data": cashier.Options{"currency": "usd"}}}}, nil)
	if !errors.Is(err, cashier.ErrInvalidArgument) || len(fake.requests()) != 0 {
		t.Errorf("error = %v, %d requests; want ErrInvalidArgument and none", err, len(fake.requests()))
	}
}

func TestSyncTaxRatesNeedsTheOwner(t *testing.T) {
	t.Parallel()
	fake, store, _, _ := customerWithSubscription(t, singlePriceSubscription("active"))
	subs, err := cashierFor(t, fake, store).Subscriptions(context.Background(), cashier.SubscriptionQuery{})
	if err != nil || len(subs) != 1 {
		t.Fatalf("Subscriptions = %d, %v", len(subs), err)
	}
	if err := subs[0].SyncTaxRates(context.Background()); !errors.Is(err, cashier.ErrDetached) || len(fake.requests()) != 0 {
		t.Errorf("SyncTaxRates = %v with %d requests; want ErrDetached and none", err, len(fake.requests()))
	}
}

func TestPriceItemWithNilQuantity(t *testing.T) {
	t.Parallel()
	_, _, c := setup(t)
	items := c.For(&user{ID: 1}).NewSubscription("").PriceItem(cashier.Options{"price": "price_metered", "quantity": nil}).Items()
	if _, ok := items[0]["quantity"]; ok {
		t.Errorf("item = %v, want no quantity", items[0])
	}
}

func TestBillablesNeedsAScope(t *testing.T) {
	t.Parallel()
	_, _, c := setup(t)
	if _, err := c.Billables(context.Background(), cashier.BillableQuery{}); !errors.Is(err, cashier.ErrInvalidArgument) {
		t.Errorf("error = %v, want ErrInvalidArgument", err)
	}
}

func TestUpdateDefaultPaymentMethodWritesStaleColumns(t *testing.T) {
	t.Parallel()
	fake, store, cu, _ := customerWithSubscription(t, nil)
	fake.on("GET", "/v1/customers/cus_1", 200, `{"id":"cus_1","object":"customer","invoice_settings":{"default_payment_method":"pm_1"}}`)
	fake.on("GET", "/v1/payment_methods/pm_1", 200, `{"id":"pm_1","object":"payment_method","type":"card","customer":"cus_1","card":{"brand":"visa","last4":"4242"}}`)
	if _, err := cu.UpdateDefaultPaymentMethod(context.Background(), "pm_1"); err != nil {
		t.Fatalf("UpdateDefaultPaymentMethod: %v", err)
	}
	rec, _ := store.FindBillableByStripeID(context.Background(), "cus_1")
	if rec.PMType == nil || *rec.PMType != "visa" || len(fake.requests()) != 2 {
		t.Errorf("stored %v after %d requests; want visa and no change at Stripe", rec.PMType, len(fake.requests()))
	}
}
