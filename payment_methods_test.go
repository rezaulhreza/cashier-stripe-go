package cashier_test

import (
	"errors"
	"testing"

	cashier "github.com/rezaulhreza/cashier-stripe-go"
	"github.com/rezaulhreza/cashier-stripe-go/cashiertest"
	"github.com/stripe/stripe-go/v87"
)

// fakeCustomer returns a client on a fake Stripe and a user with a Stripe
// customer.
func fakeCustomer(t *testing.T) (*cashier.Cashier[*user], *cashiertest.FakeStripe, *user) {
	t.Helper()
	c, fake := cashiertest.New[*user](t, storeWithKey1())
	u := &user{ID: 1, Name: "Ada Lovelace", Email: "ada@example.com"}
	if _, err := c.For(u).CreateAsStripeCustomer(t.Context(), nil); err != nil {
		t.Fatalf("CreateAsStripeCustomer: %v", err)
	}
	return c, fake, u
}

func TestSetupIntents(t *testing.T) {
	t.Parallel()
	c, _, u := fakeCustomer(t)
	cu := c.For(u)
	si, err := cu.CreateSetupIntent(t.Context(), cashier.Options{"usage": "on_session"})
	if err != nil {
		t.Fatalf("CreateSetupIntent: %v", err)
	}
	if si.Customer == nil || si.Customer.ID != cu.StripeID() || si.ClientSecret == "" || si.Usage != "on_session" {
		t.Fatalf("setup intent = %+v", si)
	}
	found, err := cu.FindSetupIntent(t.Context(), si.ID, nil)
	if err != nil || found.ID != si.ID {
		t.Fatalf("FindSetupIntent = %+v, %v", found, err)
	}

	guest, _ := cashiertest.New[*user](t, storeWithKey1())
	si, err = guest.For(&user{ID: 1}).CreateSetupIntent(t.Context(), nil)
	if err != nil || si.Customer != nil {
		t.Fatalf("without a customer: %+v, %v", si, err)
	}
}

func TestAddAndDeletePaymentMethods(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	c, _, u := fakeCustomer(t)
	cu := c.For(u)

	pm, err := cu.AddPaymentMethod(ctx, "pm_card_visa")
	if err != nil {
		t.Fatalf("AddPaymentMethod: %v", err)
	}
	if pm.PaymentMethod.Card.Brand != "visa" || pm.PaymentMethod.Card.Last4 != "4242" || pm.Owner() != u {
		t.Fatalf("payment method = %+v", pm.PaymentMethod)
	}
	if ok, err := cu.HasPaymentMethod(ctx, ""); !ok || err != nil {
		t.Fatalf("HasPaymentMethod = %v, %v", ok, err)
	}
	if cu.HasDefaultPaymentMethod() {
		t.Fatal("HasDefaultPaymentMethod after adding one")
	}
	if ok, _ := cu.HasPaymentMethod(ctx, "sepa_debit"); ok {
		t.Fatal("HasPaymentMethod(sepa_debit) = true")
	}

	if err := cu.DeletePaymentMethod(ctx, pm.PaymentMethod.ID); err != nil {
		t.Fatalf("DeletePaymentMethod: %v", err)
	}
	if methods, err := cu.PaymentMethods(ctx, "", nil); len(methods) != 0 || err != nil {
		t.Fatalf("PaymentMethods after delete = %d, %v", len(methods), err)
	}
}

func TestDeleteTheDefaultPaymentMethod(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	c, _, u := fakeCustomer(t)
	cu := c.For(u)

	pm, err := cu.UpdateDefaultPaymentMethod(ctx, "pm_card_visa")
	if err != nil {
		t.Fatalf("UpdateDefaultPaymentMethod: %v", err)
	}
	if !cu.HasDefaultPaymentMethod() {
		t.Fatal("no default payment method")
	}
	if err := pm.Delete(ctx); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	def, src, err := cu.DefaultPaymentMethod(ctx)
	if def != nil || src != nil || err != nil {
		t.Fatalf("DefaultPaymentMethod = %v, %v, %v", def, src, err)
	}
	if u.PMType != nil || u.PMLastFour != nil || cu.HasDefaultPaymentMethod() {
		t.Fatalf("columns = %v %v", u.PMType, u.PMLastFour)
	}
	stored, err := c.Store().FindBillableByStripeID(ctx, cu.StripeID())
	if err != nil || stored.PMType != nil {
		t.Fatalf("stored record = %+v, %v", stored, err)
	}
}

func TestDefaultPaymentMethod(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	c, _, u := fakeCustomer(t)
	cu := c.For(u)

	if _, err := cu.UpdateDefaultPaymentMethod(ctx, "pm_card_visa"); err != nil {
		t.Fatalf("UpdateDefaultPaymentMethod: %v", err)
	}
	// Setting the same default again changes nothing.
	if _, err := cu.UpdateDefaultPaymentMethod(ctx, "pm_card_visa"); err != nil {
		t.Fatalf("UpdateDefaultPaymentMethod again: %v", err)
	}
	pm, src, err := cu.DefaultPaymentMethod(ctx)
	if err != nil || src != nil || pm == nil {
		t.Fatalf("DefaultPaymentMethod = %v, %v, %v", pm, src, err)
	}
	if pm.PaymentMethod.Card.Brand != "visa" || *u.PMType != "visa" || *u.PMLastFour != "4242" {
		t.Fatalf("default = %+v, columns %v %v", pm.PaymentMethod.Card, *u.PMType, *u.PMLastFour)
	}

	none := c.For(&user{ID: 2})
	if pm, src, err := none.DefaultPaymentMethod(ctx); pm != nil || src != nil || err != nil {
		t.Fatalf("without a customer = %v, %v, %v", pm, src, err)
	}
}

