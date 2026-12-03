package cashier_test

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	cashier "github.com/rezaulhreza/cashier-stripe-go"
)

func TestIncompleteSubscriptionsCannotChange(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		call func(context.Context, *cashier.Subscription) error
	}{
		{"swap", func(ctx context.Context, s *cashier.Subscription) error {
			return s.Swap(ctx, []string{"price_premium"}, nil)
		}},
		{"update quantity", func(ctx context.Context, s *cashier.Subscription) error { return s.UpdateQuantity(ctx, 5) }},
		{"increment quantity for a price", func(ctx context.Context, s *cashier.Subscription) error {
			return s.IncrementQuantityFor(ctx, "price_a", 1)
		}},
		{"add metered price and invoice", func(ctx context.Context, s *cashier.Subscription) error {
			return s.AddMeteredPriceAndInvoice(ctx, "price_metered", nil)
		}},
		{"swap an item", func(ctx context.Context, s *cashier.Subscription) error { return s.Items[0].Swap(ctx, "price_b", nil) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			fake, _, _, sub := customerWithSubscription(t, singlePriceSubscription("incomplete"))
			if err := tt.call(context.Background(), sub); !errors.Is(err, cashier.ErrSubscriptionUpdate) {
				t.Errorf("error = %v, want ErrSubscriptionUpdate", err)
			}
			if n := len(fake.requests()); n != 0 {
				t.Errorf("%d requests, want 0", n)
			}
		})
	}
}

func TestUpdateQuantityChangesTheOnlyItem(t *testing.T) {
	t.Parallel()
	fake, store, _, sub := customerWithSubscription(t, singlePriceSubscription("active"))
	fake.on("POST", "/v1/subscriptions/sub_1", 200, subscriptionJSON("sub_1", "active", nil, stripeItem{ID: "si_a", Price: "price_a", Quantity: 5}))

	if err := sub.NoProrate().IncrementQuantity(context.Background(), 2); err != nil {
		t.Fatalf("IncrementQuantity: %v", err)
	}
	form := fake.requests()[0].Form
	for k, v := range map[string]string{"items[0][id]": "si_a", "items[0][quantity]": "5", "proration_behavior": "none", "payment_behavior": "default_incomplete"} {
		if got := form.Get(k); got != v {
			t.Errorf("form %s = %q, want %q", k, got, v)
		}
	}
	stored := reload(t, store, "sub_1")
	if *stored.Quantity != 5 || *stored.Items[0].Quantity != 5 {
		t.Errorf("stored quantity %d, item %d; want 5", *stored.Quantity, *stored.Items[0].Quantity)
	}
}

func TestQuantityNeedsAPriceWithSeveralPrices(t *testing.T) {
	t.Parallel()
	multi := &cashier.Subscription{StripeID: "sub_1", StripeStatus: "active", Items: []*cashier.SubscriptionItem{
		{StripeID: "si_a", StripeProduct: "prod_1", StripePrice: "price_a", Quantity: ptr(int64(1))},
		{StripeID: "si_b", StripeProduct: "prod_1", StripePrice: "price_b", Quantity: ptr(int64(2))},
	}}
	fake, store, _, sub := customerWithSubscription(t, multi)
	if err := sub.UpdateQuantity(context.Background(), 3); !errors.Is(err, cashier.ErrInvalidArgument) {
		t.Errorf("UpdateQuantity error = %v, want ErrInvalidArgument", err)
	}
	fake.on("POST", "/v1/subscription_items/si_b", 200, `{"id":"si_b","object":"subscription_item","quantity":1}`)
	fake.on("GET", "/v1/subscriptions/sub_1", 200, subscriptionJSON("sub_1", "active", nil))
	if err := sub.DecrementQuantityFor(context.Background(), "price_b", 5); err != nil {
		t.Fatalf("DecrementQuantityFor: %v", err)
	}
	if got := fake.requests()[0].Form.Get("quantity"); got != "1" {
		t.Errorf("quantity sent = %q, want 1 (never below 1)", got)
	}
	if q := reload(t, store, "sub_1").Items[1].Quantity; *q != 1 {
		t.Errorf("stored item quantity = %d, want 1", *q)
	}
	if err := sub.UpdateQuantityFor(context.Background(), "price_x", 1); !errors.Is(err, cashier.ErrSubscriptionItemNotFound) {
		t.Errorf("unknown price: error = %v, want ErrSubscriptionItemNotFound", err)
	}
}

