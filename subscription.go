package cashier

import (
	"fmt"
	"slices"
	"time"

	"github.com/stripe/stripe-go/v87"
)

// DefaultSubscription is the subscription type that the methods use when you
// pass an empty type.
const DefaultSubscription = "default"

// Subscription is one row of the subscriptions table and a handle on the
// Stripe subscription it mirrors. A [Store] fills the exported fields. The
// library attaches its client to every Subscription it returns, so the
// methods that call Stripe work on that value.
//
// The methods that call Stripe change the fields and save them through the
// [Store]. A Subscription is not safe for concurrent use.
type Subscription struct {
	// ID is the store's primary key.
	ID int64 `db:"id" json:"id"`
	// BillableKey is the key of the model that owns the subscription. The
	// column name depends on the store; pgxstore uses its BillableForeignKey.
	BillableKey any `db:"user_id" json:"user_id"`
	// Type names the subscription within its owner, for example "default".
	Type string `db:"type" json:"type"`
	// StripeID is the Stripe subscription ID.
	StripeID string `db:"stripe_id" json:"stripe_id"`
	// StripeStatus is the Stripe status, such as "active" or "past_due".
	StripeStatus string `db:"stripe_status" json:"stripe_status"`
	// StripePrice is the price when the subscription has one item, and nil
	// when it has several.
	StripePrice *string `db:"stripe_price" json:"stripe_price"`
	// Quantity is the quantity when the subscription has one item. It is nil
	// when the subscription has several items or a metered price.
	Quantity    *int64     `db:"quantity" json:"quantity"`
	TrialEndsAt *time.Time `db:"trial_ends_at" json:"trial_ends_at"`
	// EndsAt is set once the subscription is cancelled: the end of the grace
	// period, or the time it ended.
	EndsAt    *time.Time `db:"ends_at" json:"ends_at"`
	CreatedAt *time.Time `db:"created_at" json:"created_at"`
	UpdatedAt *time.Time `db:"updated_at" json:"updated_at"`

	// Items are the subscription's items, ordered by ID.
	Items []*SubscriptionItem `db:"-" json:"items"`

	e          *engine
	owner      BillableModel
	anchor     any // int64 or "now"
	thresholds Options
	promotion  string
	behaviour
}

// SubscriptionItem is one row of the subscription_items table: one price on a
// subscription. It is not safe for concurrent use.
type SubscriptionItem struct {
	ID             int64  `db:"id" json:"id"`
	SubscriptionID int64  `db:"subscription_id" json:"subscription_id"`
	StripeID       string `db:"stripe_id" json:"stripe_id"`
	StripeProduct  string `db:"stripe_product" json:"stripe_product"`
	StripePrice    string `db:"stripe_price" json:"stripe_price"`
	// Quantity is nil for a metered price.
	Quantity *int64 `db:"quantity" json:"quantity"`
	// MeterID and MeterEventName name the billing meter of a metered price.
	MeterID        *string    `db:"meter_id" json:"meter_id"`
	MeterEventName *string    `db:"meter_event_name" json:"meter_event_name"`
	CreatedAt      *time.Time `db:"created_at" json:"created_at"`
	UpdatedAt      *time.Time `db:"updated_at" json:"updated_at"`

	sub *Subscription
	behaviour
}

// HasMultiplePrices reports whether the subscription has more than one price.
func (s *Subscription) HasMultiplePrices() bool { return s.StripePrice == nil }

// HasSinglePrice reports whether the subscription has exactly one price.
func (s *Subscription) HasSinglePrice() bool { return !s.HasMultiplePrices() }

// HasProduct reports whether one of the subscription's items is for product.
func (s *Subscription) HasProduct(product string) bool {
	return slices.ContainsFunc(s.Items, func(i *SubscriptionItem) bool { return i.StripeProduct == product })
}

// HasPrice reports whether the subscription has price.
func (s *Subscription) HasPrice(price string) bool {
	if s.HasMultiplePrices() {
		return slices.ContainsFunc(s.Items, func(i *SubscriptionItem) bool { return i.StripePrice == price })
	}
	return *s.StripePrice == price
}

// FindItem returns the item for price. The error wraps
// [ErrSubscriptionItemNotFound] when the subscription has no such item.
func (s *Subscription) FindItem(price string) (*SubscriptionItem, error) {
	for _, item := range s.Items {
		if item.StripePrice == price {
			item.sub = s
			return item, nil
		}
	}
	return nil, fmt.Errorf("%w: subscription %s has no item for price %q", ErrSubscriptionItemNotFound, s.StripeID, price)
}

