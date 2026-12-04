package cashier_test

import (
	"errors"
	"net/http"
	"slices"
	"testing"

	cashier "github.com/rezaulhreza/cashier-stripe-go"
	"github.com/rezaulhreza/cashier-stripe-go/cashiertest"
	"github.com/stripe/stripe-go/v87"
)

func TestCustomerCanBeCharged(t *testing.T) {
	t.Parallel()
	c, fake, u := fakeCustomer(t)
	p, err := c.For(u).Charge(t.Context(), 1000, "pm_card_visa", cashier.Options{"return_url": "https://example.com/return"})
	if err != nil {
		t.Fatalf("Charge: %v", err)
	}
	if p.RawAmount() != 1000 || p.Amount() != "$10.00" || !p.IsSucceeded() || p.PaymentIntent.Customer.ID != *u.StripeID {
		t.Fatalf("payment = %+v", p.PaymentIntent)
	}
	form := fake.Requests()[1].Params
	if form.Get("confirm") != "true" || form.Get("confirmation_method") != "automatic" || form.Get("currency") != "usd" ||
		form.Get("payment_method") != "pm_card_visa" || form.Get("return_url") != "https://example.com/return" {
		t.Fatalf("request = %v", form)
	}
}

func TestNonStripeCustomerCanBeCharged(t *testing.T) {
	t.Parallel()
	c, _ := cashiertest.New[*user](t, storeWithKey1())
	p, err := c.For(&user{ID: 1}).Charge(t.Context(), 1000, "pm_card_visa", nil)
	if err != nil || p.RawAmount() != 1000 || p.PaymentIntent.Customer != nil {
		t.Fatalf("Charge = %+v, %v", p, err)
	}
}

func TestChargingMayNeedAnExtraAction(t *testing.T) {
	t.Parallel()
	c, _, u := fakeCustomer(t)
	p, err := c.For(u).Charge(t.Context(), 1000, "pm_card_threeDSecure2Required", nil)
	var incomplete *cashier.IncompletePaymentError
	if !errors.As(err, &incomplete) || incomplete.Payment != p {
		t.Fatalf("Charge error = %v, want an IncompletePaymentError", err)
	}
	if !p.RequiresAction() || p.RawAmount() != 1000 {
		t.Fatalf("payment = %+v", p.PaymentIntent)
	}
}

func TestDeclinedChargeIsAStripeError(t *testing.T) {
	t.Parallel()
	c, _, u := fakeCustomer(t)
	_, err := c.For(u).Charge(t.Context(), 1000, "pm_card_chargeDeclined", nil)
	var se *stripe.Error
	if !errors.As(err, &se) || se.Code != stripe.ErrorCodeCardDeclined {
		t.Fatalf("Charge error = %v, want a declined card", err)
	}
}

func TestCustomerCanPay(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	c, fake, u := fakeCustomer(t)
	cu := c.For(u)
	p, err := cu.Pay(ctx, 1000, cashier.Options{"payment_method_types": []string{"card"}, "allowed_payment_method_types": []string{"card"}})
	if err != nil {
		t.Fatalf("Pay: %v", err)
	}
	if !p.RequiresPaymentMethod() || p.PaymentIntent.AutomaticPaymentMethods == nil || !p.PaymentIntent.AutomaticPaymentMethods.Enabled {
		t.Fatalf("payment = %+v", p.PaymentIntent)
	}
	if form := fake.Requests()[1].Params; form.Has("payment_method_types[0]") || form.Has("allowed_payment_method_types[0]") {
		t.Fatalf("payment method types sent: %v", form)
	}
	found, err := cu.FindPayment(ctx, p.PaymentIntent.ID)
	if err != nil || found.PaymentIntent.ID != p.PaymentIntent.ID {
		t.Fatalf("FindPayment = %+v, %v", found, err)
	}
	if missing, err := cu.FindPayment(ctx, "pi_unknown"); missing != nil || err != nil {
		t.Fatalf("FindPayment(unknown) = %v, %v", missing, err)
	}
	if _, err := cu.FindPayment(ctx, ".."); !errors.Is(err, cashier.ErrInvalidArgument) {
		t.Fatalf("FindPayment(..) = %v, want ErrInvalidArgument", err)
	}
}

