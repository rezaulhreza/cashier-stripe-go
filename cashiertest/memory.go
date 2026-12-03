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
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"
	"sync"
	"time"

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
	mu      sync.Mutex
	rows    map[any]*cashier.Billable
	subs    []*cashier.Subscription // without items
	items   []*cashier.SubscriptionItem
	subSeq  int64
	itemSeq int64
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

// SetBillablePaymentMethod implements [cashier.Store].
func (s *MemoryStore) SetBillablePaymentMethod(_ context.Context, key any, pmType, pmLastFour *string) error {
	key = normaliseKey(key)
	s.mu.Lock()
	defer s.mu.Unlock()
	row, ok := s.rows[key]
	if !ok {
		return fmt.Errorf("cashiertest: key %v: %w", key, cashier.ErrBillableNotFound)
	}
	row.PMType, row.PMLastFour = cloneString(pmType), cloneString(pmLastFour)
	return nil
}

// SetBillableTrialEndsAt implements [cashier.Store].
func (s *MemoryStore) SetBillableTrialEndsAt(_ context.Context, key any, trialEndsAt *time.Time) error {
	key = normaliseKey(key)
	s.mu.Lock()
	defer s.mu.Unlock()
	row, ok := s.rows[key]
	if !ok {
		return fmt.Errorf("cashiertest: key %v: %w", key, cashier.ErrBillableNotFound)
	}
	row.TrialEndsAt = cloneTime(trialEndsAt)
	return nil
}

// Billables implements [cashier.Store]. The records come in no fixed order.
func (s *MemoryStore) Billables(_ context.Context, q cashier.BillableQuery) ([]*cashier.BillableRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*cashier.BillableRecord
	for key, row := range s.rows {
		if q.Matches(row) {
			out = append(out, &cashier.BillableRecord{Key: key, Billable: cloneBillable(row)})
		}
	}
	return out, nil
}

// Subscriptions implements [cashier.Store].
func (s *MemoryStore) Subscriptions(_ context.Context, q cashier.SubscriptionQuery) ([]*cashier.Subscription, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*cashier.Subscription
	for _, sub := range s.subs {
		c := s.withItems(sub)
		if q.Matches(c) {
			out = append(out, c)
		}
	}
	slices.SortFunc(out, func(a, b *cashier.Subscription) int {
		if c := compareTime(b.CreatedAt, a.CreatedAt); c != 0 {
			return c
		}
		return cmp.Compare(b.ID, a.ID)
	})
	return out, nil
}

// CreateSubscription implements [cashier.Store].
func (s *MemoryStore) CreateSubscription(_ context.Context, sub *cashier.Subscription) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, other := range s.subs {
		if other.StripeID == sub.StripeID {
			return fmt.Errorf("cashiertest: subscription %s already exists", sub.StripeID)
		}
	}
	for _, item := range sub.Items {
		if s.itemIndex(item.StripeID) >= 0 {
			return fmt.Errorf("cashiertest: subscription item %s already exists", item.StripeID)
		}
	}
	s.subSeq++
	sub.ID = s.subSeq
	row := cloneSubscription(sub)
	row.BillableKey = normaliseKey(row.BillableKey)
	row.Items = nil
	s.subs = append(s.subs, row)
	for _, item := range sub.Items {
		s.itemSeq++
		item.ID, item.SubscriptionID = s.itemSeq, sub.ID
		s.items = append(s.items, cloneItem(item))
	}
	return nil
}

// UpdateSubscription implements [cashier.Store].
func (s *MemoryStore) UpdateSubscription(_ context.Context, sub *cashier.Subscription) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.subIndex(sub.ID)
	if i < 0 {
		return fmt.Errorf("cashiertest: subscription %d: %w", sub.ID, cashier.ErrSubscriptionNotFound)
	}
	row := s.subs[i]
	row.StripeStatus = sub.StripeStatus
	row.StripePrice = cloneString(sub.StripePrice)
	row.Quantity = cloneInt(sub.Quantity)
	row.TrialEndsAt = cloneTime(sub.TrialEndsAt)
	row.EndsAt = cloneTime(sub.EndsAt)
	row.UpdatedAt = cloneTime(sub.UpdatedAt)
	return nil
}

// DeleteSubscription implements [cashier.Store].
func (s *MemoryStore) DeleteSubscription(_ context.Context, id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.subIndex(id)
	if i < 0 {
		return fmt.Errorf("cashiertest: subscription %d: %w", id, cashier.ErrSubscriptionNotFound)
	}
	s.subs = slices.Delete(s.subs, i, i+1)
	s.items = slices.DeleteFunc(s.items, func(item *cashier.SubscriptionItem) bool { return item.SubscriptionID == id })
	return nil
}

