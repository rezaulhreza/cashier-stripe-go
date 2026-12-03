package cashiertest_test

import (
	"context"
	"errors"
	"math"
	"sync"
	"testing"

	cashier "github.com/rezaulhreza/cashier-stripe-go"
	"github.com/rezaulhreza/cashier-stripe-go/cashiertest"
)

func TestMemoryStorePassesConformance(t *testing.T) {
	t.Parallel()

	s := cashiertest.NewMemoryStore()
	cashiertest.TestStore(t, s, func(_ context.Context, key any) error {
		s.AddBillable(key)
		return nil
	})
}

func TestMemoryStoreReturnsCopies(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := cashiertest.NewMemoryStore()
	s.AddBillable("user_1")
	id := "cus_1"
	if err := s.SetBillableStripeID(ctx, "user_1", &id); err != nil {
		t.Fatal(err)
	}
	// The caller's own pointer must not alias the stored value either.
	id = "cus_changed"

	got, err := s.FindBillableByStripeID(ctx, "cus_1")
	if err != nil {
		t.Fatalf("find cus_1: %v", err)
	}
	*got.StripeID = "cus_tampered"
	got.Key = "other"

	again, err := s.FindBillableByStripeID(ctx, "cus_1")
	if err != nil {
		t.Fatalf("find cus_1 after the caller changed a copy: %v", err)
	}
	if again.Key != "user_1" || *again.StripeID != "cus_1" {
		t.Errorf("stored record = %v %q, want user_1 cus_1", again.Key, *again.StripeID)
	}
}

func TestMemoryStoreNormalisesKeys(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		key  any
		want any
	}{
		{"int", 1, int64(1)},
		{"int32", int32(1), int64(1)},
		{"uint8", uint8(1), int64(1)},
		{"int64", int64(1), int64(1)},
		{"uint64 too large for int64", uint64(math.MaxUint64), uint64(math.MaxUint64)},
		{"string", "user_1", "user_1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			s := cashiertest.NewMemoryStore()
			s.AddBillable(tt.key)
			id := "cus_1"
			if err := s.SetBillableStripeID(ctx, tt.key, &id); err != nil {
				t.Fatalf("set on key %#v: %v", tt.key, err)
			}
			got, err := s.FindBillableByStripeID(ctx, "cus_1")
			if err != nil {
				t.Fatalf("find cus_1: %v", err)
			}
			if got.Key != tt.want {
				t.Errorf("Key = %#v, want %#v", got.Key, tt.want)
			}
		})
	}

	t.Run("another integer type finds the same row", func(t *testing.T) {
		t.Parallel()

		s := cashiertest.NewMemoryStore()
		s.AddBillable(1)
		id := "cus_1"
		if err := s.SetBillableStripeID(context.Background(), int64(1), &id); err != nil {
			t.Errorf("set on int64(1) after AddBillable(1): %v", err)
		}
	})
}

func TestMemoryStoreConcurrentUse(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := cashiertest.NewMemoryStore()
	s.AddBillable(int64(1))

	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			id := "cus_1"
			for range 100 {
				if err := s.SetBillableStripeID(ctx, int64(1), &id); err != nil {
					t.Errorf("set: %v", err)
					return
				}
				if _, err := s.FindBillableByStripeID(ctx, "cus_1"); err != nil && !errors.Is(err, cashier.ErrBillableNotFound) {
					t.Errorf("find: %v", err)
					return
				}
				s.AddBillable(int64(2))
			}
		}()
	}
	wg.Wait()
}
