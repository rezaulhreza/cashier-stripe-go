package cashier_test

import (
	"context"
	"fmt"

	cashier "github.com/rezaulhreza/cashier-stripe-go"
	"github.com/rezaulhreza/cashier-stripe-go/cashiertest"
)

// User is the model that pays. It embeds cashier.Billable for the billing
// columns and tells the library how to find its row.
type User struct {
	ID    int64
	Email string
	cashier.Billable
}

func (u *User) BillableKey() any    { return u.ID }
func (u *User) StripeEmail() string { return u.Email }

func ExampleCashier_For() {
	// Pass your own Store implementation in production. The memory store is
	// for tests.
	c, err := cashier.New[*User](cashier.Config{Secret: "sk_test_123"}, cashiertest.NewMemoryStore())
	if err != nil {
		fmt.Println(err)
		return
	}

	// createCustomer is never called here: it sends a request to Stripe.
	createCustomer := func(ctx context.Context, u *User) error {
		customer, err := c.For(u).CreateAsStripeCustomer(ctx, nil)
		if err != nil {
			return err
		}
		fmt.Println(customer.ID)
		return nil
	}
	_ = createCustomer
}
