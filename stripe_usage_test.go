package cashier_test

import (
	"context"
	"crypto/rand"
	"errors"
	"strings"
	"testing"
	"time"

	cashier "github.com/rezaulhreza/cashier-stripe-go"
	"github.com/stripe/stripe-go/v87"
)

// These tests call the real Stripe API in test mode and skip without
// STRIPE_SECRET.

// stripeMetered holds two metered prices, each on its own meter, and a
// licensed price. The meters are deactivated and the prices archived when
// the test ends.
type stripeMetered struct {
	meter, eventName      string
	metered, otherMetered string
	licensed              string
}

func newStripeMetered(t *testing.T, c *cashier.Cashier[*stripeUser]) stripeMetered {
	t.Helper()
	ctx := t.Context()
	suffix := strings.ToLower(rand.Text()[:10])
	product, err := c.Stripe().V1Products.Create(ctx, &stripe.ProductCreateParams{Name: stripe.String("Test API")})
	if err != nil {
		t.Fatalf("create product: %v", err)
	}
	var meters, prices []string
	meter := func(name string) (string, string) {
		event := name + "_" + suffix
		m, err := c.Stripe().V1BillingMeters.Create(ctx, &stripe.BillingMeterCreateParams{
			DisplayName: stripe.String(name), EventName: stripe.String(event),
			DefaultAggregation: &stripe.BillingMeterCreateDefaultAggregationParams{Formula: stripe.String("sum")},
			CustomerMapping: &stripe.BillingMeterCreateCustomerMappingParams{
				EventPayloadKey: stripe.String("stripe_customer_id"), Type: stripe.String("by_id"),
			},
			ValueSettings: &stripe.BillingMeterCreateValueSettingsParams{EventPayloadKey: stripe.String("value")},
		})
		if err != nil {
			t.Fatalf("create meter: %v", err)
		}
		meters = append(meters, m.ID)
		return m.ID, event
	}
	price := func(amount int64, meterID string) string {
		recurring := &stripe.PriceCreateRecurringParams{Interval: stripe.String("month")}
		if meterID != "" {
			recurring.UsageType, recurring.Meter = stripe.String("metered"), stripe.String(meterID)
		}
		p, err := c.Stripe().V1Prices.Create(ctx, &stripe.PriceCreateParams{
			Product: stripe.String(product.ID), Currency: stripe.String("usd"), UnitAmount: stripe.Int64(amount), Recurring: recurring,
		})
		if err != nil {
			t.Fatalf("create price: %v", err)
		}
		prices = append(prices, p.ID)
		return p.ID
	}
	var out stripeMetered
	out.meter, out.eventName = meter("api_requests")
	other, _ := meter("premium_api_requests")
	out.metered, out.otherMetered, out.licensed = price(100, out.meter), price(200, other), price(1000, "")

	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		for _, id := range prices {
			if _, err := c.Stripe().V1Prices.Update(ctx, id, &stripe.PriceUpdateParams{Active: stripe.Bool(false)}); err != nil {
				t.Errorf("archive price %s: %v", id, err)
			}
		}
		if _, err := c.Stripe().V1Products.Update(ctx, product.ID, &stripe.ProductUpdateParams{Active: stripe.Bool(false)}); err != nil {
			t.Errorf("archive product %s: %v", product.ID, err)
		}
		for _, id := range meters {
			if _, err := c.Stripe().V1BillingMeters.Deactivate(ctx, id, nil); err != nil {
				t.Errorf("deactivate meter %s: %v", id, err)
			}
		}
	})
	return out
}

