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
// Implementations must be safe for concurrent use. Both methods return an
// error that wraps [ErrBillableNotFound] when no row matches.
type Store interface {
	// FindBillableByStripeID returns the record whose Stripe customer ID is
	// stripeID. A row without a Stripe customer ID never matches.
	FindBillableByStripeID(ctx context.Context, stripeID string) (*BillableRecord, error)

	// SetBillableStripeID stores stripeID for the row with the given key. A
	// nil stripeID clears the column.
	SetBillableStripeID(ctx context.Context, key any, stripeID *string) error
}
