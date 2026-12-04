package cashier_test

import (
	"errors"
	"testing"

	cashier "github.com/rezaulhreza/cashier-stripe-go"
	"github.com/stripe/stripe-go/v87"
)

// These tests call the real Stripe API in test mode and skip without
// STRIPE_SECRET.

// newStripePayingCustomer returns a client and a user whose Stripe customer
// pays with a Visa test card by default.
func newStripePayingCustomer(t *testing.T) (*cashier.Cashier[*stripeUser], *stripeUser) {
	t.Helper()
	c, u := newStripeCustomer(t)
	if _, err := c.For(u).UpdateDefaultPaymentMethod(t.Context(), "pm_card_visa"); err != nil {
		t.Fatalf("UpdateDefaultPaymentMethod: %v", err)
	}
	return c, u
}

func TestStripeInvoicesCanBeCreated(t *testing.T) {
	ctx := t.Context()
	c, u := newStripeCustomer(t)
	inv, err := c.For(u).CreateInvoice(ctx, nil)
	if err != nil || inv.RawTotal() != 0 {
		t.Fatalf("CreateInvoice = %+v, %v", inv, err)
	}
	if _, err := inv.Tab(ctx, "Conference ticket", 49900, nil); err != nil {
		t.Fatalf("Tab: %v", err)
	}
	if inv.RawTotal() != 49900 {
		t.Fatalf("total after Tab = %d", inv.RawTotal())
	}
}

func TestStripeCustomerCanBeInvoiced(t *testing.T) {
	ctx := t.Context()
	c, u := newStripePayingCustomer(t)
	cu := c.For(u)
	inv, err := cu.InvoiceFor(ctx, "Conference ticket", 1000, nil, nil)
	if err != nil || inv.Invoice.Total != 1000 || !inv.IsPaid() {
		t.Fatalf("InvoiceFor = %+v, %v", inv, err)
	}
	invoices, err := cu.Invoices(ctx, nil)
	if err != nil || len(invoices) != 1 || invoices[0].Total() != "$10.00" {
		t.Fatalf("Invoices = %v, %v", invoices, err)
	}
	items, err := invoices[0].InvoiceItems(ctx)
	if err != nil || len(items) != 1 || items[0].LineItem.Description != "Conference ticket" {
		t.Fatalf("InvoiceItems = %v, %v", items, err)
	}

	payments, err := inv.Payments(ctx)
	if err != nil || len(payments) == 0 {
		t.Fatalf("Payments = %v, %v", payments, err)
	}
	last := payments[len(payments)-1].InvoicePayment
	if last.Payment == nil || last.Payment.Type != "payment_intent" || last.Payment.PaymentIntent == nil {
		t.Fatalf("last payment = %+v", last.Payment)
	}
	refund, err := cu.Refund(ctx, last.Payment.PaymentIntent.ID, nil)
	if err != nil || refund.Amount != 1000 {
		t.Fatalf("Refund = %+v, %v", refund, err)
	}
}

func TestStripeCustomerCanBeInvoicedWithAPrice(t *testing.T) {
	ctx := t.Context()
	c, u := newStripePayingCustomer(t)
	price, err := c.Stripe().V1Prices.Create(ctx, &stripe.PriceCreateParams{
		Currency: stripe.String("usd"), UnitAmount: stripe.Int64(499),
		ProductData: &stripe.PriceCreateProductDataParams{Name: stripe.String("T-shirt")},
	})
	if err != nil {
		t.Fatalf("create price: %v", err)
	}
	inv, err := c.For(u).InvoicePrice(ctx, price.ID, 2, nil, nil)
	if err != nil || inv.Invoice.Total != 998 {
		t.Fatalf("InvoicePrice = %+v, %v", inv, err)
	}
	lines, err := inv.InvoiceLineItems(ctx, nil)
	if err != nil || len(lines) != 1 || lines[0].PriceID() != price.ID {
		t.Fatalf("lines = %v, %v", lines, err)
	}
	if p, err := lines[0].Price(ctx); err != nil || p == nil || p.UnitAmount != 499 {
		t.Fatalf("Price = %+v, %v", p, err)
	}
}

