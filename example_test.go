package cashier_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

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

// newBilling builds a client on a fake Stripe and a memory store that holds
// user 1, so that the examples below stay off the network. In production,
// build the client as in [ExampleCashier_For] without Backends, and with a
// store such as one from pgxstore.New.
func newBilling() (*cashier.Cashier[*User], *cashiertest.FakeStripe, *User) {
	store := cashiertest.NewMemoryStore()
	store.AddBillable(int64(1))
	fake := cashiertest.NewFakeStripe()
	c, err := cashier.New[*User](cashier.Config{Secret: "sk_test_123", Backends: fake.Backends()}, store)
	if err != nil {
		panic(err)
	}
	return c, fake, &User{ID: 1, Email: "ada@example.com"}
}

func ExampleCustomer_Charge() {
	billing, _, user := newBilling()
	ctx := context.Background()

	payment, err := billing.For(user).Charge(ctx, 1500, "pm_card_visa", nil)
	if err != nil {
		fmt.Println(err)
		return
	}
	fmt.Println(payment.Amount(), payment.IsSucceeded())
	// Output: $15.00 true
}

func ExampleCustomer_ApplyCoupon() {
	billing, fake, user := newBilling()
	fake.AddPrice("price_monthly", "prod_app", 1000)
	fake.AddPercentCoupon("SPRING", 25, "once")
	ctx := context.Background()

	if _, err := billing.For(user).NewSubscription("default", "price_monthly").Create(ctx, "pm_card_visa", nil, nil); err != nil {
		fmt.Println(err)
		return
	}
	// The coupon goes on the "default" subscription.
	if err := billing.For(user).ApplyCoupon(ctx, "SPRING"); err != nil {
		fmt.Println(err)
		return
	}
	discount, err := billing.For(user).Discount(ctx)
	if err != nil {
		fmt.Println(err)
		return
	}
	coupon, err := discount.Coupon(ctx)
	if err != nil {
		fmt.Println(err)
		return
	}
	fmt.Println(coupon.Name(), coupon.PercentOff())
	// Output: SPRING 25
}

func ExampleCustomer_Invoices() {
	billing, _, user := newBilling()
	ctx := context.Background()

	if _, err := billing.For(user).CreateAsStripeCustomer(ctx, nil); err != nil {
		fmt.Println(err)
		return
	}
	if _, err := billing.For(user).UpdateDefaultPaymentMethod(ctx, "pm_card_visa"); err != nil {
		fmt.Println(err)
		return
	}
	if _, err := billing.For(user).InvoiceFor(ctx, "Set-up fee", 4900, nil, nil); err != nil {
		fmt.Println(err)
		return
	}
	invoices, err := billing.For(user).Invoices(ctx, nil)
	if err != nil {
		fmt.Println(err)
		return
	}
	for _, inv := range invoices {
		fmt.Println(inv.Total(), inv.IsPaid())
	}
	// Output: $49.00 true
}

func ExampleCustomer_Checkout() {
	billing, fake, user := newBilling()
	fake.AddPrice("price_tshirt", "prod_tshirt", 1500)
	ctx := context.Background()

	checkout, err := billing.For(user).Checkout(ctx,
		[]cashier.Options{{"price": "price_tshirt", "quantity": 2}},
		cashier.Options{"success_url": "https://example.com/done", "cancel_url": "https://example.com/cart"},
		nil)
	if err != nil {
		fmt.Println(err)
		return
	}
	// In a handler, send the customer there with checkout.Redirect(w, r).
	fmt.Println(checkout.URL())
	// Output: https://checkout.stripe.com/c/pay/cs_fake_1
}

func ExampleSubscription_ReportUsage() {
	billing, fake, user := newBilling()
	fake.AddMeteredPrice("price_api_calls", "prod_api", "mtr_api_calls", "api_calls")
	ctx := context.Background()

	sub, err := billing.For(user).NewSubscription("default").
		MeteredPrice("price_api_calls").
		Create(ctx, "pm_card_visa", nil, nil)
	if err != nil {
		fmt.Println(err)
		return
	}
	if _, err := sub.ReportUsage(ctx, 15, time.Time{}); err != nil {
		fmt.Println(err)
		return
	}
	if _, err := sub.ReportUsage(ctx, 5, time.Time{}); err != nil {
		fmt.Println(err)
		return
	}
	usage, err := sub.UsageRecords(ctx, nil)
	if err != nil {
		fmt.Println(err)
		return
	}
	for _, summary := range usage {
		fmt.Println(summary.AggregatedValue)
	}
	// Output: 20
}
