package cashier_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	cashier "github.com/rezaulhreza/cashier-stripe-go"
	"github.com/rezaulhreza/cashier-stripe-go/cashiertest"
)

// stripeItem describes one item in a fake Stripe subscription.
type stripeItem struct {
	ID, Price, Product string
	Quantity           int64
	Meter              string // set for a metered price
	PeriodEnd          int64
}

func (i stripeItem) object() map[string]any {
	recurring := map[string]any{"interval": "month", "usage_type": "licensed"}
	if i.Meter != "" {
		recurring = map[string]any{"interval": "month", "usage_type": "metered", "meter": i.Meter}
	}
	product := i.Product
	if product == "" {
		product = "prod_1"
	}
	item := map[string]any{
		"id": i.ID, "object": "subscription_item",
		"price":              map[string]any{"id": i.Price, "object": "price", "product": product, "recurring": recurring},
		"current_period_end": i.PeriodEnd,
	}
	if i.Meter == "" {
		item["quantity"] = i.Quantity
	}
	return item
}

// subscriptionJSON returns a Stripe subscription with the given status and
// items. extra fields are merged in.
func subscriptionJSON(id, status string, extra map[string]any, items ...stripeItem) string {
	data := make([]any, len(items))
	for i, it := range items {
		data[i] = it.object()
	}
	obj := map[string]any{
		"id": id, "object": "subscription", "status": status,
		"billing_mode": map[string]any{"type": "classic"},
		"items":        map[string]any{"object": "list", "data": data},
	}
	for k, v := range extra {
		obj[k] = v
	}
	return mustJSON(obj)
}

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

// customerWithSubscription returns a client, the fake server, the store and a
// user with Stripe customer cus_1 whose store holds sub. It returns the
// loaded subscription.
func customerWithSubscription(t *testing.T, sub *cashier.Subscription) (*fakeStripe, *cashiertest.MemoryStore, *cashier.Customer[*user], *cashier.Subscription) {
	t.Helper()
	fake, store, c := setup(t)
	u := &user{ID: 1, Name: "Ada Lovelace", Email: "ada@example.com"}
	u.StripeID = ptr("cus_1")
	ctx := context.Background()
	if err := store.SetBillableStripeID(ctx, int64(1), u.StripeID); err != nil {
		t.Fatalf("set stripe id: %v", err)
	}
	cu := c.For(u)
	if sub == nil {
		return fake, store, cu, nil
	}
	created := time.Now().Add(-time.Hour).Truncate(time.Second)
	sub.BillableKey, sub.CreatedAt, sub.UpdatedAt = int64(1), &created, &created
	if sub.Type == "" {
		sub.Type = "default"
	}
	if err := store.CreateSubscription(ctx, sub); err != nil {
		t.Fatalf("seed subscription: %v", err)
	}
	loaded, err := cu.Subscription(ctx, sub.Type)
	if err != nil || loaded == nil {
		t.Fatalf("load subscription: %v", err)
	}
	return fake, store, cu, loaded
}

func reload(t *testing.T, store *cashiertest.MemoryStore, stripeID string) *cashier.Subscription {
	t.Helper()
	got, err := store.Subscriptions(context.Background(), cashier.SubscriptionQuery{StripeID: stripeID})
	if err != nil || len(got) != 1 {
		t.Fatalf("reload %s: %d results, %v", stripeID, len(got), err)
	}
	return got[0]
}

func singlePriceSubscription(status string) *cashier.Subscription {
	return &cashier.Subscription{
		StripeID: "sub_1", StripeStatus: status, StripePrice: ptr("price_a"), Quantity: ptr(int64(3)),
		Items: []*cashier.SubscriptionItem{{StripeID: "si_a", StripeProduct: "prod_1", StripePrice: "price_a", Quantity: ptr(int64(3))}},
	}
}

func newTaxedClient(t *testing.T, serverURL string) *cashier.Cashier[*taxedUser] {
	t.Helper()
	return cashiertest.NewCashier[*taxedUser](t, serverURL, storeWithKey1())
}

// cashierFor returns a second client on the same fake server and store.
func cashierFor(t *testing.T, fake *fakeStripe, store *cashiertest.MemoryStore) *cashier.Cashier[*user] {
	t.Helper()
	return cashiertest.NewCashier[*user](t, fake.url(), store)
}
