package cashiertest

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	cashier "github.com/rezaulhreza/cashier-stripe-go"
)

func ptr[T any](v T) *T { return &v }

// TestStore checks that store follows the [cashier.Store] contract. Call it
// from a test in your own package with an empty store. The addBillable
// function must insert a row with the given key and no billing data; TestStore
// calls it for the keys int64(1) and int64(2).
//
// The rules run as subtests, in order, and share state. A store passes only if
// every rule holds. The subscription rules need an empty subscriptions table,
// and they leave rows behind.
func TestStore(t *testing.T, store cashier.Store, addBillable func(ctx context.Context, key any) error) {
	t.Helper()
	ctx := context.Background()

	for _, key := range []int64{1, 2} {
		if err := addBillable(ctx, key); err != nil {
			t.Fatalf("add billable %d: %v", key, err)
		}
	}

	t.Run("find with an unknown stripe id wraps ErrBillableNotFound", func(t *testing.T) {
		_, err := store.FindBillableByStripeID(ctx, "cus_missing")
		wantNotFound(t, "find cus_missing", err)
	})

	t.Run("set then find returns the row with no other billing data", func(t *testing.T) {
		if err := store.SetBillableStripeID(ctx, int64(1), ptr("cus_1")); err != nil {
			t.Fatalf("set cus_1 on key 1: %v", err)
		}
		got, err := store.FindBillableByStripeID(ctx, "cus_1")
		if err != nil {
			t.Fatalf("find cus_1: %v", err)
		}
		if got == nil {
			t.Fatalf("find cus_1: got a nil record and a nil error")
		}
		if got.Key != int64(1) {
			t.Errorf("Key = %#v, want int64(1)", got.Key)
		}
		if got.StripeID == nil || *got.StripeID != "cus_1" {
			t.Errorf("StripeID = %v, want cus_1", got.StripeID)
		}
		if got.PMType != nil {
			t.Errorf("PMType = %q, want nil", *got.PMType)
		}
		if got.PMLastFour != nil {
			t.Errorf("PMLastFour = %q, want nil", *got.PMLastFour)
		}
		if got.TrialEndsAt != nil {
			t.Errorf("TrialEndsAt = %v, want nil", got.TrialEndsAt)
		}
	})

	t.Run("set on one key leaves the other key untouched", func(t *testing.T) {
		if err := store.SetBillableStripeID(ctx, int64(2), ptr("cus_2")); err != nil {
			t.Fatalf("set cus_2 on key 2: %v", err)
		}
		for _, c := range []struct {
			stripeID string
			wantKey  int64
		}{{"cus_1", 1}, {"cus_2", 2}} {
			got, err := store.FindBillableByStripeID(ctx, c.stripeID)
			if err != nil {
				t.Fatalf("find %s: %v", c.stripeID, err)
			}
			if got == nil {
				t.Fatalf("find %s: got a nil record and a nil error", c.stripeID)
			}
			if got.Key != c.wantKey {
				t.Errorf("find %s: Key = %#v, want int64(%d)", c.stripeID, got.Key, c.wantKey)
			}
		}
	})

	t.Run("set with nil clears the stripe id", func(t *testing.T) {
		if err := store.SetBillableStripeID(ctx, int64(1), nil); err != nil {
			t.Fatalf("clear stripe id on key 1: %v", err)
		}
		_, err := store.FindBillableByStripeID(ctx, "cus_1")
		wantNotFound(t, "find cus_1 after clearing it", err)
	})

	t.Run("set on an unknown key wraps ErrBillableNotFound", func(t *testing.T) {
		wantNotFound(t, "set cus_x on key 99", store.SetBillableStripeID(ctx, int64(99), ptr("cus_x")))
	})

	t.Run("find with an empty stripe id does not match a row without one", func(t *testing.T) {
		_, err := store.FindBillableByStripeID(ctx, "")
		wantNotFound(t, `find ""`, err)
	})

	testBillableColumns(t, store)
	testSubscriptions(t, store)
	testScopes(t, store)
}

// now is the fixed time that the scope rules compare with.
var now = time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)

