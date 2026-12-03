package cashier

import (
	"math"
	"reflect"
	"time"
)

// SubscriptionScope selects subscriptions by their state at a point in time.
// A [SubscriptionQuery] combines scopes with "and".
type SubscriptionScope int

// The scopes. Each one keeps the subscriptions for which the method of the
// same name on [Subscription] reports true at the query's Now.
const (
	// ScopeActive keeps active subscriptions. The query's Keep fields decide
	// whether incomplete and past-due subscriptions count.
	ScopeActive SubscriptionScope = iota + 1
	ScopeIncomplete
	ScopePastDue
	// ScopeRecurring keeps subscriptions that are neither on trial nor
	// cancelled.
	ScopeRecurring
	ScopeCanceled
	ScopeNotCanceled
	ScopeEnded
	ScopeOnTrial
	ScopeExpiredTrial
	ScopeNotOnTrial
	ScopeOnGracePeriod
	ScopeNotOnGracePeriod
)

// SubscriptionQuery selects subscriptions in a [Store]. Zero fields do not
// filter. [Cashier.Subscriptions] fills Now and the Keep fields from the
// clock and the [Config]; a store reads them as given.
type SubscriptionQuery struct {
	// BillableKey keeps the subscriptions of one owner.
	BillableKey any
	// Type keeps the subscriptions of one type, such as "default".
	Type string
	// StripeID keeps the subscription with this Stripe ID.
	StripeID string
	// Scopes keeps the subscriptions that match every scope.
	Scopes []SubscriptionScope
	// Now is the time that the scopes compare with.
	Now time.Time
	// KeepPastDueActive and KeepIncompleteActive make ScopeActive keep
	// past-due and incomplete subscriptions.
	KeepPastDueActive    bool
	KeepIncompleteActive bool
}

// Matches reports whether s meets every condition of q. Stores that filter in
// memory use it; SQL stores must select the same rows.
func (q SubscriptionQuery) Matches(s *Subscription) bool {
	if q.BillableKey != nil && !SameKey(q.BillableKey, s.BillableKey) {
		return false
	}
	if q.Type != "" && s.Type != q.Type {
		return false
	}
	if q.StripeID != "" && s.StripeID != q.StripeID {
		return false
	}
	for _, scope := range q.Scopes {
		if !q.matchesScope(scope, s) {
			return false
		}
	}
	return true
}

func (q SubscriptionQuery) matchesScope(scope SubscriptionScope, s *Subscription) bool {
	now := q.Now
	switch scope {
	case ScopeActive:
		return activeStatus(s, now, q.KeepPastDueActive, q.KeepIncompleteActive)
	case ScopeIncomplete:
		return s.Incomplete()
	case ScopePastDue:
		return s.PastDue()
	case ScopeRecurring:
		return !s.onTrialAt(now) && !s.Canceled()
	case ScopeCanceled:
		return s.Canceled()
	case ScopeNotCanceled:
		return !s.Canceled()
	case ScopeEnded:
		return s.endedAt(now)
	case ScopeOnTrial:
		return s.onTrialAt(now)
	case ScopeExpiredTrial:
		return s.TrialEndsAt != nil && s.TrialEndsAt.Before(now)
	case ScopeNotOnTrial:
		return !s.onTrialAt(now)
	case ScopeOnGracePeriod:
		return s.onGracePeriodAt(now)
	case ScopeNotOnGracePeriod:
		return !s.onGracePeriodAt(now)
	}
	return false
}

// BillableScope selects billables by their generic trial, the trial that is
// not tied to a subscription.
type BillableScope int

// The billable scopes.
const (
	// ScopeOnGenericTrial keeps billables whose trial_ends_at is after Now.
	ScopeOnGenericTrial BillableScope = iota + 1
	// ScopeExpiredGenericTrial keeps billables whose trial_ends_at is before
	// Now.
	ScopeExpiredGenericTrial
)

// BillableQuery selects billables in a [Store].
type BillableQuery struct {
	Scope BillableScope
	Now   time.Time
}

// Matches reports whether b meets q.
func (q BillableQuery) Matches(b *Billable) bool {
	if b.TrialEndsAt == nil {
		return false
	}
	switch q.Scope {
	case ScopeOnGenericTrial:
		return b.TrialEndsAt.After(q.Now)
	case ScopeExpiredGenericTrial:
		return b.TrialEndsAt.Before(q.Now)
	}
	return false
}

// SameKey reports whether two billable keys name the same row. Integer keys of
// any type compare by value, so int(1) and int64(1) are the same key. Other
// keys compare with ==. A nil key, or one that is not comparable, matches
// nothing.
func SameKey(a, b any) bool {
	a, b = intKey(a), intKey(b)
	if !reflect.ValueOf(a).Comparable() || !reflect.ValueOf(b).Comparable() {
		return false
	}
	return a == b
}

// intKey returns every integer that fits in an int64 as an int64, and any
// other value as given.
func intKey(key any) any {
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
