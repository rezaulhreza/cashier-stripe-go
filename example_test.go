package cashier_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"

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

func ExampleCustomer_NewSubscription() {
	store := cashiertest.NewMemoryStore()
	store.AddBillable(int64(1))
	fake := cashiertest.NewFakeStripe()
	fake.AddPrice("price_monthly", "prod_app", 1000)
	c, err := cashier.New[*User](cashier.Config{Secret: "sk_test_123", Backends: fake.Backends()}, store)
	if err != nil {
		fmt.Println(err)
		return
	}
	ctx := context.Background()
	user := &User{ID: 1, Email: "ada@example.com"}

	sub, err := c.For(user).NewSubscription("default", "price_monthly").
		TrialDays(14).
		Create(ctx, "pm_card_visa", nil, nil)
	if err != nil {
		fmt.Println(err)
		return
	}
	subscribed, err := c.For(user).Subscribed(ctx, "default")
	if err != nil {
		fmt.Println(err)
		return
	}
	fmt.Println(sub.StripeStatus, sub.OnTrial(), subscribed)
	// Output: trialing true true
}

func ExampleCashier_WebhookHandler() {
	c, err := cashier.New[*User](cashier.Config{
		Secret:        "sk_test_123",
		WebhookSecret: "whsec_123",
		// Dispatch receives the webhook events. Send your own email when a
		// payment needs the customer.
		Dispatch: func(ctx context.Context, event any) error {
			if e, ok := event.(cashier.PaymentActionRequired); ok {
				fmt.Println("ask customer", e.Billable.Key, "to confirm", e.Payment.PaymentIntent.ID)
			}
			return nil
		},
	}, cashiertest.NewMemoryStore())
	if err != nil {
		fmt.Println(err)
		return
	}

	mux := http.NewServeMux()
	mux.Handle("POST /stripe/webhook", c.WebhookHandler())
	fmt.Println("ready")
	// Output: ready
}

func ExampleCashier_PaymentHandler() {
	store := cashiertest.NewMemoryStore()
	store.AddBillable(int64(1))
	c, err := cashier.New[*User](cashier.Config{
		Secret:         "sk_test_123",
		Key:            "pk_test_123",
		PaymentPageURL: "https://example.com/stripe/payment",
		Backends:       cashiertest.NewFakeStripe().Backends(),
	}, store)
	if err != nil {
		fmt.Println(err)
		return
	}

	mux := http.NewServeMux()
	mux.Handle("GET /stripe/payment/{id}", c.PaymentHandler())

	// A card that needs 3D Secure leaves the payment waiting for the customer.
	ctx := context.Background()
	user := &User{ID: 1, Email: "ada@example.com"}
	_, err = c.For(user).Charge(ctx, 1500, "pm_card_threeDSecure2Required", nil)
	var incomplete *cashier.IncompletePaymentError
	if errors.As(err, &incomplete) {
		link, err := incomplete.Payment.ConfirmationURL("/orders")
		fmt.Println(link, err)
	}
	// Output: https://example.com/stripe/payment/pi_fake_1?redirect=%2Forders <nil>
}
