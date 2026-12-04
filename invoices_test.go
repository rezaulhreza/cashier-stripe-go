package cashier_test

import (
	"errors"
	"testing"

	cashier "github.com/rezaulhreza/cashier-stripe-go"
	"github.com/rezaulhreza/cashier-stripe-go/cashiertest"
	"github.com/stripe/stripe-go/v87"
)

// payingCustomer returns a fake client and a user whose Stripe customer has
// a default payment method.
func payingCustomer(t *testing.T, paymentMethod string) (*cashier.Cashier[*user], *cashiertest.FakeStripe, *user) {
	t.Helper()
	c, fake, u := fakeCustomer(t)
	if _, err := c.For(u).UpdateDefaultPaymentMethod(t.Context(), paymentMethod); err != nil {
		t.Fatalf("UpdateDefaultPaymentMethod: %v", err)
	}
	return c, fake, u
}

func TestInvoicingNeedsAStripeCustomer(t *testing.T) {
	t.Parallel()
	c, fake := cashiertest.New[*user](t, storeWithKey1())
	cu := c.For(&user{ID: 1})
	if _, err := cu.Invoice(t.Context(), nil); !errors.Is(err, cashier.ErrInvalidCustomer) {
		t.Fatalf("Invoice = %v, want ErrInvalidCustomer", err)
	}
	if _, err := cu.Tab(t.Context(), "Conference ticket", 100, nil); !errors.Is(err, cashier.ErrInvalidCustomer) {
		t.Fatalf("Tab = %v, want ErrInvalidCustomer", err)
	}
	if inv, err := cu.UpcomingInvoice(t.Context(), nil); inv != nil || err != nil {
		t.Fatalf("UpcomingInvoice = %v, %v", inv, err)
	}
	if list, err := cu.Invoices(t.Context(), nil); list != nil || err != nil {
		t.Fatalf("Invoices = %v, %v", list, err)
	}
	if n := len(fake.Requests()); n != 0 {
		t.Fatalf("%d requests sent", n)
	}
}

func TestInvoicesCanBeCreated(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	c, _, u := fakeCustomer(t)
	inv, err := c.For(u).CreateInvoice(ctx, nil)
	if err != nil {
		t.Fatalf("CreateInvoice: %v", err)
	}
	if inv.RawTotal() != 0 || !inv.IsDraft() || inv.Owner() != u {
		t.Fatalf("invoice = %+v", inv.Invoice)
	}
	if _, err := inv.Tab(ctx, "Conference ticket", 49900, nil); err != nil {
		t.Fatalf("Tab: %v", err)
	}
	if inv.RawTotal() != 49900 {
		t.Fatalf("total after Tab = %d", inv.RawTotal())
	}
	if _, err := inv.TabPrice(ctx, "price_missing", 1, nil); err == nil {
		t.Fatal("TabPrice with an unknown price succeeded")
	}
}

func TestCustomerCanBeInvoiced(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	c, fake, u := payingCustomer(t, "pm_card_visa")
	cu := c.For(u)
	inv, err := cu.InvoiceFor(ctx, "Conference ticket", 49900, nil, nil)
	if err != nil {
		t.Fatalf("InvoiceFor: %v", err)
	}
	if inv.Invoice.Total != 49900 || !inv.IsPaid() || inv.AmountPaid() != "$499.00" {
		t.Fatalf("invoice = %+v", inv.Invoice)
	}
	items, err := inv.InvoiceItems(ctx)
	if err != nil || len(items) != 1 || items[0].LineItem.Description != "Conference ticket" || items[0].Total() != "$499.00" {
		t.Fatalf("InvoiceItems = %v, %v", items, err)
	}
	if subs, _ := inv.Subscriptions(ctx); len(subs) != 0 {
		t.Fatalf("Subscriptions = %d lines", len(subs))
	}
	var create cashiertest.Request
	for _, r := range fake.Requests() {
		if r.Method == "POST" && r.Path == "/v1/invoices" {
			create = r
		}
	}
	if create.Params.Get("pending_invoice_items_behavior") != "include" || create.Params.Get("currency") != "usd" {
		t.Fatalf("create request = %v", create.Params)
	}

	payments, err := inv.Payments(ctx)
	if err != nil || len(payments) != 1 || !payments[0].IsCompleted() || payments[0].Amount() != "$499.00" {
		t.Fatalf("Payments = %v, %v", payments, err)
	}
	pi := payments[0].InvoicePayment.Payment.PaymentIntent.ID
	refund, err := cu.Refund(ctx, pi, nil)
	if err != nil || refund.Amount != 49900 {
		t.Fatalf("Refund = %+v, %v", refund, err)
	}
	if byIntent, err := cu.InvoicePaymentsForPaymentIntent(ctx, pi); err != nil || len(byIntent) != 1 {
		t.Fatalf("InvoicePaymentsForPaymentIntent = %v, %v", byIntent, err)
	}
	if latest, err := inv.LatestPayment(ctx); err != nil || latest.PaymentIntent.ID != pi || !latest.IsSucceeded() {
		t.Fatalf("LatestPayment = %+v, %v", latest, err)
	}
}