func TestSwapRemovesOldItemsAndKeepsTrial(t *testing.T) {
	t.Parallel()
	trial := time.Now().Add(72 * time.Hour).Truncate(time.Second)
	sub := singlePriceSubscription("trialing")
	sub.TrialEndsAt = &trial
	sub.EndsAt = ptr(time.Now().Add(time.Hour))
	fake, store, _, loaded := customerWithSubscription(t, sub)
	fake.on("GET", "/v1/subscriptions/sub_1", 200, subscriptionJSON("sub_1", "trialing", nil,
		stripeItem{ID: "si_a", Price: "price_a", Quantity: 3},
		stripeItem{ID: "si_m", Price: "price_metered", Meter: "mtr_1"}))
	fake.on("POST", "/v1/subscriptions/sub_1", 200, subscriptionJSON("sub_1", "trialing", nil,
		stripeItem{ID: "si_b", Price: "price_b", Product: "prod_2", Quantity: 3}))

	if err := loaded.Swap(context.Background(), []string{"price_b"}, nil); err != nil {
		t.Fatalf("Swap: %v", err)
	}
	form := fake.requests()[1].Form
	want := map[string]string{
		"items[0][price]": "price_b", "items[0][quantity]": "3",
		"items[1][id]": "si_a", "items[1][deleted]": "true",
		"items[2][id]": "si_m", "items[2][deleted]": "true", "items[2][clear_usage]": "true",
		"cancel_at_period_end": "false", "trial_end": strconv.FormatInt(trial.Unix(), 10),
	}
	for k, v := range want {
		if got := form.Get(k); got != v {
			t.Errorf("form %s = %q, want %q", k, got, v)
		}
	}
	stored := reload(t, store, "sub_1")
	if *stored.StripePrice != "price_b" || *stored.Quantity != 3 || stored.EndsAt != nil {
		t.Errorf("stored price %v quantity %v ends %v", *stored.StripePrice, *stored.Quantity, stored.EndsAt)
	}
	if len(stored.Items) != 1 || stored.Items[0].StripeID != "si_b" || stored.Items[0].StripeProduct != "prod_2" {
		t.Errorf("stored items = %+v", stored.Items)
	}
}

func TestSwapEndsTrialAndKeepsItemIDs(t *testing.T) {
	t.Parallel()
	fake, _, _, sub := customerWithSubscription(t, singlePriceSubscription("active"))
	fake.on("GET", "/v1/subscriptions/sub_1", 200, subscriptionJSON("sub_1", "active", map[string]any{"billing_mode": map[string]any{"type": "flexible"}},
		stripeItem{ID: "si_a", Price: "price_a", Quantity: 3},
		stripeItem{ID: "si_m", Price: "price_metered", Meter: "mtr_1"}))
	fake.on("POST", "/v1/subscriptions/sub_1", 200, subscriptionJSON("sub_1", "active", nil,
		stripeItem{ID: "si_a", Price: "price_a", Quantity: 1}, stripeItem{ID: "si_c", Price: "price_c", Quantity: 1}))

	err := sub.PendingIfPaymentFails().SwapItems(context.Background(), []cashier.SwapItem{
		{Price: "price_a", Options: cashier.Options{"quantity": 1}}, {Price: "price_c"},
	}, cashier.Options{"description": "swapped"})
	if err != nil {
		t.Fatalf("SwapItems: %v", err)
	}
	form := fake.requests()[1].Form
	want := map[string]string{
		"items[0][id]": "si_a", "items[0][price]": "price_a", "items[0][quantity]": "1",
		"items[1][price]": "price_c", "items[2][deleted]": "true", "trial_end": "now", "description": "swapped",
	}
	for k, v := range want {
		if got := form.Get(k); got != v {
			t.Errorf("form %s = %q, want %q", k, got, v)
		}
	}
	if form.Has("items[2][clear_usage]") || form.Has("cancel_at_period_end") || form.Has("items[1][quantity]") {
		t.Errorf("flexible billing or pending payment: form = %v", form)
	}
	if sub.HasSinglePrice() || len(sub.Items) != 2 {
		t.Errorf("after swap: single price %v, %d items", sub.HasSinglePrice(), len(sub.Items))
	}
}

func TestSwapNeedsAPrice(t *testing.T) {
	t.Parallel()
	_, _, _, sub := customerWithSubscription(t, singlePriceSubscription("active"))
	if err := sub.Swap(context.Background(), nil, nil); !errors.Is(err, cashier.ErrInvalidArgument) {
		t.Errorf("error = %v, want ErrInvalidArgument", err)
	}
}

