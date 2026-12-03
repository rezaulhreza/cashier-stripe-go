package cashier

import (
	"context"
	"time"
)

// Billable holds the billing columns that a billable model carries. Embed it
// in the struct that maps to your users or teams table. The db and json tags
// give the column names that the library expects.
//
// A Billable holds plain data and is not safe for concurrent writes.
type Billable struct {
	StripeID    *string    `db:"stripe_id" json:"stripe_id"`
	PMType      *string    `db:"pm_type" json:"pm_type"`
	PMLastFour  *string    `db:"pm_last_four" json:"pm_last_four"`
	TrialEndsAt *time.Time `db:"trial_ends_at" json:"trial_ends_at"`
}

// BillableFields returns b itself. Embedding [Billable] gives a model this
// method, so the library can read and write the billing columns through the
// model.
func (b *Billable) BillableFields() *Billable { return b }

// BillableRecord is one row of billing data read from a [Store], together with
// the key of the model it belongs to. It holds plain data and is not safe for
// concurrent writes.
type BillableRecord struct {
	// Key identifies the row in the store. The stores in this module return an
	// int64 or a string, except that MemoryStore returns a key of any other
	// comparable type as given.
	Key any
	Billable
}

// Store reads and writes the billing columns of your billable models. You
// implement it for your database; the cashiertest package holds a conformance
// suite that checks an implementation.
//
// Implementations must be safe for concurrent use. Methods that take a
// billable key return an error that wraps [ErrBillableNotFound] when no row
// matches; methods that take a subscription return one that wraps
// [ErrSubscriptionNotFound].
//
// The library sets CreatedAt and UpdatedAt and truncates every time to whole
// seconds before it calls the store. A store writes the values it is given.
type Store interface {
	// FindBillableByStripeID returns the record whose Stripe customer ID is
	// stripeID. A row without a Stripe customer ID never matches.
	FindBillableByStripeID(ctx context.Context, stripeID string) (*BillableRecord, error)

	// SetBillableStripeID stores stripeID for the row with the given key. A
	// nil stripeID clears the column.
	SetBillableStripeID(ctx context.Context, key any, stripeID *string) error

	// SetBillablePaymentMethod stores the type and the last four digits of
	// the default payment method for the row with the given key. Nil clears a
	// column.
	SetBillablePaymentMethod(ctx context.Context, key any, pmType, pmLastFour *string) error

	// SetBillableTrialEndsAt stores the end of the generic trial for the row
	// with the given key. Nil clears the column.
	SetBillableTrialEndsAt(ctx context.Context, key any, trialEndsAt *time.Time) error

	// Billables returns the records that match q.
	Billables(ctx context.Context, q BillableQuery) ([]*BillableRecord, error)

	// Subscriptions returns the subscriptions that match q, with their items
	// ordered by ID. The newest CreatedAt comes first; for the same time, the
	// highest ID comes first.
	Subscriptions(ctx context.Context, q SubscriptionQuery) ([]*Subscription, error)

	// CreateSubscription inserts s and its items, all or nothing, and sets the
	// ID of s, of each item, and each item's SubscriptionID. Another row with
	// the same Stripe ID is an error.
	CreateSubscription(ctx context.Context, s *Subscription) error

	// UpdateSubscription writes the columns in u.Fields and updated_at for the
	// row with the ID of s. With u.Items, it also makes the stored items
	// match s.Items in the same transaction: it updates or inserts each item
	// by StripeID, sets its ID and SubscriptionID, and deletes the stored
	// items that s.Items does not have. An item whose StripeID belongs to
	// another subscription is an error.
	UpdateSubscription(ctx context.Context, s *Subscription, u SubscriptionUpdate) error

	// DeleteSubscription deletes the subscription with the given ID and its
	// items.
	DeleteSubscription(ctx context.Context, id int64) error
}

// SubscriptionField names a state column of the subscriptions table that
// [Store.UpdateSubscription] writes.
type SubscriptionField int

// The state columns.
const (
	FieldStripeStatus SubscriptionField = iota + 1 // stripe_status
	FieldStripePrice                               // stripe_price
	FieldQuantity                                  // quantity
	FieldTrialEndsAt                               // trial_ends_at
	FieldEndsAt                                    // ends_at
)

// SubscriptionUpdate says what [Store.UpdateSubscription] writes. Writing only
// the changed columns keeps a concurrent change to another column.
type SubscriptionUpdate struct {
	Fields []SubscriptionField
	// Items replaces the stored items with the subscription's Items.
	Items bool
}