func TestStripeCustomerCanBeInvoicedWithInlinePriceData(t *testing.T) {
	ctx := t.Context()
	c, u := newStripePayingCustomer(t)
	product, err := c.Stripe().V1Products.Create(ctx, &stripe.ProductCreateParams{Name: stripe.String("Test product")})
	if err != nil {
		t.Fatalf("create product: %v", err)
	}
	inv, err := c.For(u).InvoiceFor(ctx, "T-shirt", 599, cashier.Options{
		"price_data": cashier.Options{"product": product.ID, "tax_behavior": "exclusive"},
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

func TestStripeFindInvoice(t *testing.T) {
	ctx := t.Context()
	c, u := newStripePayingCustomer(t)
	inv, err := c.For(u).InvoiceFor(ctx, "Conference ticket", 49900, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	found, err := c.For(u).FindInvoice(ctx, inv.Invoice.ID)
	if err != nil || found.RawTotal() != 49900 {
		t.Fatalf("FindInvoice = %+v, %v", found, err)
	}
	otherClient, other := newStripeCustomer(t)
	if _, err := otherClient.For(other).FindInvoice(ctx, inv.Invoice.ID); !errors.Is(err, cashier.ErrInvalidInvoice) {
		t.Fatalf("FindInvoice of another customer = %v, want ErrInvalidInvoice", err)
	}
}

func TestStripeCustomerCanBeInvoicedWithQuantity(t *testing.T) {
	ctx := t.Context()
	c, u := newStripePayingCustomer(t)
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

func TestStripeUpcomingInvoiceIsNilWhenStripeRefuses(t *testing.T) {
	c, u := newStripeCustomer(t)
	if inv, err := c.For(u).UpcomingInvoice(t.Context(), nil); inv != nil || err != nil {
		t.Fatalf("UpcomingInvoice = %v, %v", inv, err)
	}
}

func TestStripeSubscriptionInvoices(t *testing.T) {
	ctx := t.Context()
	u := &stripeUser{Name: "Ada Lovelace", Email: "ada@example.com"}
	c := newStripeClient(t, u)
	prices := newStripePrices(t, c)
	cu := c.For(u)
	sub, err := cu.NewSubscription("main", prices.basic).Create(ctx, "pm_card_visa", nil, nil)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	latest, err := sub.LatestInvoice(ctx)
	if err != nil || latest == nil || !latest.IsPaid() || latest.RawTotal() != 1000 || latest.SubscriptionID() != sub.StripeID {
		t.Fatalf("LatestInvoice = %+v, %v", latest, err)
	}
	if invoices, err := sub.Invoices(ctx, nil); err != nil || len(invoices) != 1 {
		t.Fatalf("Invoices = %v, %v", invoices, err)
	}
	upcoming, err := sub.UpcomingInvoice(ctx, nil)
	if err != nil || upcoming == nil || upcoming.RawTotal() != 1000 {
		t.Fatalf("UpcomingInvoice = %+v, %v", upcoming, err)
	}
	estimated, err := cu.WithTaxIPAddress("8.8.8.8").WithTaxAddress("US", "10001", "NY").UpcomingInvoice(ctx, nil)
	if err != nil || estimated == nil || estimated.RawTotal() != 1000 {
		t.Fatalf("UpcomingInvoice with a tax estimate = %+v, %v", estimated, err)
	}
	preview, err := sub.PreviewInvoice(ctx, []string{prices.premium}, nil)
	if err != nil || preview == nil {
		t.Fatalf("PreviewInvoice = %+v, %v", preview, err)
	}
	lines, err := preview.InvoiceLineItems(ctx, nil)
	if err != nil || len(lines) == 0 {
		t.Fatalf("preview lines = %v, %v", lines, err)
	}
	if err := latest.ExpandDetails(ctx); err != nil || latest.Invoice.Payments == nil {
		t.Fatalf("ExpandDetails: %v", err)
	}
}