func testBillableColumns(t *testing.T, store cashier.Store) {
	ctx := context.Background()

	t.Run("payment method details are stored and cleared", func(t *testing.T) {
		if err := store.SetBillableStripeID(ctx, int64(1), ptr("cus_pm")); err != nil {
			t.Fatalf("set cus_pm: %v", err)
		}
		if err := store.SetBillablePaymentMethod(ctx, int64(1), ptr("visa"), ptr("4242")); err != nil {
			t.Fatalf("set payment method: %v", err)
		}
		got := mustFind(t, store, "cus_pm")
		if got.PMType == nil || *got.PMType != "visa" || got.PMLastFour == nil || *got.PMLastFour != "4242" {
			t.Errorf("payment method = %v %v, want visa 4242", got.PMType, got.PMLastFour)
		}
		if err := store.SetBillablePaymentMethod(ctx, int64(1), nil, nil); err != nil {
			t.Fatalf("clear payment method: %v", err)
		}
		got = mustFind(t, store, "cus_pm")
		if got.PMType != nil || got.PMLastFour != nil {
			t.Errorf("payment method after clearing = %v %v, want nil nil", got.PMType, got.PMLastFour)
		}
		wantNotFound(t, "set payment method on key 99", store.SetBillablePaymentMethod(ctx, int64(99), nil, nil))
	})

	t.Run("generic trial end is stored and selected by scope", func(t *testing.T) {
		future, past := now.Add(24*time.Hour), now.Add(-24*time.Hour)
		if err := store.SetBillableTrialEndsAt(ctx, int64(1), &future); err != nil {
			t.Fatalf("set trial end: %v", err)
		}
		if err := store.SetBillableTrialEndsAt(ctx, int64(2), &past); err != nil {
			t.Fatalf("set trial end: %v", err)
		}
		got := mustFind(t, store, "cus_pm")
		if got.TrialEndsAt == nil || !got.TrialEndsAt.Equal(future) {
			t.Errorf("TrialEndsAt = %v, want %v", got.TrialEndsAt, future)
		}
		wantKeys(t, store, cashier.BillableQuery{Scope: cashier.ScopeOnGenericTrial, Now: now}, int64(1))
		wantKeys(t, store, cashier.BillableQuery{Scope: cashier.ScopeExpiredGenericTrial, Now: now}, int64(2))
		for _, key := range []int64{1, 2} {
			if err := store.SetBillableTrialEndsAt(ctx, key, nil); err != nil {
				t.Fatalf("clear trial end: %v", err)
			}
		}
		wantKeys(t, store, cashier.BillableQuery{Scope: cashier.ScopeOnGenericTrial, Now: now})
		wantNotFound(t, "set trial end on key 99", store.SetBillableTrialEndsAt(ctx, int64(99), nil))
	})
}

