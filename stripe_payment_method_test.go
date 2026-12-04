package cashier_test

import (
	"testing"

	cashier "github.com/rezaulhreza/cashier-stripe-go"
	"github.com/stripe/stripe-go/v87"
)

// These tests call the real Stripe API in test mode and skip without
// STRIPE_SECRET.

// newStripeCustomer returns a client and a user that has a Stripe customer.
func newStripeCustomer(t *testing.T) (*cashier.Cashier[*stripeUser], *stripeUser) {
	t.Helper()
	u := &stripeUser{Name: "Ada Lovelace", Email: "ada@example.com"}
	c := newStripeClient(t, u)
	if _, err := c.For(u).CreateAsStripeCustomer(t.Context(), nil); err != nil {
		t.Fatalf("CreateAsStripeCustomer: %v", err)
	}
	return c, u
}

func TestStripeSetupIntents(t *testing.T) {
	ctx := t.Context()
	c, u := newStripeCustomer(t)
	cu := c.For(u)
	si, err := cu.CreateSetupIntent(ctx, nil)
	if err != nil || si.Customer == nil || si.Customer.ID != cu.StripeID() {
		t.Fatalf("CreateSetupIntent = %+v, %v", si, err)
	}
	found, err := cu.FindSetupIntent(ctx, si.ID, nil)
	if err != nil || found.ID != si.ID {
		t.Fatalf("FindSetupIntent = %+v, %v", found, err)
	}
}

func TestStripeAddAndDeletePaymentMethods(t *testing.T) {
	ctx := t.Context()
	c, u := newStripeCustomer(t)
	cu := c.For(u)

	pm, err := cu.AddPaymentMethod(ctx, "pm_card_visa")
	if err != nil || pm.PaymentMethod.Card.Brand != "visa" || pm.PaymentMethod.Card.Last4 != "4242" {
		t.Fatalf("AddPaymentMethod = %+v, %v", pm, err)
	}
	if ok, err := cu.HasPaymentMethod(ctx, ""); !ok || err != nil {
		t.Fatalf("HasPaymentMethod = %v, %v", ok, err)
	}
	if cu.HasDefaultPaymentMethod() {
		t.Fatal("HasDefaultPaymentMethod after AddPaymentMethod")
	}
	if err := cu.DeletePaymentMethod(ctx, pm.PaymentMethod.ID); err != nil {
		t.Fatalf("DeletePaymentMethod: %v", err)
	}
	if ok, err := cu.HasPaymentMethod(ctx, ""); ok || err != nil {
		t.Fatalf("HasPaymentMethod after delete = %v, %v", ok, err)
	}
}

func TestStripeDefaultSEPAPaymentMethod(t *testing.T) {
	ctx := t.Context()
	c, u := newStripeCustomer(t)
	cu := c.For(u)

	created, err := c.Stripe().V1PaymentMethods.Create(ctx, &stripe.PaymentMethodCreateParams{
		Type: stripe.String("sepa_debit"),
		BillingDetails: &stripe.PaymentMethodCreateBillingDetailsParams{
			Name: stripe.String("Ada Lovelace"), Email: stripe.String("ada@example.com"),
		},
		SEPADebit: &stripe.PaymentMethodCreateSEPADebitParams{IBAN: stripe.String("BE62510007547061")},
	})
	if err != nil {
		t.Fatalf("create SEPA payment method: %v", err)
	}
	pm, err := cu.UpdateDefaultPaymentMethod(ctx, created.ID)
	if err != nil {
		t.Fatalf("UpdateDefaultPaymentMethod: %v", err)
	}
	if *u.PMType != "sepa_debit" || *u.PMLastFour != "7061" || pm.PaymentMethod.SEPADebit.Last4 != "7061" {
		t.Fatalf("columns %v %v, payment method %+v", *u.PMType, *u.PMLastFour, pm.PaymentMethod.SEPADebit)
	}
	if ok, err := cu.HasPaymentMethod(ctx, "sepa_debit"); !ok || err != nil || !cu.HasDefaultPaymentMethod() {
		t.Fatalf("HasPaymentMethod(sepa_debit) = %v, %v", ok, err)
	}
}