func TestCustomerCanBeInvoicedWithAPrice(t *testing.T) {
	t.Parallel()
	c, fake, u := payingCustomer(t, "pm_card_visa")
	fake.AddPrice("price_shirt", "prod_shirt", 499)
	inv, err := c.For(u).InvoicePrice(t.Context(), "price_shirt", 2, nil, nil)
	if err != nil || inv.Invoice.Total != 998 {
		t.Fatalf("InvoicePrice = %+v, %v", inv, err)
	}
	lines, err := inv.InvoiceLineItems(t.Context(), nil)
	if err != nil || len(lines) != 1 || lines[0].PriceID() != "price_shirt" || lines[0].UnitAmount() != 499 {
		t.Fatalf("lines = %v, %v", lines, err)
	}
}

func TestCustomerCanBeInvoicedWithInlinePriceData(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	c, _, u := payingCustomer(t, "pm_card_visa")
	inv, err := c.For(u).InvoiceFor(ctx, "T-shirt", 599, cashier.Options{
		"price_data": cashier.Options{"product": "prod_shirt", "tax_behavior": "exclusive"},
	}, nil)
	if err != nil || inv.Invoice.Total != 599 {
		t.Fatalf("InvoiceFor = %+v, %v", inv, err)
	}
	lines, err := inv.InvoiceLineItems(ctx, nil)
	if err != nil || len(lines) == 0 {
		t.Fatalf("InvoiceLineItems = %v, %v", lines, err)
	}
	if behaviour, err := lines[0].TaxBehavior(ctx); behaviour != "exclusive" || err != nil {
		t.Fatalf("TaxBehavior = %q, %v", behaviour, err)
	}
}

func TestCustomerCanBeInvoicedWithQuantity(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	c, _, u := payingCustomer(t, "pm_card_visa")
	cu := c.For(u)
	inv, err := cu.InvoiceFor(ctx, "Conference ticket", 1000, cashier.Options{"quantity": 5}, nil)
	if err != nil || inv.Invoice.Total != 5000 {
		t.Fatalf("InvoiceFor = %+v, %v", inv, err)
	}
	item, err := cu.Tab(ctx, "Conference ticket", 0, cashier.Options{"unit_amount_decimal": 1000, "quantity": 2})
	if err != nil || item.Pricing.UnitAmountDecimal.String() != "1000" || item.Quantity != 2 {
		t.Fatalf("Tab = %+v, %v", item, err)
	}
}

func TestTabNeedsPriceDataWithAutomaticTax(t *testing.T) {
	t.Parallel()
	fake := cashiertest.NewFakeStripe()
	c, err := cashier.New[*user](cashier.Config{Secret: "sk_test_fake", Backends: fake.Backends(), CalculateTaxes: true}, storeWithKey1())
	if err != nil {
		t.Fatal(err)
	}
	u := &user{ID: 1}
	u.StripeID = ptr("cus_1")
	if _, err := c.For(u).Tab(t.Context(), "Conference ticket", 100, nil); !errors.Is(err, cashier.ErrInvalidArgument) {
		t.Fatalf("Tab = %v, want ErrInvalidArgument", err)
	}
}