func testSubscriptions(t *testing.T, store cashier.Store) {
	ctx := context.Background()
	created := now.Add(-time.Hour)
	single := &cashier.Subscription{
		BillableKey: int64(1), Type: "default", StripeID: "sub_single", StripeStatus: "active",
		StripePrice: ptr("price_a"), Quantity: ptr(int64(2)), TrialEndsAt: ptr(now.Add(48 * time.Hour)),
		CreatedAt: &created, UpdatedAt: &created,
		Items: []*cashier.SubscriptionItem{{
			StripeID: "si_a", StripeProduct: "prod_1", StripePrice: "price_a", Quantity: ptr(int64(2)),
			CreatedAt: &created, UpdatedAt: &created,
		}},
	}
	later := created.Add(time.Second)
	multiple := &cashier.Subscription{
		BillableKey: int64(1), Type: "team", StripeID: "sub_multiple", StripeStatus: "active",
		CreatedAt: &later, UpdatedAt: &later,
		Items: []*cashier.SubscriptionItem{
			{StripeID: "si_b", StripeProduct: "prod_1", StripePrice: "price_b", Quantity: ptr(int64(1)), CreatedAt: &later, UpdatedAt: &later},
			{StripeID: "si_c", StripeProduct: "prod_2", StripePrice: "price_metered", MeterID: ptr("mtr_1"), MeterEventName: ptr("api_calls"), CreatedAt: &later, UpdatedAt: &later},
		},
	}

	t.Run("create sets the IDs of the subscription and its items", func(t *testing.T) {
		for _, sub := range []*cashier.Subscription{single, multiple} {
			if err := store.CreateSubscription(ctx, sub); err != nil {
				t.Fatalf("create %s: %v", sub.StripeID, err)
			}
			if sub.ID == 0 {
				t.Errorf("%s: ID not set", sub.StripeID)
			}
			for _, item := range sub.Items {
				if item.ID == 0 || item.SubscriptionID != sub.ID {
					t.Errorf("%s: item %s has ID %d and SubscriptionID %d, want an ID and %d", sub.StripeID, item.StripeID, item.ID, item.SubscriptionID, sub.ID)
				}
			}
		}
	})

	t.Run("a subscription reads back as written", func(t *testing.T) {
		got := mustSubscription(t, store, "sub_single")
		wantSubscription(t, got, single)
		got = mustSubscription(t, store, "sub_multiple")
		wantSubscription(t, got, multiple)
	})

	t.Run("a second subscription with the same stripe id is an error", func(t *testing.T) {
		dup := &cashier.Subscription{BillableKey: int64(2), Type: "default", StripeID: "sub_single", StripeStatus: "active", CreatedAt: &created, UpdatedAt: &created}
		if err := store.CreateSubscription(ctx, dup); err == nil {
			t.Errorf("create a duplicate of sub_single: no error")
		}
	})

	t.Run("subscriptions of one owner come newest first", func(t *testing.T) {
		got, err := store.Subscriptions(ctx, cashier.SubscriptionQuery{BillableKey: int64(1)})
		if err != nil {
			t.Fatalf("Subscriptions: %v", err)
		}
		if ids := stripeIDs(got); !slices.Equal(ids, []string{"sub_multiple", "sub_single"}) {
			t.Errorf("order = %v, want [sub_multiple sub_single]", ids)
		}
		got, err = store.Subscriptions(ctx, cashier.SubscriptionQuery{BillableKey: int64(1), Type: "team"})
		if err != nil {
			t.Fatalf("Subscriptions: %v", err)
		}
		if ids := stripeIDs(got); !slices.Equal(ids, []string{"sub_multiple"}) {
			t.Errorf("type team = %v, want [sub_multiple]", ids)
		}
	})

	t.Run("update writes only the named columns", func(t *testing.T) {
		updated := now
		single.StripeStatus = "past_due"
		single.Quantity = ptr(int64(3))
		single.EndsAt = ptr(now.Add(24 * time.Hour))
		single.TrialEndsAt = nil
		single.StripePrice = ptr("price_ignored")
		single.UpdatedAt = &updated
		err := store.UpdateSubscription(ctx, single, cashier.SubscriptionUpdate{Fields: []cashier.SubscriptionField{
			cashier.FieldStripeStatus, cashier.FieldQuantity, cashier.FieldEndsAt, cashier.FieldTrialEndsAt,
		}})
		if err != nil {
			t.Fatalf("update: %v", err)
		}
		single.StripePrice = ptr("price_a") // not named, so not written
		wantSubscription(t, mustSubscription(t, store, "sub_single"), single)
		wantSubscriptionNotFound(t, "update an unknown ID", store.UpdateSubscription(ctx, &cashier.Subscription{ID: 1 << 40}, cashier.SubscriptionUpdate{}))
	})

	t.Run("update with items updates, inserts and deletes items", func(t *testing.T) {
		item := single.Items[0]
		firstID := item.ID
		item.Quantity = ptr(int64(4))
		item.StripePrice = "price_a2"
		added := &cashier.SubscriptionItem{StripeID: "si_d", StripeProduct: "prod_2", StripePrice: "price_d", CreatedAt: &created, UpdatedAt: &created}
		single.Items = append(single.Items, added)
		single.StripePrice, single.Quantity = nil, nil
		err := store.UpdateSubscription(ctx, single, cashier.SubscriptionUpdate{
			Fields: []cashier.SubscriptionField{cashier.FieldStripePrice, cashier.FieldQuantity}, Items: true,
		})
		if err != nil {
			t.Fatalf("update with items: %v", err)
		}
		if item.ID != firstID || added.ID == 0 || added.SubscriptionID != single.ID {
			t.Errorf("item IDs: kept %d (want %d), added %d with subscription %d", item.ID, firstID, added.ID, added.SubscriptionID)
		}
		wantSubscription(t, mustSubscription(t, store, "sub_single"), single)

		single.Items = single.Items[1:]
		if err := store.UpdateSubscription(ctx, single, cashier.SubscriptionUpdate{Items: true}); err != nil {
			t.Fatalf("update with one item removed: %v", err)
		}
		wantSubscription(t, mustSubscription(t, store, "sub_single"), single)
		wantSubscription(t, mustSubscription(t, store, "sub_multiple"), multiple)
	})

	t.Run("an item of another subscription is an error and changes nothing", func(t *testing.T) {
		before := mustSubscription(t, store, "sub_single")
		stolen := &cashier.SubscriptionItem{StripeID: "si_b", StripeProduct: "prod_1", StripePrice: "price_b", CreatedAt: &created, UpdatedAt: &created}
		attempt := *single
		attempt.StripeStatus = "canceled"
		attempt.Items = append(slices.Clone(single.Items), stolen)
		err := store.UpdateSubscription(ctx, &attempt, cashier.SubscriptionUpdate{Fields: []cashier.SubscriptionField{cashier.FieldStripeStatus}, Items: true})
		if err == nil {
			t.Fatal("update with an item of another subscription: no error")
		}
		wantSubscription(t, mustSubscription(t, store, "sub_single"), before)
		wantSubscription(t, mustSubscription(t, store, "sub_multiple"), multiple)
	})

	t.Run("delete removes the subscription and its items", func(t *testing.T) {
		if err := store.DeleteSubscription(ctx, single.ID); err != nil {
			t.Fatalf("delete: %v", err)
		}
		got, err := store.Subscriptions(ctx, cashier.SubscriptionQuery{StripeID: "sub_single"})
		if err != nil || len(got) != 0 {
			t.Errorf("after delete: %d subscriptions, error %v; want none", len(got), err)
		}
		again := &cashier.SubscriptionItem{StripeID: "si_d", StripeProduct: "prod_2", StripePrice: "price_d", CreatedAt: &created, UpdatedAt: &created}
		multiple.Items = append(multiple.Items, again)
		if err := store.UpdateSubscription(ctx, multiple, cashier.SubscriptionUpdate{Items: true}); err != nil {
			t.Errorf("reuse the Stripe ID of a deleted item: %v", err)
		}
		wantSubscription(t, mustSubscription(t, store, "sub_multiple"), multiple)
		wantSubscriptionNotFound(t, "delete an unknown ID", store.DeleteSubscription(ctx, single.ID))
	})
}

