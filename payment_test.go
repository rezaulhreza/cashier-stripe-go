package cashier_test

import (
	"context"
	"errors"
	"testing"

	cashier "github.com/rezaulhreza/cashier-stripe-go"
	"github.com/stripe/stripe-go/v87"
)

func TestPaymentStatus(t *testing.T) {
	t.Parallel()
	tests := []struct {
		status     stripe.PaymentIntentStatus
		incomplete bool
	}{
		{stripe.PaymentIntentStatusRequiresPaymentMethod, true},
		{stripe.PaymentIntentStatusRequiresAction, true},
		{stripe.PaymentIntentStatusRequiresConfirmation, true},
		{stripe.PaymentIntentStatusRequiresCapture, false},
		{stripe.PaymentIntentStatusProcessing, false},
		{stripe.PaymentIntentStatusSucceeded, false},
		{stripe.PaymentIntentStatusCanceled, false},
	}
	for _, tt := range tests {
		t.Run(string(tt.status), func(t *testing.T) {
			t.Parallel()
			p := &cashier.Payment{PaymentIntent: &stripe.PaymentIntent{ID: "pi_1", Status: tt.status, Amount: 1050, Currency: "gbp"}}
			err := p.Validate()
			if got := errors.Is(err, cashier.ErrIncompletePayment); got != tt.incomplete {
				t.Errorf("Validate = %v, want incomplete %v", err, tt.incomplete)
			}
			var ipe *cashier.IncompletePaymentError
			if tt.incomplete && (!errors.As(err, &ipe) || ipe.Payment != p) {
				t.Errorf("Validate error does not carry the payment: %v", err)
			}
			checks := map[stripe.PaymentIntentStatus]bool{
				stripe.PaymentIntentStatusRequiresPaymentMethod: p.RequiresPaymentMethod(),
				stripe.PaymentIntentStatusRequiresAction:        p.RequiresAction(),
				stripe.PaymentIntentStatusRequiresConfirmation:  p.RequiresConfirmation(),
				stripe.PaymentIntentStatusRequiresCapture:       p.RequiresCapture(),
				stripe.PaymentIntentStatusProcessing:            p.IsProcessing(),
				stripe.PaymentIntentStatusSucceeded:             p.IsSucceeded(),
				stripe.PaymentIntentStatusCanceled:              p.IsCanceled(),
			}
			for status, got := range checks {
				if got != (status == tt.status) {
					t.Errorf("check for %s = %v", status, got)
				}
			}
			if p.Amount() != "£10.50" || p.RawAmount() != 1050 {
				t.Errorf("Amount = %s, RawAmount = %d", p.Amount(), p.RawAmount())
			}
		})
	}
}

func TestUpdateDefaultPaymentMethodSkipsCurrentDefault(t *testing.T) {
	t.Parallel()
	fake, _, cu, _ := customerWithSubscription(t, nil)
	fake.on("GET", "/v1/customers/cus_1", 200, `{"id":"cus_1","object":"customer","invoice_settings":{"default_payment_method":"pm_1"}}`)
	fake.on("GET", "/v1/payment_methods/pm_1", 200, `{"id":"pm_1","object":"payment_method","type":"card","customer":"cus_1","card":{"brand":"visa","last4":"4242"}}`)
	pm, err := cu.UpdateDefaultPaymentMethod(context.Background(), "pm_1")
	if err != nil || pm.PaymentMethod.ID != "pm_1" {
		t.Fatalf("UpdateDefaultPaymentMethod = %v, %v", pm, err)
	}
	if n := len(fake.requests()); n != 2 {
		t.Errorf("%d requests, want 2 (no attach, no update)", n)
	}
}

func TestUpdateDefaultPaymentMethodStoresOtherTypes(t *testing.T) {
	t.Parallel()
	fake, store, cu, _ := customerWithSubscription(t, nil)
	fake.on("GET", "/v1/customers/cus_1", 200, customerJSON("cus_1"))
	fake.on("GET", "/v1/payment_methods/pm_s", 200, `{"id":"pm_s","object":"payment_method","type":"sepa_debit","customer":"cus_1","sepa_debit":{"last4":"3000"}}`)
	fake.on("POST", "/v1/customers/cus_1", 200, customerJSON("cus_1"))
	if _, err := cu.UpdateDefaultPaymentMethod(context.Background(), "pm_s"); err != nil {
		t.Fatalf("UpdateDefaultPaymentMethod: %v", err)
	}
	if got := fake.requests()[2].Form.Get("invoice_settings[default_payment_method]"); got != "pm_s" {
		t.Errorf("default payment method sent = %q", got)
	}
	rec, _ := store.FindBillableByStripeID(context.Background(), "cus_1")
	if rec.PMType == nil || *rec.PMType != "sepa_debit" || rec.PMLastFour == nil || *rec.PMLastFour != "3000" {
		t.Errorf("stored = %v %v, want sepa_debit 3000", rec.PMType, rec.PMLastFour)
	}
}

func TestUpdateDefaultPaymentMethodRejectsUnsafeIDs(t *testing.T) {
	t.Parallel()
	fake, _, cu, _ := customerWithSubscription(t, nil)
	fake.on("GET", "/v1/customers/cus_1", 200, customerJSON("cus_1"))
	if _, err := cu.UpdateDefaultPaymentMethod(context.Background(), ".."); !errors.Is(err, cashier.ErrInvalidArgument) {
		t.Errorf("error = %v, want ErrInvalidArgument", err)
	}
	if n := len(fake.requests()); n != 0 {
		t.Errorf("%d requests, want 0", n)
	}
}
