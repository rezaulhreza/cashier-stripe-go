package invoicepdf

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
	"time"

	cashier "github.com/rezaulhreza/cashier-stripe-go"
	"github.com/rezaulhreza/cashier-stripe-go/cashiertest"
	"github.com/stripe/stripe-go/v87"
)

// TestStripeInvoiceRendersAsPDF calls the real Stripe API in test mode and
// skips without STRIPE_SECRET.
func TestStripeInvoiceRendersAsPDF(t *testing.T) {
	key := strings.TrimSpace(os.Getenv("STRIPE_SECRET"))
	if key == "" {
		t.Skip("needs STRIPE_SECRET (Stripe test mode)")
	}
	if !strings.HasPrefix(key, "sk_test_") && !strings.HasPrefix(key, "rk_test_") {
		t.Fatal("STRIPE_SECRET is not a test-mode key")
	}
	cfg, err := cashier.ConfigFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	store := cashiertest.NewMemoryStore()
	store.AddBillable(int64(1))
	c, err := cashier.New[*testUser](cfg, store)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	u := &testUser{ID: 1}
	cu := c.For(u)
	if _, err := cu.CreateAsStripeCustomer(ctx, cashier.Options{
		"name": "Ada Lovelace", "email": "ada@example.com",
		"address": cashier.Options{"line1": "221B Baker Street", "city": "London", "postal_code": "NW1 6XE", "country": "GB"},
	}); err != nil {
		t.Fatalf("CreateAsStripeCustomer: %v", err)
	}
	coupon, err := c.Stripe().V1Coupons.Create(ctx, &stripe.CouponCreateParams{
		Name: stripe.String("Launch offer"), PercentOff: stripe.Float64(10), Duration: stripe.String("once"),
	})
	if err != nil {
		t.Fatalf("create coupon: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if _, err := c.Stripe().V1Coupons.Delete(ctx, coupon.ID, nil); err != nil {
			t.Errorf("delete coupon: %v", err)
		}
		if _, err := c.Stripe().V1Customers.Delete(ctx, cu.StripeID(), nil); err != nil {
			t.Errorf("delete customer: %v", err)
		}
	})

	inv, err := cu.CreateInvoice(ctx, cashier.Options{"collection_method": "send_invoice", "days_until_due": 14})
	if err != nil {
		t.Fatalf("CreateInvoice: %v", err)
	}
	if _, err := inv.Tab(ctx, "Conference ticket", 49900, nil); err != nil {
		t.Fatalf("Tab: %v", err)
	}
	if _, err := inv.Tab(ctx, "Workshop", 10000, nil); err != nil {
		t.Fatalf("Tab: %v", err)
	}
	if err := inv.ApplyCoupon(ctx, coupon.ID, nil); err != nil {
		t.Fatalf("ApplyCoupon: %v", err)
	}
	if err := inv.Finalize(ctx, nil); err != nil {
		t.Fatalf("Finalize: %v", err)
	}

	var buf bytes.Buffer
	if err := Render(ctx, &buf, inv, Options{}); err != nil {
		t.Fatalf("Render: %v", err)
	}
	got := parsePDF(t, buf.Bytes())
	wantText(t, got.all(),
		"Invoice number\n"+inv.Invoice.Number, "Ada Lovelace", "221B Baker Street", "London, NW1 6XE",
		"Conference ticket", "$499.00", "Workshop", "$100.00", "Subtotal\n$599.00",
		"Launch offer (10% off)\n-$59.90", "Total\n$539.10", "Amount due\n$539.10", "Status\nOpen",
	)
	if FileName(inv) != "invoice-"+inv.Date().Format("2006-01-02")+"-"+inv.Invoice.Number+".pdf" {
		t.Errorf("FileName = %q", FileName(inv))
	}
}