// Valid reports whether the subscription gives access now: it is active, on
// trial or on its grace period.
func (s *Subscription) Valid() bool {
	now := time.Now()
	return s.activeAt(now) || s.onTrialAt(now) || s.onGracePeriodAt(now)
}

// Incomplete reports whether the first payment of the subscription is not
// complete.
func (s *Subscription) Incomplete() bool {
	return s.StripeStatus == string(stripe.SubscriptionStatusIncomplete)
}

// PastDue reports whether a renewal payment of the subscription failed.
func (s *Subscription) PastDue() bool {
	return s.StripeStatus == string(stripe.SubscriptionStatusPastDue)
}

// Active reports whether the subscription is active. A subscription that
// ended, whose first payment expired, or that is unpaid is not active. An
// incomplete or past-due subscription is not active either, unless
// Config.KeepIncompleteSubscriptionsActive or
// Config.KeepPastDueSubscriptionsActive says so.
func (s *Subscription) Active() bool { return s.activeAt(time.Now()) }

// Recurring reports whether the subscription is neither on trial nor
// cancelled.
func (s *Subscription) Recurring() bool {
	return !s.onTrialAt(time.Now()) && !s.Canceled()
}

// Canceled reports whether the subscription was cancelled, whether or not it
// has ended yet.
func (s *Subscription) Canceled() bool { return s.EndsAt != nil }

// Ended reports whether the subscription was cancelled and its grace period is
// over.
func (s *Subscription) Ended() bool { return s.endedAt(time.Now()) }

// OnTrial reports whether the subscription's trial ends in the future.
func (s *Subscription) OnTrial() bool { return s.onTrialAt(time.Now()) }

// HasExpiredTrial reports whether the subscription had a trial that ended.
func (s *Subscription) HasExpiredTrial() bool {
	return s.TrialEndsAt != nil && s.TrialEndsAt.Before(time.Now())
}

// OnGracePeriod reports whether the subscription was cancelled and ends in the
// future.
func (s *Subscription) OnGracePeriod() bool { return s.onGracePeriodAt(time.Now()) }

// HasIncompletePayment reports whether the subscription is incomplete or past
// due, so a payment needs the customer's action.
func (s *Subscription) HasIncompletePayment() bool { return s.PastDue() || s.Incomplete() }

func (s *Subscription) onTrialAt(now time.Time) bool {
	return s.TrialEndsAt != nil && s.TrialEndsAt.After(now)
}

func (s *Subscription) onGracePeriodAt(now time.Time) bool {
	return s.EndsAt != nil && s.EndsAt.After(now)
}

func (s *Subscription) endedAt(now time.Time) bool {
	return s.Canceled() && !s.onGracePeriodAt(now)
}

func (s *Subscription) activeAt(now time.Time) bool {
	var keepPastDue, keepIncomplete bool
	if s.e != nil {
		keepPastDue = s.e.cfg.KeepPastDueSubscriptionsActive
		keepIncomplete = s.e.cfg.KeepIncompleteSubscriptionsActive
	}
	return activeStatus(s, now, keepPastDue, keepIncomplete)
}

func activeStatus(s *Subscription, now time.Time, keepPastDue, keepIncomplete bool) bool {
	switch stripe.SubscriptionStatus(s.StripeStatus) {
	case stripe.SubscriptionStatusIncompleteExpired, stripe.SubscriptionStatusUnpaid:
		return false
	case stripe.SubscriptionStatusIncomplete:
		if !keepIncomplete {
			return false
		}
	case stripe.SubscriptionStatusPastDue:
		if !keepPastDue {
			return false
		}
	}
	return !s.endedAt(now)
}

// OnTrial reports whether the item's subscription is on trial.
func (i *SubscriptionItem) OnTrial() bool { return i.sub != nil && i.sub.OnTrial() }

// OnGracePeriod reports whether the item's subscription is on its grace
// period.
func (i *SubscriptionItem) OnGracePeriod() bool { return i.sub != nil && i.sub.OnGracePeriod() }

// Subscription returns the subscription that the item belongs to, or nil for
// an item that was not reached through a subscription.
func (i *SubscriptionItem) Subscription() *Subscription { return i.sub }

// attach gives s and its items the client and the owner.
func (s *Subscription) attach(e *engine, owner BillableModel) *Subscription {
	s.e = e
	if owner != nil {
		s.owner = owner
	}
	for _, item := range s.Items {
		item.sub = s
	}
	return s
}
