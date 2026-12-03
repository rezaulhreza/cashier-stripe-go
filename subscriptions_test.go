package cashier_test

import (
	"context"
	"testing"
	"time"

	cashier "github.com/rezaulhreza/cashier-stripe-go"
)

func TestCustomerSubscriptionChecks(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := singlePriceSubscription("active")
	s.Items[0].StripeProduct = "prod_pro"
	_, store, cu, _ := customerWithSubscription(t, s)

	check := func(name string, got bool, err error, want bool) {
		t.Helper()
		if err != nil || got != want {
			t.Errorf("%s = %v, %v; want %v", name, got, err, want)
		}
	}
	got, err := cu.Subscribed(ctx, "")
	check("Subscribed", got, err, true)
	got, err = cu.Subscribed(ctx, "", "price_a")
	check("Subscribed to price_a", got, err, true)
	got, err = cu.Subscribed(ctx, "", "price_b")
	check("Subscribed to price_b", got, err, false)
	got, err = cu.Subscribed(ctx, "team")
	check("Subscribed to type team", got, err, false)
	got, err = cu.SubscribedToProduct(ctx, "", "prod_other", "prod_pro")
	check("SubscribedToProduct", got, err, true)
	got, err = cu.SubscribedToPrice(ctx, "", "price_b")
	check("SubscribedToPrice price_b", got, err, false)
	got, err = cu.OnPrice(ctx, "price_a")
	check("OnPrice", got, err, true)
	got, err = cu.OnProduct(ctx, "prod_pro")
	check("OnProduct", got, err, true)
	got, err = cu.HasIncompletePayment(ctx, "")
	check("HasIncompletePayment", got, err, false)

	// Once the subscription has ended, nothing is valid.
	sub, _ := cu.Subscription(ctx, "")
	past := time.Now().Add(-time.Hour).Truncate(time.Second)
	sub.EndsAt = &past
	if err := store.UpdateSubscription(ctx, sub, cashier.SubscriptionUpdate{Fields: []cashier.SubscriptionField{cashier.FieldEndsAt}}); err != nil {
		t.Fatal(err)
	}
	got, err = cu.Subscribed(ctx, "")
	check("Subscribed after it ended", got, err, false)
	got, err = cu.OnPrice(ctx, "price_a")
	check("OnPrice after it ended", got, err, false)

	none, err := cu.Subscription(ctx, "team")
	if none != nil || err != nil {
		t.Errorf("Subscription(team) = %v, %v; want nil, nil", none, err)
	}
}

func TestGenericTrial(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, store, cu, _ := customerWithSubscription(t, nil)
	future := time.Now().Add(10 * 24 * time.Hour).Truncate(time.Second)
	if err := cu.SetGenericTrial(ctx, &future); err != nil {
		t.Fatalf("SetGenericTrial: %v", err)
	}
	if rec, _ := store.FindBillableByStripeID(ctx, "cus_1"); rec.TrialEndsAt == nil || !rec.TrialEndsAt.Equal(future) {
		t.Errorf("stored trial end = %v", rec.TrialEndsAt)
	}
	onTrial, err := cu.OnTrial(ctx, "")
	if !onTrial || err != nil || !cu.OnGenericTrial() {
		t.Errorf("OnTrial = %v, %v; want true", onTrial, err)
	}
	if onTrial, _ := cu.OnTrial(ctx, "default"); onTrial {
		t.Error(`OnTrial("default") = true without a subscription`)
	}
	ends, err := cu.TrialEndsAt(ctx, "")
	if err != nil || !ends.Equal(future) {
		t.Errorf("TrialEndsAt = %v, %v", ends, err)
	}

	past := time.Now().Add(-time.Hour)
	if err := cu.SetGenericTrial(ctx, &past); err != nil {
		t.Fatal(err)
	}
	expired, err := cu.HasExpiredTrial(ctx, "")
	if !expired || err != nil {
		t.Errorf("HasExpiredTrial = %v, %v; want true", expired, err)
	}
	if recs, _ := store.Billables(ctx, cashier.BillableQuery{Scope: cashier.ScopeExpiredGenericTrial, Now: time.Now()}); len(recs) != 1 {
		t.Errorf("expired generic trials: %d, want 1", len(recs))
	}
}

func TestSubscriptionTrialEndsAtPrefersSubscription(t *testing.T) {
	t.Parallel()
	trial := time.Now().Add(5 * 24 * time.Hour).Truncate(time.Second)
	s := singlePriceSubscription("trialing")
	s.TrialEndsAt = &trial
	_, _, cu, _ := customerWithSubscription(t, s)
	ctx := context.Background()
	ends, err := cu.TrialEndsAt(ctx, "")
	if err != nil || !ends.Equal(trial) {
		t.Errorf("TrialEndsAt = %v, %v; want %v", ends, err, trial)
	}
	onTrial, err := cu.OnTrial(ctx, "", "price_a")
	if !onTrial || err != nil {
		t.Errorf("OnTrial with price_a = %v, %v", onTrial, err)
	}
	onTrial, _ = cu.OnTrial(ctx, "", "price_b")
	if onTrial {
		t.Error("OnTrial with price_b = true")
	}
}

func TestCashierSubscriptionsAppliesConfig(t *testing.T) {
	t.Parallel()
	fake := newFakeStripe(t)
	c := newClientWithConfig(t, fake.url(), cashier.Config{KeepPastDueSubscriptionsActive: true})
	ctx := context.Background()
	created := time.Now().Truncate(time.Second)
	if err := c.Store().CreateSubscription(ctx, &cashier.Subscription{BillableKey: int64(1), Type: "default",
		StripeID: "sub_1", StripeStatus: "past_due", CreatedAt: &created}); err != nil {
		t.Fatal(err)
	}
	subs, err := c.Subscriptions(ctx, cashier.SubscriptionQuery{Scopes: []cashier.SubscriptionScope{cashier.ScopeActive}})
	if err != nil || len(subs) != 1 {
		t.Fatalf("active subscriptions = %d, %v; want 1", len(subs), err)
	}
	if !subs[0].Active() {
		t.Error("past-due subscription is not active with KeepPastDueSubscriptionsActive")
	}
}