func TestAddAndRemovePrices(t *testing.T) {
	t.Parallel()
	fake, store, _, sub := customerWithSubscription(t, singlePriceSubscription("active"))
	ctx := context.Background()
	if err := sub.RemovePrice(ctx, "price_a"); !errors.Is(err, cashier.ErrSubscriptionUpdate) {
		t.Errorf("remove the last price: error = %v, want ErrSubscriptionUpdate", err)
	}
	if err := sub.AddPrice(ctx, "price_a", 1, nil); !errors.Is(err, cashier.ErrSubscriptionUpdate) {
		t.Errorf("add a price twice: error = %v, want ErrSubscriptionUpdate", err)
	}

	fake.on("POST", "/v1/subscription_items", 200, mustJSON(stripeItem{ID: "si_b", Price: "price_b", Quantity: 2}.object()))
	fake.on("GET", "/v1/subscriptions/sub_1", 200, subscriptionJSON("sub_1", "active", nil))
	if err := sub.AddPriceAndInvoice(ctx, "price_b", 2, nil); err != nil {
		t.Fatalf("AddPrice: %v", err)
	}
	form := fake.requests()[0].Form
	for k, v := range map[string]string{"subscription": "sub_1", "price": "price_b", "quantity": "2", "proration_behavior": "always_invoice"} {
		if got := form.Get(k); got != v {
			t.Errorf("form %s = %q, want %q", k, got, v)
		}
	}
	stored := reload(t, store, "sub_1")
	if stored.StripePrice != nil || stored.Quantity != nil || len(stored.Items) != 2 {
		t.Errorf("after add: price %v quantity %v items %d", stored.StripePrice, stored.Quantity, len(stored.Items))
	}

	fake.on("GET", "/v1/subscription_items/si_a", 200, mustJSON(stripeItem{ID: "si_a", Price: "price_a", Quantity: 3}.object()))
	fake.on("DELETE", "/v1/subscription_items/si_a", 200, `{"id":"si_a","object":"subscription_item","deleted":true}`)
	if err := sub.RemovePrice(ctx, "price_a"); err != nil {
		t.Fatalf("RemovePrice: %v", err)
	}
	stored = reload(t, store, "sub_1")
	if stored.StripePrice == nil || *stored.StripePrice != "price_b" || *stored.Quantity != 2 || len(stored.Items) != 1 {
		t.Errorf("after remove: price %v quantity %v items %d", stored.StripePrice, stored.Quantity, len(stored.Items))
	}
}

func TestCancelAndResume(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	periodEnd := time.Now().Add(20 * 24 * time.Hour).Truncate(time.Second)
	fake, store, _, sub := customerWithSubscription(t, singlePriceSubscription("active"))

	if err := sub.Resume(ctx); !errors.Is(err, cashier.ErrNotOnGracePeriod) {
		t.Errorf("Resume before cancelling: error = %v, want ErrNotOnGracePeriod", err)
	}
	fake.on("POST", "/v1/subscriptions/sub_1", 200, subscriptionJSON("sub_1", "active", nil,
		stripeItem{ID: "si_a", Price: "price_a", Quantity: 3, PeriodEnd: periodEnd.Unix()}))
	if err := sub.Cancel(ctx, cashier.Options{"cancellation_details": cashier.Options{"comment": "Too expensive"}}); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	form := fake.requests()[0].Form
	if form.Get("cancel_at_period_end") != "true" || form.Get("cancellation_details[comment]") != "Too expensive" {
		t.Errorf("cancel form = %v", form)
	}
	if stored := reload(t, store, "sub_1"); stored.EndsAt == nil || !stored.EndsAt.Equal(periodEnd) || !sub.OnGracePeriod() || !sub.Valid() {
		t.Errorf("after cancel: ends %v, on grace period %v", stored.EndsAt, sub.OnGracePeriod())
	}

	if err := sub.Resume(ctx); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	form = fake.requests()[1].Form
	if form.Get("cancel_at_period_end") != "false" || form.Get("trial_end") != "now" {
		t.Errorf("resume form = %v", form)
	}
	if reload(t, store, "sub_1").EndsAt != nil || sub.Canceled() {
		t.Error("after resume: still cancelled")
	}
}

