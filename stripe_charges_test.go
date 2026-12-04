package cashier_test

import (
	"errors"
	"testing"

	cashier "github.com/rezaulhreza/cashier-stripe-go"
)

// These tests call the real Stripe API in test mode and skip without
// STRIPE_SECRET.

func TestStripeCustomerCanBeCharged(t *testing.T) {
	c, u := newStripeCustomer(t)
	p, err := c.For(u).Charge(t.Context(), 1000, "pm_card_visa", cashier.Options{"return_url": "https://example.com/return"})
	if err != nil {
		t.Fatalf("Charge: %v", err)
	}
	if p.RawAmount() != 1000 || p.PaymentIntent.Customer == nil || p.PaymentIntent.Customer.ID != c.For(u).StripeID() {
		t.Fatalf("payment = %+v", p.PaymentIntent)
	}
}

func TestStripeNonStripeCustomerCanBeCharged(t *testing.T) {
	u := &stripeUser{Name: "Ada Lovelace", Email: "ada@example.com"}
	c := newStripeClient(t, u)
	p, err := c.For(u).Charge(t.Context(), 1000, "pm_card_visa", cashier.Options{"return_url": "https://example.com/return"})
	if err != nil || p.RawAmount() != 1000 || p.PaymentIntent.Customer != nil {
		t.Fatalf("Charge = %+v, %v", p, err)
	}
}

func TestStripeCustomerCanPay(t *testing.T) {
	ctx := t.Context()
	c, u := newStripeCustomer(t)
	cu := c.For(u)
	p, err := cu.Pay(ctx, 1000, nil)
	if err != nil {
		t.Fatalf("Pay: %v", err)
	}
	if p.RawAmount() != 1000 || !p.RequiresPaymentMethod() || !p.PaymentIntent.AutomaticPaymentMethods.Enabled {
		t.Fatalf("payment = %+v", p.PaymentIntent)
	}
	found, err := cu.FindPayment(ctx, p.PaymentIntent.ID)
	if err != nil || found == nil || found.PaymentIntent.ID != p.PaymentIntent.ID {
		t.Fatalf("FindPayment = %+v, %v", found, err)
	}
}

func TestStripeChargingMayNeedAnExtraAction(t *testing.T) {
	c, u := newStripeCustomer(t)
	p, err := c.For(u).Charge(t.Context(), 1000, "pm_card_threeDSecure2Required", cashier.Options{"return_url": "https://example.com/return"})
	var incomplete *cashier.IncompletePaymentError
	if !errors.As(err, &incomplete) {
		t.Fatalf("Charge error = %v, want an IncompletePaymentError", err)
	}
	if !p.RequiresAction() || incomplete.Payment.RawAmount() != 1000 {
		t.Fatalf("payment = %+v", p.PaymentIntent)
	}
}
