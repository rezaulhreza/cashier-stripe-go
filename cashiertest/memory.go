// Package cashiertest holds test helpers for code that uses the cashier
// package.
//
// [New] builds a client on a [FakeStripe], an in-process Stripe API, so that
// tests of your application never call Stripe. [NewCashier] builds a client
// that sends its requests to a test HTTP server instead. [MemoryStore] is an
// in-memory [cashier.Store]. [TestStore] checks that any Store implementation
// follows the Store contract.
package cashiertest

import (
	"context"
	"fmt"
	"math"
	"sync"

	cashier "github.com/rezaulhreza/cashier-stripe-go"
)

// MemoryStore is a [cashier.Store] that keeps its rows in memory. Use it in
// tests. It is safe for concurrent use.
//
// Keys compare with ==, so a key must be comparable. Integer keys of any
// size are held and returned as int64, as the other stores do, so
// AddBillable(1) is found as int64(1). Strings and other comparable types are
// held as given. MemoryStore returns copies, so callers cannot change a stored
// record through a value that the store returned.
type MemoryStore struct {
	mu   sync.Mutex
	rows map[any]*cashier.Billable
}

var _ cashier.Store = (*MemoryStore)(nil)

// NewMemoryStore returns an empty MemoryStore.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{rows: make(map[any]*cashier.Billable)}
}

// AddBillable adds a row with the given key and no billing data. It does
// nothing if the key already exists.
func (s *MemoryStore) AddBillable(key any) {
	key = normaliseKey(key)
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.rows[key]; !ok {
		s.rows[key] = &cashier.Billable{}
	}
}

// FindBillableByStripeID implements [cashier.Store].
func (s *MemoryStore) FindBillableByStripeID(_ context.Context, stripeID string) (*cashier.BillableRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for key, row := range s.rows {
		if row.StripeID != nil && *row.StripeID == stripeID {
			return &cashier.BillableRecord{Key: key, Billable: cloneBillable(row)}, nil
		}
	}
	return nil, fmt.Errorf("cashiertest: stripe id %q: %w", stripeID, cashier.ErrBillableNotFound)
}

// SetBillableStripeID implements [cashier.Store].
func (s *MemoryStore) SetBillableStripeID(_ context.Context, key any, stripeID *string) error {
	key = normaliseKey(key)
	s.mu.Lock()
	defer s.mu.Unlock()
	row, ok := s.rows[key]
	if !ok {
		return fmt.Errorf("cashiertest: key %v: %w", key, cashier.ErrBillableNotFound)
	}
	if stripeID == nil {
		row.StripeID = nil
		return nil
	}
	id := *stripeID
	row.StripeID = &id
	return nil
}

// normaliseKey turns every integer type into int64, so that the same row is
// found whichever integer type the caller uses. A value that does not fit in
// an int64, and any other type, stays as given.
func normaliseKey(key any) any {
	switch v := key.(type) {
	case int:
		return int64(v)
	case int8:
		return int64(v)
	case int16:
		return int64(v)
	case int32:
		return int64(v)
	case uint:
		if uint64(v) <= math.MaxInt64 {
			return int64(v)
		}
	case uint8:
		return int64(v)
	case uint16:
		return int64(v)
	case uint32:
		return int64(v)
	case uint64:
		if v <= math.MaxInt64 {
			return int64(v)
		}
	}
	return key
}

func cloneBillable(b *cashier.Billable) cashier.Billable {
	c := *b
	if b.StripeID != nil {
		v := *b.StripeID
		c.StripeID = &v
	}
	if b.PMType != nil {
		v := *b.PMType
		c.PMType = &v
	}
	if b.PMLastFour != nil {
		v := *b.PMLastFour
		c.PMLastFour = &v
	}
	if b.TrialEndsAt != nil {
		v := *b.TrialEndsAt
		c.TrialEndsAt = &v
	}
	return c
}
