package cashier_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	cashier "github.com/rezaulhreza/cashier-stripe-go"
	"github.com/rezaulhreza/cashier-stripe-go/cashiertest"
	"github.com/rezaulhreza/cashier-stripe-go/pgxstore"
)

// webhookEnv is one webhook test run: a client on a FakeStripe and a store
// with one billable row, key 1, whose Stripe customer is "cus_foo".
type webhookEnv struct {
	c     *cashier.Cashier[*user]
	fake  *cashiertest.FakeStripe
	rec   *recorder
	store cashier.Store
}

const testCustomer = "cus_foo"

// forEachStore runs fn on the memory store, and on Postgres when
// CASHIER_TEST_POSTGRES_URL is set.
func forEachStore(t *testing.T, fn func(t *testing.T, env *webhookEnv)) {
	t.Helper()
	stores := map[string]func(t *testing.T) cashier.Store{
		"memory": func(*testing.T) cashier.Store {
			s := cashiertest.NewMemoryStore()
			s.AddBillable(int64(1))
			return s
		},
		"postgres": postgresStore,
	}
	for name, open := range stores {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			store := open(t)
			cus := testCustomer
			if err := store.SetBillableStripeID(t.Context(), int64(1), &cus); err != nil {
				t.Fatalf("set Stripe ID: %v", err)
			}
			fake := cashiertest.NewFakeStripe()
			rec := &recorder{}
			c, err := cashier.New[*user](cashier.Config{
				Secret: "sk_test_fake", WebhookSecret: testWebhookSecret,
				Backends: fake.Backends(), Dispatch: rec.dispatch,
			}, store)
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			fn(t, &webhookEnv{c: c, fake: fake, rec: rec, store: store})
		})
	}
}

// postgresStore returns a pgx store in a new schema with a users row for key
// 1. It skips the test when CASHIER_TEST_POSTGRES_URL is not set.
func postgresStore(t *testing.T) cashier.Store {
	t.Helper()
	url := os.Getenv("CASHIER_TEST_POSTGRES_URL")
	if url == "" {
		t.Skip("CASHIER_TEST_POSTGRES_URL is not set")
	}
	ctx := context.Background()
	suffix := make([]byte, 8)
	if _, err := rand.Read(suffix); err != nil {
		t.Fatal(err)
	}
	schema := "cashier_webhook_" + hex.EncodeToString(suffix)
	pgExec(t, url, "create schema "+schema)
	t.Cleanup(func() { pgExec(t, url, "drop schema "+schema+" cascade") })

	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)

	if _, err := pool.Exec(ctx, `create table users (id bigint primary key, name text)`); err != nil {
		t.Fatal(err)
	}
	migrations, err := pgxstore.Migrations(pgxstore.Config{})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range migrations {
		if err := m.Run(ctx, pool); err != nil {
			t.Fatalf("run %s: %v", m.Name, err)
		}
	}
	if _, err := pool.Exec(ctx, `insert into users (id, name) values (1, 'Ada Lovelace')`); err != nil {
		t.Fatal(err)
	}
	store, err := pgxstore.New(pool, pgxstore.Config{})
	if err != nil {
		t.Fatal(err)
	}
	return store
}