func TestCancelOnTrialEndsWithTrial(t *testing.T) {
	t.Parallel()
	trial := time.Now().Add(48 * time.Hour).Truncate(time.Second)
	s := singlePriceSubscription("trialing")
	s.TrialEndsAt = &trial
	fake, _, _, sub := customerWithSubscription(t, s)
	fake.on("POST", "/v1/subscriptions/sub_1", 200, subscriptionJSON("sub_1", "trialing", nil, stripeItem{ID: "si_a", Price: "price_a", Quantity: 3, PeriodEnd: 1}))
	if err := sub.Cancel(context.Background(), nil); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	if !sub.EndsAt.Equal(trial) {
		t.Errorf("EndsAt = %v, want the trial end %v", sub.EndsAt, trial)
	}
}

func TestCancelAtAndCancelNow(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	at := time.Now().Add(10 * 24 * time.Hour).Truncate(time.Second)
	fake, store, _, sub := customerWithSubscription(t, singlePriceSubscription("active"))
	fake.on("POST", "/v1/subscriptions/sub_1", 200, subscriptionJSON("sub_1", "active", map[string]any{"cancel_at": at.Unix()}))
	if err := sub.CancelAt(ctx, at, nil); err != nil {
		t.Fatalf("CancelAt: %v", err)
	}
	if got := fake.requests()[0].Form.Get("cancel_at"); got != strconv.FormatInt(at.Unix(), 10) {
		t.Errorf("cancel_at = %s", got)
	}
	if !sub.EndsAt.Equal(at) {
		t.Errorf("EndsAt = %v, want %v", sub.EndsAt, at)
	}

	fake.on("DELETE", "/v1/subscriptions/sub_1", 200, subscriptionJSON("sub_1", "canceled", nil))
	if err := sub.CancelNowAndInvoice(ctx, nil); err != nil {
		t.Fatalf("CancelNowAndInvoice: %v", err)
	}
	if form := fake.requests()[1].Form; form.Get("prorate") != "true" || form.Get("invoice_now") != "true" {
		t.Errorf("cancel form = %v", form)
	}
	stored := reload(t, store, "sub_1")
	if stored.StripeStatus != "canceled" || stored.EndsAt == nil || stored.EndsAt.After(time.Now()) || !sub.Ended() {
		t.Errorf("after cancel now: status %s ends %v", stored.StripeStatus, stored.EndsAt)
	}
}

func TestTrials(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	trial := time.Now().Add(24 * time.Hour).Truncate(time.Second)
	s := singlePriceSubscription("trialing")
	s.TrialEndsAt = &trial
	fake, store, _, sub := customerWithSubscription(t, s)

	if err := sub.ExtendTrial(ctx, time.Now().Add(-time.Hour)); !errors.Is(err, cashier.ErrInvalidArgument) {
		t.Errorf("ExtendTrial into the past: error = %v, want ErrInvalidArgument", err)
	}
	fake.on("POST", "/v1/subscriptions/sub_1", 200, subscriptionJSON("sub_1", "trialing", nil))
	later := trial.Add(48 * time.Hour)
	if err := sub.ExtendTrial(ctx, later); err != nil {
		t.Fatalf("ExtendTrial: %v", err)
	}
	if got := fake.requests()[0].Form.Get("trial_end"); got != strconv.FormatInt(later.Unix(), 10) {
		t.Errorf("trial_end = %s", got)
	}
	if !reload(t, store, "sub_1").TrialEndsAt.Equal(later) {
		t.Error("stored trial end not extended")
	}
	if err := sub.EndTrial(ctx); err != nil {
		t.Fatalf("EndTrial: %v", err)
	}
	if got := fake.requests()[1].Form.Get("trial_end"); got != "now" {
		t.Errorf("trial_end = %s, want now", got)
	}
	if reload(t, store, "sub_1").TrialEndsAt != nil || sub.OnTrial() {
		t.Error("trial not ended")
	}
	if err := sub.EndTrial(ctx); err != nil || len(fake.requests()) != 2 {
		t.Errorf("EndTrial without a trial: %v, %d requests", err, len(fake.requests()))
	}
}

func TestSubscriptionIDIsPathEscaped(t *testing.T) {
	t.Parallel()
	s := singlePriceSubscription("active")
	s.StripeID = "sub/../x"
	fake, _, _, sub := customerWithSubscription(t, s)
	fake.on("GET", "/v1/subscriptions/sub%2F%2E%2E%2Fx", 200, subscriptionJSON("sub/../x", "active", nil))
	if _, err := sub.AsStripeSubscription(context.Background()); err != nil {
		t.Fatalf("AsStripeSubscription: %v", err)
	}
}