func TestStripeDeleteTheDefaultPaymentMethod(t *testing.T) {
	ctx := t.Context()
	c, u := newStripeCustomer(t)
	cu := c.For(u)

	pm, err := cu.UpdateDefaultPaymentMethod(ctx, "pm_card_visa")
	if err != nil || !cu.HasDefaultPaymentMethod() {
		t.Fatalf("UpdateDefaultPaymentMethod: %v", err)
	}
	if err := pm.Delete(ctx); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	def, src, err := cu.DefaultPaymentMethod(ctx)
	if def != nil || src != nil || err != nil {
		t.Fatalf("DefaultPaymentMethod = %v, %v, %v", def, src, err)
	}
	if u.PMType != nil || u.PMLastFour != nil {
		t.Fatalf("columns = %v %v", u.PMType, u.PMLastFour)
	}
}

func TestStripeSetADefaultPaymentMethod(t *testing.T) {
	ctx := t.Context()
	c, u := newStripeCustomer(t)
	cu := c.For(u)

	pm, err := cu.UpdateDefaultPaymentMethod(ctx, "pm_card_visa")
	if err != nil || pm.PaymentMethod.Card.Brand != "visa" {
		t.Fatalf("UpdateDefaultPaymentMethod = %+v, %v", pm, err)
	}
	if again, err := cu.UpdateDefaultPaymentMethod(ctx, pm.PaymentMethod.ID); err != nil || again.PaymentMethod.ID != pm.PaymentMethod.ID {
		t.Fatalf("UpdateDefaultPaymentMethod again = %+v, %v", again, err)
	}
	def, _, err := cu.DefaultPaymentMethod(ctx)
	if err != nil || def == nil || def.PaymentMethod.Card.Last4 != "4242" || *u.PMType != "visa" || *u.PMLastFour != "4242" {
		t.Fatalf("DefaultPaymentMethod = %+v, %v", def, err)
	}
}

func TestStripeListAndDeleteAllPaymentMethods(t *testing.T) {
	ctx := t.Context()
	c, u := newStripeCustomer(t)
	cu := c.For(u)

	for _, id := range []string{"pm_card_visa", "pm_card_mastercard"} {
		if _, err := c.Stripe().V1PaymentMethods.Attach(ctx, id, &stripe.PaymentMethodAttachParams{Customer: stripe.String(cu.StripeID())}); err != nil {
			t.Fatalf("attach %s: %v", id, err)
		}
	}
	methods, err := cu.PaymentMethods(ctx, "", nil)
	if err != nil || len(methods) != 2 {
		t.Fatalf("PaymentMethods = %d, %v", len(methods), err)
	}
	if methods[0].PaymentMethod.Card.Brand != "mastercard" || methods[1].PaymentMethod.Card.Brand != "visa" {
		t.Fatalf("order = %s, %s", methods[0].PaymentMethod.Card.Brand, methods[1].PaymentMethod.Card.Brand)
	}
	if err := cu.DeletePaymentMethods(ctx, ""); err != nil {
		t.Fatalf("DeletePaymentMethods: %v", err)
	}
	if methods, err := cu.PaymentMethods(ctx, "", nil); len(methods) != 0 || err != nil {
		t.Fatalf("PaymentMethods after delete = %d, %v", len(methods), err)
	}
}

func TestStripeSyncDefaultPaymentMethodFromStripe(t *testing.T) {
	ctx := t.Context()
	c, u := newStripeCustomer(t)
	cu := c.For(u)

	pm, err := c.Stripe().V1PaymentMethods.Attach(ctx, "pm_card_visa", &stripe.PaymentMethodAttachParams{Customer: stripe.String(cu.StripeID())})
	if err != nil {
		t.Fatalf("attach: %v", err)
	}
	if _, err := cu.UpdateStripeCustomer(ctx, cashier.Options{"invoice_settings": cashier.Options{"default_payment_method": pm.ID}}); err != nil {
		t.Fatalf("set default: %v", err)
	}
	if u.PMType != nil {
		t.Fatalf("pm_type before sync = %v", *u.PMType)
	}
	if err := cu.UpdateDefaultPaymentMethodFromStripe(ctx); err != nil {
		t.Fatalf("UpdateDefaultPaymentMethodFromStripe: %v", err)
	}
	if *u.PMType != "visa" || *u.PMLastFour != "4242" {
		t.Fatalf("columns = %v %v", *u.PMType, *u.PMLastFour)
	}
}
