package cashiertest

import (
	"testing"

	cashier "github.com/rezaulhreza/cashier-stripe-go"
	"github.com/stripe/stripe-go/v87"
)

// NewCashier builds a [cashier.Cashier] for tests. It uses the secret
// "sk_test_123" and sends every Stripe request to serverURL, such as the
// address of an [net/http/httptest.Server], with no retries and no logging. It
// stops the test with t.Fatal if the client cannot be built.
func NewCashier[M cashier.BillableModel](t testing.TB, serverURL string, store cashier.Store) *cashier.Cashier[M] {
	t.Helper()
	c, err := cashier.New[M](cashier.Config{
		Secret: "sk_test_123",
		Backends: stripe.NewBackendsWithConfig(&stripe.BackendConfig{
			URL:               stripe.String(serverURL),
			MaxNetworkRetries: stripe.Int64(0),
			LeveledLogger:     &stripe.LeveledLogger{Level: stripe.LevelNull},
		}),
	}, store)
	if err != nil {
		t.Fatalf("cashiertest: build client: %v", err)
	}
	return c
}

// New builds a [cashier.Cashier] that sends every Stripe request to a new
// [FakeStripe], and returns both. The client uses the secret "sk_test_fake". It
// stops the test with t.Fatal if the client cannot be built.
func New[M cashier.BillableModel](t testing.TB, store cashier.Store) (*cashier.Cashier[M], *FakeStripe) {
	t.Helper()
	fake := NewFakeStripe()
	c, err := cashier.New[M](cashier.Config{Secret: "sk_test_fake", Backends: fake.Backends()}, store)
	if err != nil {
		t.Fatalf("cashiertest: build client: %v", err)
	}
	return c, fake
}