func TestPaymentMethodsAreListedNewestFirst(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	c, _, u := fakeCustomer(t)
	cu := c.For(u)
	for _, id := range []string{"pm_card_visa", "pm_card_mastercard"} {
		if _, err := cu.AddPaymentMethod(ctx, id); err != nil {
			t.Fatalf("AddPaymentMethod(%s): %v", id, err)
		}
	}
	methods, err := cu.PaymentMethods(ctx, "card", nil)
	if err != nil || len(methods) != 2 {
		t.Fatalf("PaymentMethods = %d, %v", len(methods), err)
	}
	if methods[0].PaymentMethod.Card.Brand != "mastercard" || methods[1].PaymentMethod.Card.Brand != "visa" {
		t.Fatalf("order = %s, %s", methods[0].PaymentMethod.Card.Brand, methods[1].PaymentMethod.Card.Brand)
	}
	if limited, _ := cu.PaymentMethods(ctx, "", cashier.Options{"limit": 1}); len(limited) != 1 {
		t.Fatalf("limit 1 gave %d", len(limited))
	}

	if err := cu.DeletePaymentMethods(ctx, ""); err != nil {
		t.Fatalf("DeletePaymentMethods: %v", err)
	}
	if methods, _ := cu.PaymentMethods(ctx, "", nil); len(methods) != 0 {
		t.Fatalf("%d payment methods left", len(methods))
	}
}

func TestFindPaymentMethod(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	c, _, u := fakeCustomer(t)
	cu := c.For(u)
	if _, err := cu.AddPaymentMethod(ctx, "pm_card_visa"); err != nil {
		t.Fatal(err)
	}
	pm, err := cu.FindPaymentMethod(ctx, "pm_card_visa")
	if err != nil || pm == nil || pm.PaymentMethod.ID != "pm_card_visa" {
		t.Fatalf("FindPaymentMethod = %v, %v", pm, err)
	}
	if pm, err := cu.FindPaymentMethod(ctx, "card_unknown"); pm != nil || err != nil {
		t.Fatalf("unknown payment method = %v, %v", pm, err)
	}
	if _, err := cu.FindPaymentMethod(ctx, "pm_card_mastercard"); !errors.Is(err, cashier.ErrInvalidPaymentMethod) {
		t.Fatalf("unattached payment method = %v, want ErrInvalidPaymentMethod", err)
	}
}

func TestPaymentMethodsNeedACustomer(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	c, fake := cashiertest.New[*user](t, storeWithKey1())
	cu := c.For(&user{ID: 1})
	if methods, err := cu.PaymentMethods(ctx, "", nil); methods != nil || err != nil {
		t.Fatalf("PaymentMethods = %v, %v", methods, err)
	}
	if _, err := cu.AddPaymentMethod(ctx, "pm_card_visa"); !errors.Is(err, cashier.ErrInvalidCustomer) {
		t.Fatalf("AddPaymentMethod = %v, want ErrInvalidCustomer", err)
	}
	if err := cu.DeletePaymentMethod(ctx, "pm_card_visa"); !errors.Is(err, cashier.ErrInvalidCustomer) {
		t.Fatalf("DeletePaymentMethod = %v, want ErrInvalidCustomer", err)
	}
	if n := len(fake.Requests()); n != 0 {
		t.Fatalf("%d requests sent", n)
	}
	if err := (&cashier.PaymentMethod{PaymentMethod: &stripe.PaymentMethod{ID: "pm_1"}}).Delete(ctx); !errors.Is(err, cashier.ErrDetached) {
		t.Fatalf("Delete on a hand-built value = %v, want ErrDetached", err)
	}
}

// Stripe no longer lets new card sources be created, so a stub server stands
// in for a customer that still has one.
func TestDefaultPaymentMethodReturnsALegacySource(t *testing.T) {
	t.Parallel()
	fake := newFakeStripe(t)
	fake.on("GET", "/v1/customers/cus_1", 200, `{"id":"cus_1","object":"customer","invoice_settings":{"default_payment_method":null},
		"default_source":{"id":"card_1","object":"card","brand":"Visa","last4":"4242"}}`)
	c := cashiertest.NewCashier[*user](t, fake.url(), storeWithKey1())
	u := &user{ID: 1}
	u.StripeID = ptr("cus_1")
	pm, src, err := c.For(u).DefaultPaymentMethod(t.Context())
	if err != nil || pm != nil || src == nil || src.Card == nil {
		t.Fatalf("DefaultPaymentMethod = %v, %+v, %v", pm, src, err)
	}
	if src.Card.Brand != "Visa" || src.Card.Last4 != "4242" {
		t.Fatalf("source card = %s %s", src.Card.Brand, src.Card.Last4)
	}
	if q := fake.requests()[0].Form; q.Get("expand[0]") != "default_source" || q.Get("expand[1]") != "invoice_settings.default_payment_method" {
		t.Fatalf("query = %v", q)
	}
}