func pgExec(t *testing.T, url, sql string) {
	t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer func() { _ = conn.Close(ctx) }()
	if _, err := conn.Exec(ctx, sql); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

func subscriptionObject(id, customer, status string, items ...map[string]any) map[string]any {
	obj := map[string]any{"id": id, "object": "subscription", "customer": customer, "cancel_at_period_end": false}
	if status != "" {
		obj["status"] = status
	}
	if items != nil {
		data := make([]any, len(items))
		for i, it := range items {
			data[i] = it
		}
		obj["items"] = map[string]any{"data": data}
	}
	return obj
}

func item(id, price, product string, quantity int64) map[string]any {
	return map[string]any{"id": id, "price": map[string]any{"id": price, "product": product}, "quantity": quantity}
}

// post signs and handles one event.
func (env *webhookEnv) post(t *testing.T, typ string, object any) {
	t.Helper()
	body := eventPayload(t, typ, object)
	if err := env.c.HandleWebhook(t.Context(), body, sign(body)); err != nil {
		t.Fatalf("HandleWebhook(%s): %v", typ, err)
	}
}

// seed stores a subscription for key 1 with one item.
func (env *webhookEnv) seed(t *testing.T, stripeID, typ string, trialEndsAt *time.Time, it *cashier.SubscriptionItem) *cashier.Subscription {
	t.Helper()
	now := time.Now().Truncate(time.Second)
	it.CreatedAt, it.UpdatedAt = &now, &now
	sub := &cashier.Subscription{
		BillableKey: int64(1), Type: typ, StripeID: stripeID, StripeStatus: "active",
		StripePrice: ptr(it.StripePrice), Quantity: it.Quantity, TrialEndsAt: trialEndsAt,
		CreatedAt: &now, UpdatedAt: &now, Items: []*cashier.SubscriptionItem{it},
	}
	if err := env.store.CreateSubscription(t.Context(), sub); err != nil {
		t.Fatalf("seed subscription: %v", err)
	}
	return sub
}

func (env *webhookEnv) subscription(t *testing.T, stripeID string) *cashier.Subscription {
	t.Helper()
	subs, err := env.store.Subscriptions(t.Context(), cashier.SubscriptionQuery{StripeID: stripeID})
	if err != nil {
		t.Fatalf("Subscriptions: %v", err)
	}
	if len(subs) != 1 {
		t.Fatalf("found %d subscriptions with Stripe ID %s, want 1", len(subs), stripeID)
	}
	return subs[0]
}

// billable returns the record for key 1 when it has a generic trial end, and
// nil otherwise.
func (env *webhookEnv) billable(t *testing.T) *cashier.BillableRecord {
	t.Helper()
	recs, err := env.store.Billables(t.Context(), cashier.BillableQuery{Scope: cashier.ScopeOnGenericTrial, Now: time.Unix(0, 0)})
	if err != nil {
		t.Fatalf("Billables: %v", err)
	}
	for _, r := range recs {
		if cashier.SameKey(r.Key, int64(1)) {
			return r
		}
	}
	return nil
}

func checkItem(t *testing.T, got *cashier.SubscriptionItem, stripeID, price, product string, quantity int64) {
	t.Helper()
	if got.StripeID != stripeID || got.StripePrice != price || got.StripeProduct != product || got.Quantity == nil || *got.Quantity != quantity {
		t.Fatalf("item = %s %s %s %v, want %s %s %s %d", got.StripeID, got.StripePrice, got.StripeProduct, got.Quantity, stripeID, price, product, quantity)
	}
}

func TestWebhookSubscriptionCreated(t *testing.T) {
	t.Parallel()
	forEachStore(t, func(t *testing.T, env *webhookEnv) {
		trial := time.Now().Add(48 * time.Hour).Truncate(time.Second)
		if err := env.store.SetBillableTrialEndsAt(t.Context(), int64(1), &trial); err != nil {
			t.Fatal(err)
		}
		obj := subscriptionObject("sub_foo", testCustomer, "active", item("si_bar", "price_foo", "prod_bar", 10))
		env.post(t, "customer.subscription.created", obj)
		env.post(t, "customer.subscription.created", obj) // a second delivery

		sub := env.subscription(t, "sub_foo")
		if sub.Type != "default" || !cashier.SameKey(sub.BillableKey, int64(1)) || sub.StripeStatus != "active" ||
			sub.StripePrice == nil || *sub.StripePrice != "price_foo" || sub.Quantity == nil || *sub.Quantity != 10 ||
			sub.TrialEndsAt != nil || sub.EndsAt != nil || sub.CreatedAt == nil {
			t.Fatalf("subscription = %+v", sub)
		}
		if len(sub.Items) != 1 {
			t.Fatalf("items = %d, want 1", len(sub.Items))
		}
		checkItem(t, sub.Items[0], "si_bar", "price_foo", "prod_bar", 10)
		if b := env.billable(t); b != nil {
			t.Fatalf("generic trial not ended: %+v", b)
		}
	})
}

func TestWebhookSubscriptionCreatedReadsMetadataAndTrial(t *testing.T) {
	t.Parallel()
	forEachStore(t, func(t *testing.T, env *webhookEnv) {
		trialEnd := time.Now().Add(72 * time.Hour).Truncate(time.Second)
		obj := subscriptionObject("sub_meta", testCustomer, "trialing",
			item("si_1", "price_a", "prod_a", 1), item("si_2", "price_b", "prod_b", 2))
		obj["metadata"] = map[string]string{"type": "main"}
		obj["trial_end"] = trialEnd.Unix()
		// An older API version may send the customer expanded.
		obj["customer"] = map[string]any{"id": testCustomer, "object": "customer"}
		env.post(t, "customer.subscription.created", obj)

		sub := env.subscription(t, "sub_meta")
		if sub.Type != "main" || sub.StripePrice != nil || sub.Quantity != nil || sub.TrialEndsAt == nil || !sub.TrialEndsAt.Equal(trialEnd) {
			t.Fatalf("subscription = %+v", sub)
		}
		if len(sub.Items) != 2 {
			t.Fatalf("items = %d, want 2", len(sub.Items))
		}
	})
}

func TestWebhookSubscriptionCreatedForUnknownCustomer(t *testing.T) {
	t.Parallel()
	forEachStore(t, func(t *testing.T, env *webhookEnv) {
		env.post(t, "customer.subscription.created", subscriptionObject("sub_x", "cus_unknown", "active", item("si_x", "price_x", "prod_x", 1)))
		subs, err := env.store.Subscriptions(t.Context(), cashier.SubscriptionQuery{StripeID: "sub_x"})
		if err != nil || len(subs) != 0 {
			t.Fatalf("Subscriptions = %v, %v; want none", subs, err)
		}
	})
}

func TestWebhookSubscriptionUpdated(t *testing.T) {
	t.Parallel()
	forEachStore(t, func(t *testing.T, env *webhookEnv) {
		old := env.seed(t, "sub_foo", "main", nil, &cashier.SubscriptionItem{
			StripeID: "si_old", StripeProduct: "prod_bar", StripePrice: "price_bar", Quantity: ptr(int64(1)),
		})
		env.post(t, "customer.subscription.updated", subscriptionObject("sub_foo", testCustomer, "", item("si_bar", "price_foo", "prod_bar", 5)))

		sub := env.subscription(t, "sub_foo")
		if sub.ID != old.ID || sub.Type != "main" || sub.StripeStatus != "active" ||
			*sub.StripePrice != "price_foo" || sub.Quantity == nil || *sub.Quantity != 5 || sub.EndsAt != nil {
			t.Fatalf("subscription = %+v", sub)
		}
		if len(sub.Items) != 1 {
			t.Fatalf("items = %d, want only the new one", len(sub.Items))
		}
		checkItem(t, sub.Items[0], "si_bar", "price_foo", "prod_bar", 5)
		if sub.Items[0].SubscriptionID != old.ID {
			t.Fatalf("item belongs to subscription %d, want %d", sub.Items[0].SubscriptionID, old.ID)
		}
	})
}

func TestWebhookSubscriptionUpdatedCancelAt(t *testing.T) {
	t.Parallel()
	forEachStore(t, func(t *testing.T, env *webhookEnv) {
		env.seed(t, "sub_foo", "main", nil, &cashier.SubscriptionItem{StripeID: "si_1", StripeProduct: "prod_bar", StripePrice: "price_foo", Quantity: ptr(int64(1))})
		cancelAt := time.Now().AddDate(0, 6, 0).Truncate(time.Second)
		obj := subscriptionObject("sub_foo", testCustomer, "", item("si_1", "price_foo", "prod_bar", 5))
		obj["cancel_at"] = cancelAt.Unix()
		env.post(t, "customer.subscription.updated", obj)

		sub := env.subscription(t, "sub_foo")
		if sub.EndsAt == nil || !sub.EndsAt.Equal(cancelAt) || *sub.Quantity != 5 {
			t.Fatalf("ends at %v, quantity %v; want %v, 5", sub.EndsAt, sub.Quantity, cancelAt)
		}
	})
}

func TestWebhookSubscriptionUpdatedCancelAtPeriodEnd(t *testing.T) {
	t.Parallel()
	forEachStore(t, func(t *testing.T, env *webhookEnv) {
		env.seed(t, "sub_foo", "main", nil, &cashier.SubscriptionItem{StripeID: "si_1", StripeProduct: "prod_bar", StripePrice: "price_foo", Quantity: ptr(int64(1))})
		periodEnd := time.Now().AddDate(0, 1, 0).Truncate(time.Second)
		it := item("si_1", "price_foo", "prod_bar", 1)
		it["current_period_end"] = periodEnd.Unix()
		obj := subscriptionObject("sub_foo", testCustomer, "active", it)
		obj["cancel_at_period_end"] = true
		env.post(t, "customer.subscription.updated", obj)

		if sub := env.subscription(t, "sub_foo"); sub.EndsAt == nil || !sub.EndsAt.Equal(periodEnd) {
			t.Fatalf("ends at %v, want the period end %v", sub.EndsAt, periodEnd)
		}

		// An older API version keeps the period end on the subscription.
		delete(it, "current_period_end")
		obj["current_period_end"] = periodEnd.Add(time.Hour).Unix()
		env.post(t, "customer.subscription.updated", obj)
		if sub := env.subscription(t, "sub_foo"); sub.EndsAt == nil || !sub.EndsAt.Equal(periodEnd.Add(time.Hour)) {
			t.Fatalf("ends at %v, want %v", sub.EndsAt, periodEnd.Add(time.Hour))
		}
	})
}

func TestWebhookSubscriptionUpdatedCancelAtPeriodEndOnTrial(t *testing.T) {
	t.Parallel()
	forEachStore(t, func(t *testing.T, env *webhookEnv) {
		trialEnd := time.Now().Add(7 * 24 * time.Hour).Truncate(time.Second)
		env.seed(t, "sub_foo", "main", &trialEnd, &cashier.SubscriptionItem{StripeID: "si_1", StripeProduct: "prod_bar", StripePrice: "price_foo", Quantity: ptr(int64(1))})
		obj := subscriptionObject("sub_foo", testCustomer, "trialing", item("si_1", "price_foo", "prod_bar", 1))
		obj["cancel_at_period_end"] = true
		env.post(t, "customer.subscription.updated", obj)

		if sub := env.subscription(t, "sub_foo"); sub.EndsAt == nil || !sub.EndsAt.Equal(trialEnd) {
			t.Fatalf("ends at %v, want the trial end %v", sub.EndsAt, trialEnd)
		}
	})
}

func TestWebhookSubscriptionUpdatedTrialEnd(t *testing.T) {
	t.Parallel()
	forEachStore(t, func(t *testing.T, env *webhookEnv) {
		trialEnd := time.Now().Add(7 * 24 * time.Hour).Truncate(time.Second)
		env.seed(t, "sub_foo", "main", &trialEnd, &cashier.SubscriptionItem{StripeID: "si_1", StripeProduct: "prod_bar", StripePrice: "price_foo", Quantity: ptr(int64(1))})

		// No trial_end key keeps the trial.
		env.post(t, "customer.subscription.updated", subscriptionObject("sub_foo", testCustomer, "trialing", item("si_1", "price_foo", "prod_bar", 1)))
		if sub := env.subscription(t, "sub_foo"); sub.TrialEndsAt == nil || !sub.TrialEndsAt.Equal(trialEnd) {
			t.Fatalf("trial ends at %v, want %v kept", sub.TrialEndsAt, trialEnd)
		}

		// A null trial_end clears it.
		obj := subscriptionObject("sub_foo", testCustomer, "active", item("si_1", "price_foo", "prod_bar", 1))
		obj["trial_end"] = nil
		env.post(t, "customer.subscription.updated", obj)
		if sub := env.subscription(t, "sub_foo"); sub.TrialEndsAt != nil {
			t.Fatalf("trial ends at %v, want nil", sub.TrialEndsAt)
		}
	})
}

func TestWebhookSubscriptionUpdatedReactivates(t *testing.T) {
	t.Parallel()
	forEachStore(t, func(t *testing.T, env *webhookEnv) {
		env.seed(t, "sub_foo", "main", nil, &cashier.SubscriptionItem{StripeID: "si_1", StripeProduct: "prod_bar", StripePrice: "price_foo", Quantity: ptr(int64(1))})
		sub := env.subscription(t, "sub_foo")
		endsAt := time.Now().Add(24 * time.Hour).Truncate(time.Second)
		sub.EndsAt = &endsAt
		if err := env.store.UpdateSubscription(t.Context(), sub, cashier.SubscriptionUpdate{Fields: []cashier.SubscriptionField{cashier.FieldEndsAt}}); err != nil {
			t.Fatal(err)
		}

		env.post(t, "customer.subscription.updated", subscriptionObject("sub_foo", testCustomer, "", item("si_1", "price_foo", "prod_bar", 1)))
		if sub := env.subscription(t, "sub_foo"); sub.Canceled() {
			t.Fatalf("subscription is still cancelled: ends at %v", sub.EndsAt)
		}
	})
}

func TestWebhookSubscriptionUpdatedWithoutItemsKeepsThem(t *testing.T) {
	t.Parallel()
	forEachStore(t, func(t *testing.T, env *webhookEnv) {
		env.seed(t, "sub_foo", "main", nil, &cashier.SubscriptionItem{StripeID: "si_1", StripeProduct: "prod_bar", StripePrice: "price_foo", Quantity: ptr(int64(3))})
		env.post(t, "customer.subscription.updated", subscriptionObject("sub_foo", testCustomer, "past_due"))

		sub := env.subscription(t, "sub_foo")
		if sub.StripeStatus != "past_due" || *sub.StripePrice != "price_foo" || *sub.Quantity != 3 || len(sub.Items) != 1 {
			t.Fatalf("subscription = %+v with %d items", sub, len(sub.Items))
		}
	})
}

func TestWebhookSubscriptionUpdatedIncompleteExpired(t *testing.T) {
	t.Parallel()
	forEachStore(t, func(t *testing.T, env *webhookEnv) {
		env.seed(t, "sub_foo", "main", nil, &cashier.SubscriptionItem{StripeID: "si_1", StripeProduct: "prod_bar", StripePrice: "price_foo", Quantity: ptr(int64(1))})
		env.post(t, "customer.subscription.updated", subscriptionObject("sub_foo", testCustomer, "incomplete_expired"))
		// A subscription that the store never had is not created.
		env.post(t, "customer.subscription.updated", subscriptionObject("sub_gone", testCustomer, "incomplete_expired"))

		subs, err := env.store.Subscriptions(t.Context(), cashier.SubscriptionQuery{BillableKey: int64(1)})
		if err != nil || len(subs) != 0 {
			t.Fatalf("Subscriptions = %d, %v; want none", len(subs), err)
		}
	})
}

func TestWebhookSubscriptionUpdatedCreatesMissingRow(t *testing.T) {
	t.Parallel()
	forEachStore(t, func(t *testing.T, env *webhookEnv) {
		obj := subscriptionObject("sub_new", testCustomer, "active", item("si_1", "price_foo", "prod_bar", 2))
		obj["metadata"] = map[string]string{"name": "team"}
		env.post(t, "customer.subscription.updated", obj)

		sub := env.subscription(t, "sub_new")
		if sub.Type != "team" || sub.StripeStatus != "active" || *sub.Quantity != 2 || len(sub.Items) != 1 {
			t.Fatalf("subscription = %+v", sub)
		}
	})
}

func TestWebhookSubscriptionMeteredItems(t *testing.T) {
	t.Parallel()
	forEachStore(t, func(t *testing.T, env *webhookEnv) {
		env.fake.AddMeteredPrice("price_metered", "prod_m", "mtr_1", "api_calls")
		metered := map[string]any{
			"id": "si_m",
			"price": map[string]any{
				"id": "price_metered", "product": map[string]any{"id": "prod_m", "object": "product"},
				"recurring": map[string]any{"usage_type": "metered", "meter": "mtr_1"},
			},
		}
		env.post(t, "customer.subscription.created", subscriptionObject("sub_m", testCustomer, "active", metered))

		sub := env.subscription(t, "sub_m")
		it := sub.Items[0]
		if sub.Quantity != nil || it.Quantity != nil || it.StripeProduct != "prod_m" ||
			it.MeterID == nil || *it.MeterID != "mtr_1" || it.MeterEventName == nil || *it.MeterEventName != "api_calls" {
			t.Fatalf("metered item = %+v", it)
		}

		// An update keeps the meter without a new lookup.
		before := len(env.fake.Requests())
		env.post(t, "customer.subscription.updated", subscriptionObject("sub_m", testCustomer, "active", metered))
		if after := len(env.fake.Requests()); after != before {
			t.Fatalf("update sent %d requests to Stripe, want none", after-before)
		}
		if it := env.subscription(t, "sub_m").Items[0]; it.MeterEventName == nil || *it.MeterEventName != "api_calls" || it.ID != sub.Items[0].ID {
			t.Fatalf("item after update = %+v", it)
		}
	})
}

func TestWebhookSubscriptionDeleted(t *testing.T) {
	t.Parallel()
	forEachStore(t, func(t *testing.T, env *webhookEnv) {
		trialEnd := time.Now().Add(24 * time.Hour).Truncate(time.Second)
		env.seed(t, "sub_foo", "main", &trialEnd, &cashier.SubscriptionItem{StripeID: "si_1", StripeProduct: "prod_bar", StripePrice: "price_foo", Quantity: ptr(int64(1))})
		env.seed(t, "sub_other", "other", nil, &cashier.SubscriptionItem{StripeID: "si_2", StripeProduct: "prod_bar", StripePrice: "price_foo", Quantity: ptr(int64(1))})

		env.post(t, "customer.subscription.deleted", map[string]any{"id": "sub_foo", "customer": testCustomer})

		sub := env.subscription(t, "sub_foo")
		if !sub.Canceled() || !sub.Ended() || sub.StripeStatus != "canceled" || sub.TrialEndsAt != nil {
			t.Fatalf("subscription = %+v, want cancelled now without trial", sub)
		}
		if other := env.subscription(t, "sub_other"); other.Canceled() {
			t.Fatalf("another subscription was cancelled")
		}
	})
}

// customerWithCard creates a Stripe customer in the fake with a default card
// and points key 1 at it.
func (env *webhookEnv) customerWithCard(t *testing.T) string {
	t.Helper()
	ctx := t.Context()
	u := &user{ID: 1, Name: "Ada Lovelace", Email: "ada@example.com"}
	cu := env.c.For(u)
	if _, err := cu.CreateAsStripeCustomer(ctx, nil); err != nil {
		t.Fatalf("CreateAsStripeCustomer: %v", err)
	}
	if _, err := cu.UpdateDefaultPaymentMethod(ctx, "pm_card_visa"); err != nil {
		t.Fatalf("UpdateDefaultPaymentMethod: %v", err)
	}
	// Forget the details locally, so the webhook has to write them.
	if err := env.store.SetBillablePaymentMethod(ctx, int64(1), nil, nil); err != nil {
		t.Fatal(err)
	}
	return cu.StripeID()
}

func TestWebhookCustomerUpdated(t *testing.T) {
	t.Parallel()
	for _, typ := range []string{"customer.updated", "payment_method.automatically_updated"} {
		t.Run(typ, func(t *testing.T) {
			t.Parallel()
			forEachStore(t, func(t *testing.T, env *webhookEnv) {
				id := env.customerWithCard(t)
				obj := map[string]any{"id": id, "object": "customer"}
				if typ == "payment_method.automatically_updated" {
					obj = map[string]any{"id": "pm_card_visa", "object": "payment_method", "customer": id}
				}
				env.post(t, typ, obj)

				rec, err := env.store.FindBillableByStripeID(t.Context(), id)
				if err != nil {
					t.Fatal(err)
				}
				if rec.PMType == nil || *rec.PMType != "visa" || rec.PMLastFour == nil || *rec.PMLastFour != "4242" {
					t.Fatalf("payment method = %v %v, want visa 4242", rec.PMType, rec.PMLastFour)
				}
			})
		})
	}
}

func TestWebhookCustomerUpdatedClearsMissingPaymentMethod(t *testing.T) {
	t.Parallel()
	forEachStore(t, func(t *testing.T, env *webhookEnv) {
		u := &user{ID: 1, Name: "Ada Lovelace"}
		if _, err := env.c.For(u).CreateAsStripeCustomer(t.Context(), nil); err != nil {
			t.Fatal(err)
		}
		id := env.c.For(u).StripeID()
		if err := env.store.SetBillablePaymentMethod(t.Context(), int64(1), ptr("visa"), ptr("4242")); err != nil {
			t.Fatal(err)
		}
		env.post(t, "customer.updated", map[string]any{"id": id, "object": "customer"})

		rec, err := env.store.FindBillableByStripeID(t.Context(), id)
		if err != nil || rec.PMType != nil || rec.PMLastFour != nil {
			t.Fatalf("payment method = %+v, %v; want cleared", rec, err)
		}
	})
}

func TestWebhookCustomerDeleted(t *testing.T) {
	t.Parallel()
	forEachStore(t, func(t *testing.T, env *webhookEnv) {
		ctx := t.Context()
		trial := time.Now().Add(24 * time.Hour).Truncate(time.Second)
		if err := env.store.SetBillableTrialEndsAt(ctx, int64(1), &trial); err != nil {
			t.Fatal(err)
		}
		if err := env.store.SetBillablePaymentMethod(ctx, int64(1), ptr("visa"), ptr("4242")); err != nil {
			t.Fatal(err)
		}
		env.seed(t, "sub_foo", "main", &trial, &cashier.SubscriptionItem{StripeID: "si_1", StripeProduct: "prod_bar", StripePrice: "price_foo", Quantity: ptr(int64(1))})

		env.post(t, "customer.deleted", map[string]any{"id": testCustomer, "object": "customer"})

		if sub := env.subscription(t, "sub_foo"); !sub.Canceled() || sub.StripeStatus != "canceled" || sub.TrialEndsAt != nil {
			t.Fatalf("subscription = %+v, want cancelled", sub)
		}
		if _, err := env.store.FindBillableByStripeID(ctx, testCustomer); !errors.Is(err, cashier.ErrBillableNotFound) {
			t.Fatalf("FindBillableByStripeID = %v, want ErrBillableNotFound", err)
		}
		if b := env.billable(t); b != nil {
			t.Fatalf("billable still has a trial: %+v", b)
		}
	})
}

// invoiceWebhookClient returns a client on a fake Stripe that dispatches to
// rec when it is not nil, and a user with a fake Stripe customer.
func invoiceWebhookClient(t *testing.T, rec *recorder) (*cashier.Cashier[*user], *cashiertest.FakeStripe, *user) {
	t.Helper()
	fake := cashiertest.NewFakeStripe()
	cfg := cashier.Config{Secret: "sk_test_fake", WebhookSecret: testWebhookSecret, Backends: fake.Backends()}
	if rec != nil {
		cfg.Dispatch = rec.dispatch
	}
	c, err := cashier.New[*user](cfg, storeWithKey1())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	u := &user{ID: 1, Name: "Ada Lovelace"}
	if _, err := c.For(u).CreateAsStripeCustomer(t.Context(), nil); err != nil {
		t.Fatalf("CreateAsStripeCustomer: %v", err)
	}
	return c, fake, u
}

func TestWebhookPaymentActionRequired(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	rec := &recorder{}
	c, fake, u := invoiceWebhookClient(t, rec)
	cu := c.For(u)
	if _, err := cu.UpdateDefaultPaymentMethod(ctx, "pm_card_threeDSecure2Required"); err != nil {
		t.Fatal(err)
	}
	inv, err := cu.InvoiceFor(ctx, "Consulting", 1000, nil, nil)
	if !errors.Is(err, cashier.ErrIncompletePayment) {
		t.Fatalf("InvoiceFor = %v, want an incomplete payment", err)
	}
	before := len(fake.Requests())

	body := eventPayload(t, "invoice.payment_action_required", map[string]any{"id": inv.Invoice.ID, "customer": cu.StripeID()})
	if err := c.HandleWebhook(ctx, body, sign(body)); err != nil {
		t.Fatalf("HandleWebhook: %v", err)
	}

	var got *cashier.PaymentActionRequired
	for _, e := range rec.all() {
		if p, ok := e.(cashier.PaymentActionRequired); ok {
			got = &p
		}
	}
	if got == nil {
		t.Fatalf("no PaymentActionRequired in %#v", rec.all())
	}
	if got.Payment.RawAmount() != 1000 || !got.Payment.RequiresAction() ||
		!cashier.SameKey(got.Billable.Key, int64(1)) || got.Event.Type != "invoice.payment_action_required" {
		t.Fatalf("event = %+v, payment %+v", got, got.Payment.PaymentIntent)
	}
	reqs := fake.Requests()[before:]
	if len(reqs) != 2 || reqs[0].Path != "/v1/invoices/"+inv.Invoice.ID || reqs[0].Params.Get("expand[0]") != "payments" {
		t.Fatalf("requests = %+v", reqs)
	}
}

func TestWebhookPaymentActionRequiredSkipped(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		obj      func(customer string) map[string]any
		dispatch bool
	}{
		"on-session subscription checkout": {dispatch: true, obj: func(customer string) map[string]any {
			return map[string]any{
				"id": "in_foo", "customer": customer,
				"parent": map[string]any{"type": "subscription_details", "subscription_details": map[string]any{
					"subscription": "sub_foo", "metadata": map[string]any{"is_on_session_checkout": "true"},
				}},
			}
		}},
		"on-session one-time checkout": {dispatch: true, obj: func(customer string) map[string]any {
			return map[string]any{"id": "in_foo", "customer": customer, "metadata": map[string]any{"is_on_session_checkout": "true"}}
		}},
		"no dispatcher": {obj: func(customer string) map[string]any {
			return map[string]any{"id": "in_foo", "customer": customer}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var rec *recorder
			if tt.dispatch {
				rec = &recorder{}
			}
			c, fake, u := invoiceWebhookClient(t, rec)
			before := len(fake.Requests())
			body := eventPayload(t, "invoice.payment_action_required", tt.obj(c.For(u).StripeID()))
			if err := c.HandleWebhook(t.Context(), body, sign(body)); err != nil {
				t.Fatalf("HandleWebhook: %v", err)
			}
			if n := len(fake.Requests()) - before; n != 0 {
				t.Fatalf("%d requests sent", n)
			}
			if rec == nil {
				return
			}
			for _, e := range rec.all() {
				if _, ok := e.(cashier.PaymentActionRequired); ok {
					t.Fatalf("PaymentActionRequired dispatched")
				}
			}
		})
	}
}