func TestFindInvoice(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	c, _, u := payingCustomer(t, "pm_card_visa")
	inv, err := c.For(u).InvoiceFor(ctx, "Conference ticket", 49900, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	found, err := c.For(u).FindInvoice(ctx, inv.Invoice.ID)
	if err != nil || found.RawTotal() != 49900 {
		t.Fatalf("FindInvoice = %+v, %v", found, err)
	}
	if missing, err := c.For(u).FindInvoice(ctx, "in_unknown"); missing != nil || err != nil {
		t.Fatalf("FindInvoice(unknown) = %v, %v", missing, err)
	}

	other := &user{ID: 2}
	c.Store().(*cashiertest.MemoryStore).AddBillable(int64(2))
	if _, err := c.For(other).CreateAsStripeCustomer(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := c.For(other).FindInvoice(ctx, inv.Invoice.ID); !errors.Is(err, cashier.ErrInvalidInvoice) {
		t.Fatalf("FindInvoice of another customer = %v, want ErrInvalidInvoice", err)
	}
}

func TestInvoicesList(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	c, _, u := payingCustomer(t, "pm_card_visa")
	cu := c.For(u)
	if _, err := cu.InvoiceFor(ctx, "First", 1000, nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := cu.Tab(ctx, "Second", 2000, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := cu.CreateInvoice(ctx, cashier.Options{"pending_invoice_items_behavior": "include"}); err != nil {
		t.Fatal(err)
	}
	paid, err := cu.Invoices(ctx, nil)
	if err != nil || len(paid) != 1 || paid[0].RawTotal() != 1000 {
		t.Fatalf("Invoices = %v, %v", paid, err)
	}
	all, err := cu.InvoicesIncludingPending(ctx, nil)
	if err != nil || len(all) != 2 || all[0].RawTotal() != 2000 || !all[0].IsDraft() {
		t.Fatalf("InvoicesIncludingPending = %v, %v", all, err)
	}
}

func TestInvoiceStates(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	c, _, u := payingCustomer(t, "pm_card_visa")
	cu := c.For(u)
	newDraft := func() *cashier.Invoice {
		if _, err := cu.Tab(ctx, "Consulting", 1500, nil); err != nil {
			t.Fatal(err)
		}
		inv, err := cu.CreateInvoice(ctx, cashier.Options{"pending_invoice_items_behavior": "include"})
		if err != nil {
			t.Fatal(err)
		}
		return inv
	}

	inv := newDraft()
	if err := inv.Finalize(ctx, nil); err != nil || !inv.IsOpen() || !inv.HasEndingBalance() {
		t.Fatalf("Finalize: %v, status %s", err, inv.Invoice.Status)
	}
	if err := inv.Void(ctx, nil); err != nil || !inv.IsVoid() {
		t.Fatalf("Void: %v, status %s", err, inv.Invoice.Status)
	}

	inv = newDraft()
	if err := inv.Finalize(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if err := inv.MarkUncollectible(ctx, nil); err != nil || !inv.IsUncollectible() {
		t.Fatalf("MarkUncollectible: %v, status %s", err, inv.Invoice.Status)
	}

	inv = newDraft()
	if err := inv.Delete(ctx, nil); err != nil || !inv.Invoice.Deleted {
		t.Fatalf("Delete: %v, %+v", err, inv.Invoice)
	}
}

func TestInvoiceSentForPayment(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	c, _, u := fakeCustomer(t)
	cu := c.For(u)
	if _, err := cu.Tab(ctx, "Consulting", 1500, nil); err != nil {
		t.Fatal(err)
	}
	inv, err := cu.Invoice(ctx, cashier.Options{"collection_method": "send_invoice", "days_until_due": 30})
	if err != nil {
		t.Fatalf("Invoice: %v", err)
	}
	if !inv.SendsInvoice() || inv.ChargesAutomatically() || !inv.IsOpen() || inv.DueDate() == nil {
		t.Fatalf("invoice = %+v", inv.Invoice)
	}
}

func TestInvoicePaymentNeedsTheCustomer(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	c, _, u := payingCustomer(t, "pm_card_threeDSecure2Required")
	inv, err := c.For(u).InvoiceFor(ctx, "Consulting", 1500, nil, nil)
	var incomplete *cashier.IncompletePaymentError
	if !errors.As(err, &incomplete) || !incomplete.Payment.RequiresAction() {
		t.Fatalf("InvoiceFor = %v, want an IncompletePaymentError", err)
	}
	if inv == nil || !inv.IsOpen() {
		t.Fatalf("invoice = %+v", inv)
	}

	c, _, u = payingCustomer(t, "pm_card_chargeDeclined")
	inv, err = c.For(u).InvoiceFor(ctx, "Consulting", 1500, nil, nil)
	if !errors.As(err, &incomplete) || !incomplete.Payment.RequiresPaymentMethod() || inv == nil {
		t.Fatalf("declined InvoiceFor = %v, want an IncompletePaymentError", err)
	}
	var se *stripe.Error
	if errors.As(err, &se) {
		t.Fatalf("declined InvoiceFor returned the card error as well: %v", err)
	}
}

func TestUpcomingInvoice(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	c, fake, u := payingCustomer(t, "pm_card_visa")
	cu := c.For(u)
	if inv, err := cu.UpcomingInvoice(ctx, nil); inv != nil || err != nil {
		t.Fatalf("UpcomingInvoice with nothing to invoice = %v, %v", inv, err)
	}

	fake.AddPrice("price_basic", "prod_app", 1000)
	fake.AddPrice("price_pro", "prod_app", 2000)
	sub, err := cu.NewSubscription("default", "price_basic").Create(ctx, "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	inv, err := cu.UpcomingInvoice(ctx, nil)
	if err != nil || inv == nil || inv.RawTotal() != 1000 || inv.SubscriptionID() != sub.StripeID {
		t.Fatalf("UpcomingInvoice = %+v, %v", inv, err)
	}
	if err := inv.Refresh(ctx); err != nil || inv.RawTotal() != 1000 {
		t.Fatalf("Refresh of a preview: %v", err)
	}
	if err := inv.Pay(ctx, nil); !errors.Is(err, cashier.ErrInvalidInvoice) {
		t.Fatalf("Pay of a preview = %v, want ErrInvalidInvoice", err)
	}

	subInv, err := sub.UpcomingInvoice(ctx, nil)
	if err != nil || subInv.RawTotal() != 1000 {
		t.Fatalf("Subscription.UpcomingInvoice = %+v, %v", subInv, err)
	}
	preview, err := sub.PreviewInvoice(ctx, []string{"price_pro"}, nil)
	if err != nil || preview.RawTotal() != 2000 {
		t.Fatalf("PreviewInvoice = %+v, %v", preview, err)
	}
	lines, err := preview.InvoiceLineItems(ctx, nil)
	if err != nil || len(lines) != 1 || lines[0].PriceID() != "price_pro" {
		t.Fatalf("preview lines = %v, %v", lines, err)
	}
	if _, err := sub.PreviewInvoice(ctx, nil, nil); !errors.Is(err, cashier.ErrInvalidArgument) {
		t.Fatalf("PreviewInvoice without prices = %v", err)
	}
}

func TestSubscriptionInvoices(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	c, fake, u := payingCustomer(t, "pm_card_visa")
	cu := c.For(u)
	fake.AddPrice("price_basic", "prod_app", 1000)
	sub, err := cu.NewSubscription("default", "price_basic").Create(ctx, "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}

	latest, err := sub.LatestInvoice(ctx)
	if err != nil || latest == nil || !latest.IsPaid() || latest.RawTotal() != 1000 {
		t.Fatalf("LatestInvoice = %+v, %v", latest, err)
	}
	lines, err := latest.Subscriptions(ctx)
	if err != nil || len(lines) != 1 || lines[0].SubscriptionID() != sub.StripeID {
		t.Fatalf("subscription lines = %v, %v", lines, err)
	}
	payment, err := sub.LatestPayment(ctx)
	if err != nil || payment == nil || payment.RawAmount() != 1000 {
		t.Fatalf("LatestPayment = %+v, %v", payment, err)
	}
	invoices, err := sub.Invoices(ctx, nil)
	if err != nil || len(invoices) != 1 || invoices[0].Invoice.ID != latest.Invoice.ID {
		t.Fatalf("Invoices = %v, %v", invoices, err)
	}
	if pending, err := sub.InvoicesIncludingPending(ctx, nil); err != nil || len(pending) != 1 {
		t.Fatalf("InvoicesIncludingPending = %v, %v", pending, err)
	}

	if _, err := cu.Tab(ctx, "Set-up fee", 500, nil); err != nil {
		t.Fatal(err)
	}
	inv, err := sub.Invoice(ctx, nil)
	if err != nil || !inv.IsPaid() || inv.SubscriptionID() != sub.StripeID {
		t.Fatalf("Subscription.Invoice = %+v, %v", inv, err)
	}

	loose, err := c.Subscriptions(ctx, cashier.SubscriptionQuery{StripeID: sub.StripeID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := loose[0].LatestInvoice(ctx); !errors.Is(err, cashier.ErrDetached) {
		t.Fatalf("LatestInvoice without an owner = %v, want ErrDetached", err)
	}
}