func testScopes(t *testing.T, store cashier.Store) {
	ctx := context.Background()
	day := 24 * time.Hour
	fixtures := []*cashier.Subscription{
		{StripeID: "sub_active", StripeStatus: "active"},
		{StripeID: "sub_trial", StripeStatus: "trialing", TrialEndsAt: ptr(now.Add(day))},
		{StripeID: "sub_expired_trial", StripeStatus: "active", TrialEndsAt: ptr(now.Add(-day))},
		{StripeID: "sub_grace", StripeStatus: "active", EndsAt: ptr(now.Add(day))},
		{StripeID: "sub_ended", StripeStatus: "canceled", EndsAt: ptr(now.Add(-day))},
		{StripeID: "sub_incomplete", StripeStatus: "incomplete"},
		{StripeID: "sub_past_due", StripeStatus: "past_due"},
		{StripeID: "sub_expired", StripeStatus: "incomplete_expired"},
	}
	for i, sub := range fixtures {
		created := now.Add(time.Duration(-i) * time.Minute)
		sub.BillableKey, sub.Type, sub.CreatedAt, sub.UpdatedAt = int64(2), "scoped", &created, &created
		if err := store.CreateSubscription(ctx, sub); err != nil {
			t.Fatalf("create %s: %v", sub.StripeID, err)
		}
	}
	all := stripeIDs(fixtures)
	except := func(id string) []string {
		return slices.DeleteFunc(slices.Clone(all), func(s string) bool { return s == id })
	}
	tests := []struct {
		name   string
		q      cashier.SubscriptionQuery
		wantID []string
	}{
		{"active", cashier.SubscriptionQuery{Scopes: []cashier.SubscriptionScope{cashier.ScopeActive}},
			[]string{"sub_active", "sub_trial", "sub_expired_trial", "sub_grace"}},
		{"active, keeping past due and incomplete", cashier.SubscriptionQuery{Scopes: []cashier.SubscriptionScope{cashier.ScopeActive}, KeepPastDueActive: true, KeepIncompleteActive: true},
			[]string{"sub_active", "sub_trial", "sub_expired_trial", "sub_grace", "sub_incomplete", "sub_past_due"}},
		{"incomplete", cashier.SubscriptionQuery{Scopes: []cashier.SubscriptionScope{cashier.ScopeIncomplete}}, []string{"sub_incomplete"}},
		{"past due", cashier.SubscriptionQuery{Scopes: []cashier.SubscriptionScope{cashier.ScopePastDue}}, []string{"sub_past_due"}},
		{"recurring", cashier.SubscriptionQuery{Scopes: []cashier.SubscriptionScope{cashier.ScopeRecurring}},
			[]string{"sub_active", "sub_expired_trial", "sub_incomplete", "sub_past_due", "sub_expired"}},
		{"canceled", cashier.SubscriptionQuery{Scopes: []cashier.SubscriptionScope{cashier.ScopeCanceled}}, []string{"sub_grace", "sub_ended"}},
		{"not canceled", cashier.SubscriptionQuery{Scopes: []cashier.SubscriptionScope{cashier.ScopeNotCanceled}},
			[]string{"sub_active", "sub_trial", "sub_expired_trial", "sub_incomplete", "sub_past_due", "sub_expired"}},
		{"ended", cashier.SubscriptionQuery{Scopes: []cashier.SubscriptionScope{cashier.ScopeEnded}}, []string{"sub_ended"}},
		{"on trial", cashier.SubscriptionQuery{Scopes: []cashier.SubscriptionScope{cashier.ScopeOnTrial}}, []string{"sub_trial"}},
		{"expired trial", cashier.SubscriptionQuery{Scopes: []cashier.SubscriptionScope{cashier.ScopeExpiredTrial}}, []string{"sub_expired_trial"}},
		{"not on trial", cashier.SubscriptionQuery{Scopes: []cashier.SubscriptionScope{cashier.ScopeNotOnTrial}}, except("sub_trial")},
		{"on grace period", cashier.SubscriptionQuery{Scopes: []cashier.SubscriptionScope{cashier.ScopeOnGracePeriod}}, []string{"sub_grace"}},
		{"not on grace period", cashier.SubscriptionQuery{Scopes: []cashier.SubscriptionScope{cashier.ScopeNotOnGracePeriod}}, except("sub_grace")},
		{"two scopes", cashier.SubscriptionQuery{Scopes: []cashier.SubscriptionScope{cashier.ScopeCanceled, cashier.ScopeOnGracePeriod}}, []string{"sub_grace"}},
		{"no scopes", cashier.SubscriptionQuery{}, all},
	}
	for _, tt := range tests {
		t.Run("scope "+tt.name, func(t *testing.T) {
			tt.q.BillableKey, tt.q.Type, tt.q.Now = int64(2), "scoped", now
			got, err := store.Subscriptions(ctx, tt.q)
			if err != nil {
				t.Fatalf("Subscriptions: %v", err)
			}
			if ids := stripeIDs(got); !slices.Equal(ids, tt.wantID) {
				t.Errorf("got %v, want %v", ids, tt.wantID)
			}
			for _, sub := range got {
				if !tt.q.Matches(sub) {
					t.Errorf("%s is returned, but the query does not match it", sub.StripeID)
				}
			}
		})
	}
}

