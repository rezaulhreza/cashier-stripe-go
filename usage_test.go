package cashier_test

import (
	"errors"
	"testing"
	"time"

	cashier "github.com/rezaulhreza/cashier-stripe-go"
	"github.com/rezaulhreza/cashier-stripe-go/cashiertest"
)

// meteredSetup returns a fake client, a paying user and the fake, with a
// metered price on meter mtr_calls (event api_calls), a second one on
// mtr_premium (event premium_calls) and a licensed price.
func meteredSetup(t *testing.T) (*cashier.Cashier[*user], *cashiertest.FakeStripe, *user) {
	t.Helper()
	c, fake, u := payingCustomer(t, "pm_card_visa")
	fake.AddMeteredPrice("price_calls", "prod_api", "mtr_calls", "api_calls")
	fake.AddMeteredPrice("price_premium", "prod_api", "mtr_premium", "premium_calls")
	fake.AddPrice("price_licensed", "prod_api", 1000)
	return c, fake, u
}

func TestReportUsageForAMeteredPrice(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	c, fake, u := meteredSetup(t)
	sub, err := c.For(u).NewSubscription("main").MeteredPrice("price_calls").Create(ctx, "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if item := sub.Items[0]; *item.MeterID != "mtr_calls" || *item.MeterEventName != "api_calls" {
		t.Fatalf("item meter = %v %v", item.MeterID, item.MeterEventName)
	}

	event, err := sub.ReportUsage(ctx, 5, time.Time{})
	if err != nil {
		t.Fatalf("ReportUsage: %v", err)
	}
	if event.EventName != "api_calls" || event.Payload["value"] != "5" || event.Payload["stripe_customer_id"] != *u.StripeID || event.Identifier == "" {
		t.Fatalf("event = %+v", event)
	}
	past := time.Now().Add(-time.Hour)
	if _, err := sub.ReportUsageFor(ctx, "price_calls", 10, past); err != nil {
		t.Fatalf("ReportUsageFor: %v", err)
	}
	reqs := fake.Requests()
	if ts := reqs[len(reqs)-1].Params.Get("timestamp"); ts == "" {
		t.Fatal("no timestamp sent for usage in the past")
	}

	summaries, err := sub.UsageRecords(ctx, nil)
	if err != nil || len(summaries) != 1 || summaries[0].AggregatedValue != 5 {
		t.Fatalf("UsageRecords = %+v, %v", summaries, err)
	}
	summaries, err = sub.UsageRecordsFor(ctx, "price_calls", cashier.Options{"start_time": past.Add(-time.Minute).Unix()})
	if err != nil || summaries[0].AggregatedValue != 15 {
		t.Fatalf("UsageRecordsFor = %+v, %v", summaries, err)
	}
}

func TestReportUsageForALicensedPrice(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	c, _, u := meteredSetup(t)
	sub, err := c.For(u).NewSubscription("main", "price_licensed").Create(ctx, "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sub.ReportUsage(ctx, 1, time.Time{}); !errors.Is(err, cashier.ErrInvalidArgument) {
		t.Fatalf("ReportUsage = %v, want ErrInvalidArgument", err)
	}
}

func TestReportUsageWithSeveralPrices(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	c, _, u := meteredSetup(t)
	sub, err := c.For(u).NewSubscription("main", "price_licensed").MeteredPrice("price_calls").MeteredPrice("price_premium").Create(ctx, "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(sub.Items) != 3 {
		t.Fatalf("%d items", len(sub.Items))
	}
	if _, err := sub.ReportUsage(ctx, 1, time.Time{}); !errors.Is(err, cashier.ErrInvalidArgument) {
		t.Fatalf("ReportUsage = %v, want ErrInvalidArgument", err)
	}
	event, err := sub.ReportUsageFor(ctx, "price_premium", 20, time.Time{})
	if err != nil || event.EventName != "premium_calls" || event.Payload["value"] != "20" {
		t.Fatalf("ReportUsageFor = %+v, %v", event, err)
	}
	if _, err := sub.ReportUsageFor(ctx, "price_licensed", 1, time.Time{}); !errors.Is(err, cashier.ErrInvalidArgument) {
		t.Fatalf("ReportUsageFor(licensed) = %v, want ErrInvalidArgument", err)
	}
}

// An item stored without its meter, as before metered prices had meters in
// the store, finds the meter through its price and saves it.
func TestReportUsageFindsAMissingMeter(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	c, _, u := meteredSetup(t)
	cu := c.For(u)
	sub, err := cu.NewSubscription("main").MeteredPrice("price_calls").Create(ctx, "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	stored := reload(t, c.Store().(*cashiertest.MemoryStore), sub.StripeID)
	stored.Items[0].MeterID, stored.Items[0].MeterEventName = nil, nil
	if err := c.Store().UpdateSubscription(ctx, stored, cashier.SubscriptionUpdate{Items: true}); err != nil {
		t.Fatal(err)
	}
	sub, err = cu.Subscription(ctx, "main")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sub.ReportUsage(ctx, 3, time.Time{}); err != nil {
		t.Fatalf("ReportUsage: %v", err)
	}
	if item := reload(t, c.Store().(*cashiertest.MemoryStore), sub.StripeID).Items[0]; item.MeterID == nil || *item.MeterEventName != "api_calls" {
		t.Fatalf("stored item = %+v", item)
	}
}

func TestReportUsageNeedsTheOwner(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	c, _, u := meteredSetup(t)
	sub, err := c.For(u).NewSubscription("main").MeteredPrice("price_calls").Create(ctx, "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	loose, err := c.Subscriptions(ctx, cashier.SubscriptionQuery{StripeID: sub.StripeID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := loose[0].ReportUsage(ctx, 1, time.Time{}); !errors.Is(err, cashier.ErrDetached) {
		t.Fatalf("ReportUsage without an owner = %v, want ErrDetached", err)
	}
}

func TestCustomerMeterEvents(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	c, _, u := meteredSetup(t)
	cu := c.For(u)

	meters, err := cu.Meters(ctx, nil)
	if err != nil || len(meters) != 2 || meters[0].ID != "mtr_calls" {
		t.Fatalf("Meters = %v, %v", meters, err)
	}
	if _, err := cu.ReportMeterEvent(ctx, "api_calls", 7, cashier.Options{"identifier": "req_1"}); err != nil {
		t.Fatalf("ReportMeterEvent: %v", err)
	}
	summaries, err := cu.MeterEventSummaries(ctx, "mtr_calls", time.Time{}, time.Time{}, nil)
	if err != nil || len(summaries) != 1 || summaries[0].AggregatedValue != 7 {
		t.Fatalf("MeterEventSummaries = %+v, %v", summaries, err)
	}
	if summaries[0].EndTime%60 != 0 || summaries[0].EndTime < time.Now().Unix() {
		t.Fatalf("end time %d is not the end of the current minute", summaries[0].EndTime)
	}

	none := c.For(&user{ID: 1})
	if _, err := none.ReportMeterEvent(ctx, "api_calls", 1, nil); !errors.Is(err, cashier.ErrInvalidCustomer) {
		t.Fatalf("ReportMeterEvent without a customer = %v", err)
	}
}