func TestWebhookInvoicePaymentSucceeded(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	c, fake, u := invoiceWebhookClient(t, nil)
	fake.AddPrice("price_basic", "prod_app", 1000)
	cu := c.For(u)
	sub, err := cu.NewSubscription("main", "price_basic").
		WithMetadata(map[string]string{"is_on_session_checkout": "true", "plan": "basic"}).
		Create(ctx, "pm_card_visa", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	invoice := func(onSession bool) map[string]any {
		md := map[string]any{"name": "main", "type": "main"}
		if onSession {
			md["is_on_session_checkout"] = "true"
		}
		return map[string]any{
			"id": "in_foo", "customer": cu.StripeID(),
			"parent": map[string]any{"type": "subscription_details", "subscription_details": map[string]any{
				"subscription": sub.StripeID, "metadata": md,
			}},
		}
	}

	before := len(fake.Requests())
	body := eventPayload(t, "invoice.payment_succeeded", invoice(false))
	if err := c.HandleWebhook(ctx, body, sign(body)); err != nil {
		t.Fatalf("HandleWebhook: %v", err)
	}
	if n := len(fake.Requests()) - before; n != 0 {
		t.Fatalf("other invoices sent %d requests", n)
	}

	body = eventPayload(t, "invoice.payment_succeeded", invoice(true))
	if err := c.HandleWebhook(ctx, body, sign(body)); err != nil {
		t.Fatalf("HandleWebhook: %v", err)
	}
	reqs := fake.Requests()[before:]
	if len(reqs) != 1 || len(reqs[0].Params) != 1 || reqs[0].Params.Get("metadata[is_on_session_checkout]") != "" {
		t.Fatalf("requests = %+v", reqs)
	}
	got, _ := fake.Subscription(sub.StripeID)
	if _, ok := got.Metadata["is_on_session_checkout"]; ok || got.Metadata["plan"] != "basic" {
		t.Fatalf("metadata = %v", got.Metadata)
	}
}

func TestUpdateDefaultPaymentMethodFromStripe(t *testing.T) {
	t.Parallel()
	c, _ := cashiertest.New[*user](t, storeWithKey1())
	u := &user{ID: 1, Name: "Ada Lovelace"}
	cu := c.For(u)
	if err := cu.UpdateDefaultPaymentMethodFromStripe(t.Context()); !errors.Is(err, cashier.ErrInvalidCustomer) {
		t.Fatalf("without a customer = %v, want ErrInvalidCustomer", err)
	}
	if _, err := cu.CreateAsStripeCustomer(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := cu.UpdateDefaultPaymentMethod(t.Context(), "pm_card_visa"); err != nil {
		t.Fatal(err)
	}
	u.PMType, u.PMLastFour = nil, nil
	if err := cu.UpdateDefaultPaymentMethodFromStripe(t.Context()); err != nil {
		t.Fatalf("UpdateDefaultPaymentMethodFromStripe: %v", err)
	}
	if u.PMType == nil || *u.PMType != "visa" || *u.PMLastFour != "4242" {
		t.Fatalf("model payment method = %v %v", u.PMType, u.PMLastFour)
	}
}
