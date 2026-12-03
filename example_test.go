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
	// The fake and the memory store keep this example off the network. In
	// production, drop Backends and pass a store such as one from pgxstore.New.
	store := cashiertest.NewMemoryStore()
	store.AddBillable(int64(1))
	c, err := cashier.New[*User](cashier.Config{
		Secret:   "sk_test_123",
		Backends: cashiertest.NewFakeStripe().Backends(),
	}, store)
	if err != nil {
		fmt.Println(err)
		return
	}

	user := &User{ID: 1, Email: "ada@example.com"}
	customer, err := c.For(user).CreateAsStripeCustomer(context.Background(), nil)
	if err != nil {
		fmt.Println(err)
		return
	}
	fmt.Println(customer.ID)
	// Output: cus_fake_1
}

func ExampleFormatAmount() {
	fmt.Println(cashier.FormatAmount(123456, "usd", "en"))
	fmt.Println(cashier.FormatAmount(1000, "usd", "en", cashier.WithMinFractionDigits(0)))
	// Output:
	// $1,234.56
	// $10
}