func TestRejectsUnsafeSubscriptionIDs(t *testing.T) {
	t.Parallel()
	for _, id := range []string{"", " ", ".", ".."} {
		s := singlePriceSubscription("active")
		s.StripeID = "sub_ok"
		s.Items[0].StripeID = "si_" + strconv.Itoa(len(id))
		fake, _, _, sub := customerWithSubscription(t, s)
		sub.StripeID = id
		if err := sub.Cancel(context.Background(), nil); !errors.Is(err, cashier.ErrInvalidSubscription) {
			t.Errorf("subscription ID %q: error = %v, want ErrInvalidSubscription", id, err)
		}
		sub.StripeID = "sub_ok"
		sub.Items[0].StripeID = id
		if _, err := sub.Items[0].AsStripeSubscriptionItem(context.Background()); !errors.Is(err, cashier.ErrInvalidSubscription) {
			t.Errorf("item ID %q: error = %v, want ErrInvalidSubscription", id, err)
		}
		if n := len(fake.requests()); n != 0 {
			t.Errorf("ID %q: %d requests, want 0", id, n)
		}
	}
}

func TestDetachedSubscription(t *testing.T) {
	t.Parallel()
	sub := singlePriceSubscription("active")
	if err := sub.Cancel(context.Background(), nil); !errors.Is(err, cashier.ErrDetachedSubscription) {
		t.Errorf("Cancel error = %v, want ErrDetachedSubscription", err)
	}
	if err := sub.Items[0].UpdateQuantity(context.Background(), 2); !errors.Is(err, cashier.ErrDetachedSubscription) {
		t.Errorf("item UpdateQuantity error = %v, want ErrDetachedSubscription", err)
	}
}

func TestCurrentPeriodUsesItems(t *testing.T) {
	t.Parallel()
	multi := &cashier.Subscription{StripeID: "sub_1", StripeStatus: "active", Items: []*cashier.SubscriptionItem{
		{StripeID: "si_a", StripeProduct: "prod_1", StripePrice: "price_a"},
		{StripeID: "si_b", StripeProduct: "prod_1", StripePrice: "price_b"},
	}}
	fake, _, _, sub := customerWithSubscription(t, multi)
	fake.on("GET", "/v1/subscription_items/si_a", 200, `{"id":"si_a","current_period_start":100,"current_period_end":400}`)
	fake.on("GET", "/v1/subscription_items/si_b", 200, `{"id":"si_b","current_period_start":200,"current_period_end":300}`)
	start, err := sub.CurrentPeriodStart(context.Background())
	if err != nil || start.Unix() != 100 {
		t.Errorf("CurrentPeriodStart = %v, %v; want 100", start, err)
	}
	end, err := sub.CurrentPeriodEnd(context.Background())
	if err != nil || end.Unix() != 400 {
		t.Errorf("CurrentPeriodEnd = %v, %v; want 400", end, err)
	}
}

func TestSyncTaxRates(t *testing.T) {
	t.Parallel()
	fake := newFakeStripe(t)
	c := newTaxedClient(t, fake.url())
	u := &taxedUser{user: user{ID: 1}, rates: []string{"txr_1"}}
	ctx := context.Background()
	created := time.Now().Truncate(time.Second)
	if err := c.Store().CreateSubscription(ctx, &cashier.Subscription{BillableKey: int64(1), Type: "default", StripeID: "sub_1",
		StripeStatus: "active", StripePrice: ptr("price_a"), CreatedAt: &created,
		Items: []*cashier.SubscriptionItem{{StripeID: "si_a", StripePrice: "price_a", StripeProduct: "prod_1"}}}); err != nil {
		t.Fatal(err)
	}
	sub, err := c.For(u).Subscription(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	fake.on("POST", "/v1/subscriptions/sub_1", 200, subscriptionJSON("sub_1", "active", nil))
	fake.on("POST", "/v1/subscription_items/si_a", 200, `{"id":"si_a"}`)
	if err := sub.SyncTaxRates(ctx); err != nil {
		t.Fatalf("SyncTaxRates: %v", err)
	}
	reqs := fake.requests()
	if reqs[0].Form.Get("default_tax_rates[0]") != "txr_1" {
		t.Errorf("subscription form = %v", reqs[0].Form)
	}
	if !reqs[1].Form.Has("tax_rates") || reqs[1].Form.Get("tax_rates") != "" {
		t.Errorf("item form = %v; want tax_rates cleared", reqs[1].Form)
	}
}