func TestStripeReportUsage(t *testing.T) {
	ctx := t.Context()
	u := &stripeUser{Name: "Ada Lovelace", Email: "ada@example.com"}
	c := newStripeClient(t, u)
	m := newStripeMetered(t, c)
	sub, err := c.For(u).NewSubscription("main", m.licensed).MeteredPrice(m.metered).MeteredPrice(m.otherMetered).Create(ctx, "pm_card_visa", nil, nil)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	item, err := sub.FindItem(m.metered)
	if err != nil || *item.MeterID != m.meter || *item.MeterEventName != m.eventName {
		t.Fatalf("metered item = %+v, %v", item, err)
	}

	if _, err := sub.ReportUsage(ctx, 1, time.Time{}); !errors.Is(err, cashier.ErrInvalidArgument) {
		t.Fatalf("ReportUsage with several prices = %v, want ErrInvalidArgument", err)
	}
	event, err := sub.ReportUsageFor(ctx, m.metered, 5, time.Time{})
	if err != nil {
		t.Fatalf("ReportUsageFor: %v", err)
	}
	if event.EventName != m.eventName || event.Payload["value"] != "5" || event.Payload["stripe_customer_id"] != c.For(u).StripeID() {
		t.Fatalf("event = %+v", event)
	}
	if _, err := sub.ReportUsageFor(ctx, m.licensed, 1, time.Time{}); !errors.Is(err, cashier.ErrInvalidArgument) {
		t.Fatalf("ReportUsageFor(licensed) = %v, want ErrInvalidArgument", err)
	}
	// Stripe counts meter events a little later, so only the request is
	// checked here.
	if _, err := sub.UsageRecordsFor(ctx, m.metered, nil); err != nil {
		t.Fatalf("UsageRecordsFor: %v", err)
	}
	if _, err := c.For(u).MeterEventSummaries(ctx, m.meter, time.Time{}, time.Time{}, nil); err != nil {
		t.Fatalf("MeterEventSummaries: %v", err)
	}
	if meters, err := c.For(u).Meters(ctx, cashier.Options{"status": "active", "limit": 100}); err != nil || len(meters) == 0 {
		t.Fatalf("Meters = %d, %v", len(meters), err)
	}
}

func TestStripeReportUsageForALicensedPrice(t *testing.T) {
	ctx := t.Context()
	u := &stripeUser{Name: "Ada Lovelace", Email: "ada@example.com"}
	c := newStripeClient(t, u)
	m := newStripeMetered(t, c)
	sub, err := c.For(u).NewSubscription("main", m.licensed).Create(ctx, "pm_card_visa", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sub.ReportUsage(ctx, 1, time.Time{}); !errors.Is(err, cashier.ErrInvalidArgument) {
		t.Fatalf("ReportUsage = %v, want ErrInvalidArgument", err)
	}
}

func TestStripeSwapMeteredPrices(t *testing.T) {
	ctx := t.Context()
	u := &stripeUser{Name: "Ada Lovelace", Email: "ada@example.com"}
	c := newStripeClient(t, u)
	m := newStripeMetered(t, c)
	sub, err := c.For(u).NewSubscription("main").MeteredPrice(m.metered).Create(ctx, "pm_card_visa", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if *sub.StripePrice != m.metered || sub.Quantity != nil {
		t.Fatalf("after create: price %v, quantity %v", *sub.StripePrice, sub.Quantity)
	}
	if err := sub.Swap(ctx, []string{m.metered, m.otherMetered}, nil); err != nil {
		t.Fatalf("Swap to two prices: %v", err)
	}
	if len(sub.Items) != 2 || sub.StripePrice != nil || sub.Quantity != nil {
		t.Fatalf("after swap: %d items, price %v", len(sub.Items), sub.StripePrice)
	}
	if err := sub.Swap(ctx, []string{m.otherMetered}, nil); err != nil || *sub.StripePrice != m.otherMetered || sub.Quantity != nil {
		t.Fatalf("Swap to other metered: %v", err)
	}
	if err := sub.Swap(ctx, []string{m.licensed}, nil); err != nil || *sub.StripePrice != m.licensed || *sub.Quantity != 1 {
		t.Fatalf("Swap to licensed: %v", err)
	}
	if err := sub.AddMeteredPrice(ctx, m.metered, nil); err != nil || len(sub.Items) != 2 || sub.StripePrice != nil {
		t.Fatalf("AddMeteredPrice: %v", err)
	}
}