func mustFind(t *testing.T, store cashier.Store, stripeID string) *cashier.BillableRecord {
	t.Helper()
	got, err := store.FindBillableByStripeID(context.Background(), stripeID)
	if err != nil || got == nil {
		t.Fatalf("find %s: %v", stripeID, err)
	}
	return got
}

func mustSubscription(t *testing.T, store cashier.Store, stripeID string) *cashier.Subscription {
	t.Helper()
	got, err := store.Subscriptions(context.Background(), cashier.SubscriptionQuery{StripeID: stripeID})
	if err != nil {
		t.Fatalf("Subscriptions for %s: %v", stripeID, err)
	}
	if len(got) != 1 {
		t.Fatalf("Subscriptions for %s: %d results, want 1", stripeID, len(got))
	}
	return got[0]
}

func wantKeys(t *testing.T, store cashier.Store, q cashier.BillableQuery, want ...any) {
	t.Helper()
	got, err := store.Billables(context.Background(), q)
	if err != nil {
		t.Fatalf("Billables: %v", err)
	}
	var keys []any
	for _, rec := range got {
		keys = append(keys, rec.Key)
	}
	if len(keys) != len(want) || (len(want) == 1 && !cashier.SameKey(keys[0], want[0])) {
		t.Errorf("Billables(scope %d) keys = %v, want %v", q.Scope, keys, want)
	}
}

