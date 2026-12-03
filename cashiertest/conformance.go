package cashiertest

import (
	"context"
	"errors"
	"testing"

	cashier "github.com/rezaulhreza/cashier-stripe-go"
)

func ptr[T any](v T) *T { return &v }

// TestStore checks that store follows the [cashier.Store] contract. Call it
// from a test in your own package with an empty store. The addBillable
// function must insert a row with the given key and no billing data; TestStore
// calls it for the keys int64(1) and int64(2).
//
// The rules run as subtests, in order, and share state. A store passes only if
// every rule holds.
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
}

func wantNotFound(t *testing.T, op string, err error) {
	t.Helper()
	if !errors.Is(err, cashier.ErrBillableNotFound) {
		t.Errorf("%s: error = %v, want one that wraps cashier.ErrBillableNotFound", op, err)
	}
}