// SaveSubscriptionItem implements [cashier.Store].
func (s *MemoryStore) SaveSubscriptionItem(_ context.Context, item *cashier.SubscriptionItem) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.subIndex(item.SubscriptionID) < 0 {
		return fmt.Errorf("cashiertest: subscription %d: %w", item.SubscriptionID, cashier.ErrSubscriptionNotFound)
	}
	if i := s.itemIndex(item.StripeID); i >= 0 {
		row := s.items[i]
		item.ID = row.ID
		if row.SubscriptionID != item.SubscriptionID {
			return fmt.Errorf("cashiertest: subscription item %s belongs to another subscription", item.StripeID)
		}
		created := row.CreatedAt
		s.items[i] = cloneItem(item)
		s.items[i].CreatedAt = created
		return nil
	}
	s.itemSeq++
	item.ID = s.itemSeq
	s.items = append(s.items, cloneItem(item))
	return nil
}

// DeleteSubscriptionItemsExcept implements [cashier.Store].
func (s *MemoryStore) DeleteSubscriptionItemsExcept(_ context.Context, subscriptionID int64, keep []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.subIndex(subscriptionID) < 0 {
		return fmt.Errorf("cashiertest: subscription %d: %w", subscriptionID, cashier.ErrSubscriptionNotFound)
	}
	s.items = slices.DeleteFunc(s.items, func(item *cashier.SubscriptionItem) bool {
		return item.SubscriptionID == subscriptionID && !slices.Contains(keep, item.StripeID)
	})
	return nil
}

func (s *MemoryStore) subIndex(id int64) int {
	return slices.IndexFunc(s.subs, func(sub *cashier.Subscription) bool { return sub.ID == id })
}

func (s *MemoryStore) itemIndex(stripeID string) int {
	return slices.IndexFunc(s.items, func(item *cashier.SubscriptionItem) bool { return item.StripeID == stripeID })
}

// withItems returns a copy of sub with copies of its items, ordered by ID.
func (s *MemoryStore) withItems(sub *cashier.Subscription) *cashier.Subscription {
	c := cloneSubscription(sub)
	for _, item := range s.items {
		if item.SubscriptionID == sub.ID {
			c.Items = append(c.Items, cloneItem(item))
		}
	}
	slices.SortFunc(c.Items, func(a, b *cashier.SubscriptionItem) int { return cmp.Compare(a.ID, b.ID) })
	return c
}

// cloneSubscription copies the stored fields of sub, without items.
func cloneSubscription(sub *cashier.Subscription) *cashier.Subscription {
	return &cashier.Subscription{
		ID:           sub.ID,
		BillableKey:  sub.BillableKey,
		Type:         sub.Type,
		StripeID:     sub.StripeID,
		StripeStatus: sub.StripeStatus,
		StripePrice:  cloneString(sub.StripePrice),
		Quantity:     cloneInt(sub.Quantity),
		TrialEndsAt:  cloneTime(sub.TrialEndsAt),
		EndsAt:       cloneTime(sub.EndsAt),
		CreatedAt:    cloneTime(sub.CreatedAt),
		UpdatedAt:    cloneTime(sub.UpdatedAt),
	}
}

func cloneItem(item *cashier.SubscriptionItem) *cashier.SubscriptionItem {
	return &cashier.SubscriptionItem{
		ID:             item.ID,
		SubscriptionID: item.SubscriptionID,
		StripeID:       item.StripeID,
		StripeProduct:  item.StripeProduct,
		StripePrice:    item.StripePrice,
		Quantity:       cloneInt(item.Quantity),
		MeterID:        cloneString(item.MeterID),
		MeterEventName: cloneString(item.MeterEventName),
		CreatedAt:      cloneTime(item.CreatedAt),
		UpdatedAt:      cloneTime(item.UpdatedAt),
	}
}

func cloneString(v *string) *string {
	if v == nil {
		return nil
	}
	c := *v
	return &c
}

func cloneInt(v *int64) *int64 {
	if v == nil {
		return nil
	}
	c := *v
	return &c
}

func cloneTime(v *time.Time) *time.Time {
	if v == nil {
		return nil
	}
	c := *v
	return &c
}

// compareTime orders nil before every time.
func compareTime(a, b *time.Time) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return -1
	case b == nil:
		return 1
	}
	return a.Compare(*b)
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
	return cashier.Billable{
		StripeID:    cloneString(b.StripeID),
		PMType:      cloneString(b.PMType),
		PMLastFour:  cloneString(b.PMLastFour),
		TrialEndsAt: cloneTime(b.TrialEndsAt),
	}
}
