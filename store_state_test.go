package cashier_test

import (
	"testing"
	"time"

	cashier "github.com/rezaulhreza/cashier-stripe-go"
)

// These tests check the rows that payment method and usage calls write, on
// the memory store and on Postgres.

func TestStoreDeletingTheDefaultPaymentMethod(t *testing.T) {
	t.Parallel()
	forEachStore(t, func(t *testing.T, env *webhookEnv) {
		ctx := t.Context()
		u := &user{ID: 1, Name: "Ada Lovelace"}
		cu := env.c.For(u)
		if _, err := cu.CreateAsStripeCustomer(ctx, nil); err != nil {
			t.Fatal(err)
		}
		pm, err := cu.UpdateDefaultPaymentMethod(ctx, "pm_card_mastercard")
		if err != nil {
			t.Fatal(err)
		}
		rec, err := env.store.FindBillableByStripeID(ctx, cu.StripeID())
		if err != nil || rec.PMType == nil || *rec.PMType != "mastercard" || *rec.PMLastFour != "4444" {
			t.Fatalf("stored payment method = %+v, %v", rec, err)
		}
		if err := pm.Delete(ctx); err != nil {
			t.Fatalf("Delete: %v", err)
		}
		rec, err = env.store.FindBillableByStripeID(ctx, cu.StripeID())
		if err != nil || rec.PMType != nil || rec.PMLastFour != nil {
			t.Fatalf("stored payment method after delete = %+v, %v", rec, err)
		}
	})
}

func TestStoreReportUsageSavesTheMeter(t *testing.T) {
	t.Parallel()
	forEachStore(t, func(t *testing.T, env *webhookEnv) {
		ctx := t.Context()
		env.fake.AddMeteredPrice("price_calls", "prod_api", "mtr_calls", "api_calls")
		u := &user{ID: 1, Name: "Ada Lovelace"}
		cu := env.c.For(u)
		sub, err := cu.NewSubscription("main").MeteredPrice("price_calls").Create(ctx, "pm_card_visa", nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		stored := env.subscription(t, sub.StripeID)
		stored.Items[0].MeterID, stored.Items[0].MeterEventName = nil, nil
		if err := env.store.UpdateSubscription(ctx, stored, cashier.SubscriptionUpdate{Items: true}); err != nil {
			t.Fatal(err)
		}

		sub, err = cu.Subscription(ctx, "main")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := sub.ReportUsage(ctx, 3, time.Time{}); err != nil {
			t.Fatalf("ReportUsage: %v", err)
		}
		item := env.subscription(t, sub.StripeID).Items[0]
		if item.MeterID == nil || *item.MeterID != "mtr_calls" || item.MeterEventName == nil || *item.MeterEventName != "api_calls" {
			t.Fatalf("stored item = %+v", item)
		}
	})
}