func wantSubscription(t *testing.T, got, want *cashier.Subscription) {
	t.Helper()
	if got.ID != want.ID || !cashier.SameKey(got.BillableKey, want.BillableKey) || got.Type != want.Type ||
		got.StripeID != want.StripeID || got.StripeStatus != want.StripeStatus ||
		!equalPtr(got.StripePrice, want.StripePrice) || !equalPtr(got.Quantity, want.Quantity) ||
		!equalTime(got.TrialEndsAt, want.TrialEndsAt) || !equalTime(got.EndsAt, want.EndsAt) ||
		!equalTime(got.CreatedAt, want.CreatedAt) || !equalTime(got.UpdatedAt, want.UpdatedAt) {
		t.Errorf("subscription %s:\n got %s\nwant %s", want.StripeID, describe(got), describe(want))
	}
	if len(got.Items) != len(want.Items) {
		t.Errorf("subscription %s: %d items, want %d", want.StripeID, len(got.Items), len(want.Items))
		return
	}
	for i, w := range want.Items {
		g := got.Items[i]
		if g.ID != w.ID || g.SubscriptionID != w.SubscriptionID || g.StripeID != w.StripeID ||
			g.StripeProduct != w.StripeProduct || g.StripePrice != w.StripePrice ||
			!equalPtr(g.Quantity, w.Quantity) || !equalPtr(g.MeterID, w.MeterID) ||
			!equalPtr(g.MeterEventName, w.MeterEventName) {
			t.Errorf("item %d of %s: got %+v, want %+v", i, want.StripeID, *g, *w)
		}
	}
}

func describe(s *cashier.Subscription) string {
	return fmt.Sprintf("id=%d key=%v type=%s status=%s price=%v qty=%v trial=%v ends=%v created=%v updated=%v",
		s.ID, s.BillableKey, s.Type, s.StripeStatus, deref(s.StripePrice), deref(s.Quantity),
		deref(s.TrialEndsAt), deref(s.EndsAt), deref(s.CreatedAt), deref(s.UpdatedAt))
}

func deref[T any](p *T) any {
	if p == nil {
		return nil
	}
	return *p
}

func equalPtr[T comparable](a, b *T) bool {
	return (a == nil && b == nil) || (a != nil && b != nil && *a == *b)
}

func equalTime(a, b *time.Time) bool {
	return (a == nil && b == nil) || (a != nil && b != nil && a.Equal(*b))
}

func stripeIDs(subs []*cashier.Subscription) []string {
	out := make([]string, len(subs))
	for i, s := range subs {
		out[i] = s.StripeID
	}
	return out
}

func wantSubscriptionNotFound(t *testing.T, op string, err error) {
	t.Helper()
	if !errors.Is(err, cashier.ErrSubscriptionNotFound) {
		t.Errorf("%s: error = %v, want one that wraps cashier.ErrSubscriptionNotFound", op, err)
	}
}

func wantNotFound(t *testing.T, op string, err error) {
	t.Helper()
	if !errors.Is(err, cashier.ErrBillableNotFound) {
		t.Errorf("%s: error = %v, want one that wraps cashier.ErrBillableNotFound", op, err)
	}
}
