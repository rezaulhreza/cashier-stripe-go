package cashier_test

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	cashier "github.com/rezaulhreza/cashier-stripe-go"
	"github.com/stripe/stripe-go/v87"
)

// These tests call the real Stripe API in test mode and skip without
// STRIPE_SECRET.

func TestStripePaymentPageForAPaymentThatNeedsAnAction(t *testing.T) {
	u := &stripeUser{Name: "Ada Lovelace", Email: "ada@example.com"}
	c := newStripeClient(t, u, func(cfg *cashier.Config) { cfg.Key = "pk_test_unused" })
	ctx := t.Context()
	if _, err := c.For(u).CreateAsStripeCustomer(ctx, nil); err != nil {
		t.Fatalf("CreateAsStripeCustomer: %v", err)
	}
	p, err := c.For(u).Charge(ctx, 1000, "pm_card_threeDSecure2Required", cashier.Options{"return_url": "https://example.com/return"})
	if p == nil {
		t.Fatalf("Charge: %v", err)
	}

	r := httptest.NewRequest(http.MethodGet, "https://example.com/stripe/payment/"+p.PaymentIntent.ID+"?payment_method_type=card&redirect=%2Fdone", nil)
	page, err := c.PaymentPage(r, p.PaymentIntent.ID)
	if err != nil {
		t.Fatalf("PaymentPage: %v", err)
	}
	if page.Status != stripe.PaymentIntentStatusRequiresAction || page.ClientSecret == "" || page.PaymentMethodType != "card" ||
		page.Name != "Ada Lovelace" || page.Email != "ada@example.com" || page.RedirectURL != "/done" || page.Amount != "$10.00" ||
		!slices.Contains(page.PaymentMethodTypes, "card") || page.Payment.PaymentIntent.PaymentMethod == nil ||
		page.Payment.PaymentIntent.PaymentMethod.Card == nil {
		t.Fatalf("page = %+v", page)
	}
	if err := p.Cancel(ctx, nil); err != nil {
		t.Errorf("Cancel: %v", err)
	}
}