func TestCustomerCanPayWith(t *testing.T) {
	t.Parallel()
	c, fake, u := fakeCustomer(t)
	p, err := c.For(u).PayWith(t.Context(), 500, []string{"card", "sepa_debit"}, cashier.Options{
		"automatic_payment_methods": cashier.Options{"enabled": true}, "payment_method_types": []string{"card"}, "currency": "eur",
	})
	if err != nil || p.Amount() != "€5.00" {
		t.Fatalf("PayWith = %+v, %v", p, err)
	}
	if got := p.PaymentIntent.PaymentMethodTypes; !slices.Equal(got, []string{"card", "sepa_debit"}) {
		t.Fatalf("payment method types = %v", got)
	}
	form := fake.Requests()[1].Params
	if form.Get("allowed_payment_method_types[0]") != "card" || form.Get("allowed_payment_method_types[1]") != "sepa_debit" ||
		form.Has("automatic_payment_methods[enabled]") || form.Has("payment_method_types[0]") {
		t.Fatalf("request = %v", form)
	}
}

func TestPayWithLeavesOutTypesThatDoNotSuitTheCurrency(t *testing.T) {
	t.Parallel()
	c, _, u := fakeCustomer(t)
	p, err := c.For(u).PayWith(t.Context(), 500, []string{"card", "ideal"}, cashier.Options{"currency": "gbp"})
	if err != nil {
		t.Fatalf("PayWith: %v", err)
	}
	if got := p.PaymentIntent.PaymentMethodTypes; !slices.Equal(got, []string{"card"}) {
		t.Fatalf("payment method types = %v, want [card]", got)
	}
}

func TestFakeStripeRefusesPaymentMethodTypes(t *testing.T) {
	t.Parallel()
	c, _, u := fakeCustomer(t)
	cu := c.For(u)
	for name, opts := range map[string]cashier.Options{
		"payment_method_types": {"payment_method_types": []string{"card"}},
		"allowed with automatic": {
			"allowed_payment_method_types": []string{"card"}, "automatic_payment_methods": cashier.Options{"enabled": true},
		},
		"allowed with excluded": {
			"allowed_payment_method_types": []string{"card"}, "excluded_payment_method_types": []string{"ideal"},
		},
	} {
		var se *stripe.Error
		if _, err := cu.CreatePayment(t.Context(), 500, opts); !errors.As(err, &se) || se.HTTPStatusCode != http.StatusBadRequest {
			t.Errorf("%s: CreatePayment error = %v, want a 400", name, err)
		}
	}
}

func TestCustomerCanBeRefunded(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	c, _, u := fakeCustomer(t)
	cu := c.For(u)
	p, err := cu.Charge(ctx, 1000, "pm_card_visa", nil)
	if err != nil {
		t.Fatal(err)
	}
	refund, err := cu.Refund(ctx, p.PaymentIntent.ID, nil)
	if err != nil || refund.Amount != 1000 || refund.PaymentIntent.ID != p.PaymentIntent.ID {
		t.Fatalf("Refund = %+v, %v", refund, err)
	}
	partial, err := cu.Refund(ctx, p.PaymentIntent.ID, cashier.Options{"amount": 300})
	if err != nil || partial.Amount != 300 {
		t.Fatalf("partial Refund = %+v, %v", partial, err)
	}
}

func TestPaymentCaptureAndCancel(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	c, _, u := fakeCustomer(t)
	cu := c.For(u)
	p, err := cu.Charge(ctx, 1000, "pm_card_visa", cashier.Options{"capture_method": "manual"})
	if err != nil || !p.RequiresCapture() {
		t.Fatalf("Charge = %+v, %v", p, err)
	}
	if err := p.Capture(ctx, nil); err != nil || !p.IsSucceeded() {
		t.Fatalf("Capture: %v, status %s", err, p.PaymentIntent.Status)
	}
	open, err := cu.Pay(ctx, 1000, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := open.Cancel(ctx, nil); err != nil || !open.IsCanceled() {
		t.Fatalf("Cancel: %v, status %s", err, open.PaymentIntent.Status)
	}
}
