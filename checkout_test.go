package cashier_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
	"time"

	cashier "github.com/rezaulhreza/cashier-stripe-go"
	"github.com/rezaulhreza/cashier-stripe-go/cashiertest"
)

// lastCheckoutRequest returns the parameters of the last Checkout session
// request.
func lastCheckoutRequest(t *testing.T, fake *cashiertest.FakeStripe) url.Values {
	t.Helper()
	reqs := fake.Requests()
	for i := len(reqs) - 1; i >= 0; i-- {
		if reqs[i].Path == "/v1/checkout/sessions" {
			return reqs[i].Params
		}
	}
	t.Fatal("no Checkout session request")
	return nil
}

func checkoutURLs() cashier.Options {
	return cashier.Options{"success_url": "https://example.com/done", "cancel_url": "https://example.com/cart"}
}

func TestProductCheckout(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	c, fake := cashiertest.New[*user](t, storeWithKey1())
	fake.AddPrice("price_shirt", "prod_shirt", 1500)
	fake.AddPrice("price_car", "prod_car", 30000)
	u := &user{ID: 1, Name: "Ada Lovelace"}

	checkout, err := c.For(u).Checkout(ctx, []cashier.Options{{"price": "price_shirt", "quantity": 5}, {"price": "price_car"}}, checkoutURLs(), nil)
	if err != nil {
		t.Fatalf("Checkout: %v", err)
	}
	if checkout.URL() == "" || checkout.Session.AmountTotal != 37500 {
		t.Fatalf("session = %+v", checkout.Session)
	}
	if u.StripeID == nil {
		t.Fatal("Checkout did not create the Stripe customer")
	}
	form := lastCheckoutRequest(t, fake)
	if form.Get("mode") != "payment" || form.Get("customer") != *u.StripeID || form.Get("line_items[0][quantity]") != "5" ||
		form.Get("line_items[1][quantity]") != "1" || form.Get("success_url") != "https://example.com/done" ||
		form.Has("tax_id_collection[enabled]") || form.Has("automatic_tax[enabled]") || form.Has("subscription_data[metadata][is_on_session_checkout]") {
		t.Fatalf("request = %v", form)
	}
}

func TestProductCheckoutWithACoupon(t *testing.T) {
	t.Parallel()
	c, fake := cashiertest.New[*user](t, storeWithKey1())
	fake.AddPrice("price_shirt", "prod_shirt", 1500)
	fake.AddAmountCoupon("coupon_five", 500, "usd", "forever")
	checkout, err := c.For(&user{ID: 1}).WithCoupon("coupon_five").Checkout(t.Context(), []cashier.Options{{"price": "price_shirt"}}, checkoutURLs(), nil)
	if err != nil || checkout.Session.AmountTotal != 1000 {
		t.Fatalf("Checkout = %+v, %v", checkout, err)
	}
	if form := lastCheckoutRequest(t, fake); form.Get("discounts[0][coupon]") != "coupon_five" || form.Has("allow_promotion_codes") {
		t.Fatalf("request = %v", form)
	}
}

func TestOneOffChargeCheckout(t *testing.T) {
	t.Parallel()
	c, fake := cashiertest.New[*user](t, storeWithKey1())
	checkout, err := c.For(&user{ID: 1}).CheckoutCharge(t.Context(), 1200, "T-shirt", 2, checkoutURLs(), nil, cashier.Options{"description": "Cotton"})
	if err != nil || checkout.URL() == "" || checkout.Session.AmountTotal != 2400 {
		t.Fatalf("CheckoutCharge = %+v, %v", checkout, err)
	}
	form := lastCheckoutRequest(t, fake)
	if form.Get("line_items[0][price_data][currency]") != "usd" || form.Get("line_items[0][price_data][product_data][name]") != "T-shirt" ||
		form.Get("line_items[0][price_data][product_data][description]") != "Cotton" ||
		form.Get("line_items[0][price_data][unit_amount_decimal]") != "1200" || form.Get("line_items[0][quantity]") != "2" {
		t.Fatalf("request = %v", form)
	}
}

func TestSubscriptionCheckout(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	c, fake := cashiertest.New[*taxedUser](t, storeWithKey1())
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	cashier.SetClock(c, func() time.Time { return now })
	fake.AddPrice("price_monthly", "prod_app", 1500)
	u := &taxedUser{user: user{ID: 1}, rates: []string{"txr_vat"}}
	cu := c.For(u)

	checkout, err := cu.NewSubscription("default", "price_monthly").
		WithMetadata(map[string]string{"plan": "monthly"}).
		AllowPromotionCodes().
		Checkout(ctx, checkoutURLs(), nil)
	if err != nil {
		t.Fatalf("Checkout: %v", err)
	}
	if checkout.Session.AllowPromotionCodes != true || checkout.Session.Mode != "subscription" {
		t.Fatalf("session = %+v", checkout.Session)
	}
	form := lastCheckoutRequest(t, fake)
	want := map[string]string{
		"mode":                                                "subscription",
		"allow_promotion_codes":                               "true",
		"line_items[0][price]":                                "price_monthly",
		"line_items[0][quantity]":                             "1",
		"subscription_data[billing_mode][type]":               "classic",
		"subscription_data[default_tax_rates][0]":             "txr_vat",
		"subscription_data[metadata][name]":                   "default",
		"subscription_data[metadata][type]":                   "default",
		"subscription_data[metadata][plan]":                   "monthly",
		"subscription_data[metadata][is_on_session_checkout]": "true",
	}
	for k, v := range want {
		if form.Get(k) != v {
			t.Errorf("%s = %q, want %q", k, form.Get(k), v)
		}
	}
	if form.Has("subscription_data[trial_end]") || form.Has("discounts[0][coupon]") {
		t.Errorf("request = %v", form)
	}

	// A short trial is stretched to the 48 hours that Checkout needs.
	if _, err := cu.NewSubscription("default", "price_monthly").TrialUntil(now.Add(24*time.Hour)).Checkout(ctx, checkoutURLs(), nil); err != nil {
		t.Fatal(err)
	}
	if got := lastCheckoutRequest(t, fake).Get("subscription_data[trial_end]"); got != strconv.FormatInt(now.Add(48*time.Hour+10*time.Second).Unix(), 10) {
		t.Errorf("short trial_end = %s", got)
	}
	long := now.AddDate(0, 0, 14)
	if _, err := cu.NewSubscription("default", "price_monthly").TrialUntil(long).AnchorBillingCycleOn(now.AddDate(0, 1, 0)).Checkout(ctx, checkoutURLs(), nil); err != nil {
		t.Fatal(err)
	}
	form = lastCheckoutRequest(t, fake)
	if form.Get("subscription_data[trial_end]") != strconv.FormatInt(long.Unix(), 10) || form.Has("subscription_data[billing_cycle_anchor]") {
		t.Errorf("long trial request = %v", form)
	}

	anchor := now.AddDate(0, 1, 0)
	if _, err := cu.NewSubscription("default", "price_monthly").AnchorBillingCycleOn(anchor).NoProrate().WithCoupon("coupon_none").
		Checkout(ctx, cashier.Options{"subscription_data": cashier.Options{"billing_mode": cashier.Options{"type": "flexible"}, "description": "Monthly plan"}}, nil); err == nil {
		t.Fatal("Checkout with an unknown coupon succeeded")
	}
	form = lastCheckoutRequest(t, fake)
	if form.Get("subscription_data[billing_cycle_anchor]") != strconv.FormatInt(anchor.Unix(), 10) || form.Get("subscription_data[proration_behavior]") != "none" ||
		form.Get("subscription_data[billing_mode][type]") != "flexible" || form.Get("subscription_data[description]") != "Monthly plan" ||
		form.Get("subscription_data[metadata][type]") != "default" || form.Get("discounts[0][coupon]") != "coupon_none" {
		t.Errorf("anchor request = %v", form)
	}

	if _, err := cu.NewSubscription("default").Checkout(ctx, nil, nil); !errors.Is(err, cashier.ErrInvalidArgument) {
		t.Fatalf("Checkout without a price = %v, want ErrInvalidArgument", err)
	}
}

func TestGuestCheckout(t *testing.T) {
	t.Parallel()
	c, fake := cashiertest.New[*user](t, storeWithKey1())
	fake.AddPrice("price_shirt", "prod_shirt", 1500)
	checkout, err := c.GuestCheckout().AllowPromotionCodes().CollectTaxIDs().Create(t.Context(), []cashier.Options{{"price": "price_shirt"}}, checkoutURLs())
	if err != nil || checkout.URL() == "" || checkout.Session.Customer != nil {
		t.Fatalf("Create = %+v, %v", checkout, err)
	}
	form := lastCheckoutRequest(t, fake)
	if form.Has("customer") || form.Get("tax_id_collection[enabled]") != "true" || form.Has("billing_address_collection") || form.Has("customer_update[name]") {
		t.Fatalf("request = %v", form)
	}
}

func TestEmbeddedCheckout(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	c, fake := cashiertest.New[*user](t, storeWithKey1())
	fake.AddPrice("price_shirt", "prod_shirt", 1500)
	cu := c.For(&user{ID: 1})
	items := []cashier.Options{{"price": "price_shirt", "quantity": 5}}

	checkout, err := cu.Checkout(ctx, items, cashier.Options{"ui_mode": "embedded", "return_url": "https://example.com/done"}, nil)
	if err != nil || checkout.Session.ClientSecret == "" || checkout.URL() != "" {
		t.Fatalf("embedded Checkout = %+v, %v", checkout, err)
	}
	if form := lastCheckoutRequest(t, fake); form.Get("ui_mode") != "embedded_page" || form.Get("return_url") != "https://example.com/done" {
		t.Fatalf("request = %v", form)
	}
	rec := httptest.NewRecorder()
	if err := checkout.Redirect(rec, httptest.NewRequest(http.MethodPost, "/checkout", nil)); !errors.Is(err, cashier.ErrInvalidArgument) || rec.Code != http.StatusOK {
		t.Fatalf("Redirect of an embedded session = %v, status %d", err, rec.Code)
	}

	checkout, err = cu.Checkout(ctx, items, cashier.Options{"ui_mode": "embedded", "redirect_on_completion": "never", "return_url": "https://example.com/done"}, nil)
	if err != nil || checkout.Session.RedirectOnCompletion != "never" {
		t.Fatalf("Checkout without a redirect = %+v, %v", checkout, err)
	}
	if form := lastCheckoutRequest(t, fake); form.Has("return_url") {
		t.Fatalf("return_url sent with redirect_on_completion never: %v", form)
	}

	if _, err := cu.Checkout(ctx, items, cashier.Options{"ui_mode": "custom", "return_url": "https://example.com/done"}, nil); err != nil {
		t.Fatalf("custom Checkout: %v", err)
	}
	if form := lastCheckoutRequest(t, fake); form.Get("ui_mode") != "elements" {
		t.Fatalf("request = %v", form)
	}
}

func TestCheckoutRedirect(t *testing.T) {
	t.Parallel()
	c, fake := cashiertest.New[*user](t, storeWithKey1())
	fake.AddPrice("price_shirt", "prod_shirt", 1500)
	checkout, err := c.For(&user{ID: 1}).Checkout(t.Context(), []cashier.Options{{"price": "price_shirt"}}, checkoutURLs(), nil)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	if err := checkout.Redirect(rec, httptest.NewRequest(http.MethodPost, "/checkout", nil)); err != nil {
		t.Fatalf("Redirect: %v", err)
	}
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != checkout.URL() {
		t.Fatalf("status %d, location %q", rec.Code, rec.Header().Get("Location"))
	}
}

func TestCheckoutCollectsTheAddressWithTaxIDs(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	fake := cashiertest.NewFakeStripe()
	fake.AddPrice("price_shirt", "prod_shirt", 1000)
	c, err := cashier.New[*user](cashier.Config{Secret: "sk_test_fake", Backends: fake.Backends(), CalculateTaxes: true}, storeWithKey1())
	if err != nil {
		t.Fatal(err)
	}
	cu := c.For(&user{ID: 1})
	if _, err := cu.Checkout(ctx, []cashier.Options{{"price": "price_shirt"}}, checkoutURLs(), nil); err != nil {
		t.Fatalf("Checkout: %v", err)
	}
	form := lastCheckoutRequest(t, fake)
	if form.Get("tax_id_collection[enabled]") != "true" || form.Get("automatic_tax[enabled]") != "true" ||
		form.Get("billing_address_collection") != "required" || form.Get("customer_update[name]") != "auto" || form.Get("customer_update[address]") != "auto" {
		t.Fatalf("request = %v", form)
	}

	opts := checkoutURLs()
	opts["billing_address_collection"] = "auto"
	opts["customer_update"] = cashier.Options{"address": "never"}
	if _, err := cu.Checkout(ctx, []cashier.Options{{"price": "price_shirt"}}, opts, nil); err != nil {
		t.Fatalf("Checkout: %v", err)
	}
	form = lastCheckoutRequest(t, fake)
	if form.Get("billing_address_collection") != "auto" || form.Get("customer_update[address]") != "never" || form.Get("customer_update[name]") != "auto" {
		t.Fatalf("request with overrides = %v", form)
	}
	if update := opts["customer_update"].(cashier.Options); len(update) != 1 {
		t.Fatalf("the caller's options changed: %v", update)
	}
}

func TestPaymentCheckoutWithAnInvoiceIsMarkedOnSession(t *testing.T) {
	t.Parallel()
	c, fake := cashiertest.New[*user](t, storeWithKey1())
	fake.AddPrice("price_shirt", "prod_shirt", 1000)
	opts := checkoutURLs()
	opts["invoice_creation"] = cashier.Options{"enabled": true, "invoice_data": cashier.Options{"metadata": map[string]string{"order": "42"}}}
	if _, err := c.For(&user{ID: 1}).Checkout(t.Context(), []cashier.Options{{"price": "price_shirt"}}, opts, nil); err != nil {
		t.Fatalf("Checkout: %v", err)
	}
	form := lastCheckoutRequest(t, fake)
	if form.Get("invoice_creation[invoice_data][metadata][is_on_session_checkout]") != "true" || form.Get("invoice_creation[invoice_data][metadata][order]") != "42" {
		t.Fatalf("request = %v", form)
	}
	if md := opts["invoice_creation"].(cashier.Options)["invoice_data"].(cashier.Options)["metadata"].(map[string]string); len(md) != 1 {
		t.Fatalf("the caller's metadata changed: %v", md)
	}
}

func TestCheckoutRejectsOptionsThatAreNotMaps(t *testing.T) {
	t.Parallel()
	c, fake := cashiertest.New[*user](t, storeWithKey1())
	fake.AddPrice("price_monthly", "prod_app", 1000)
	opts := checkoutURLs()
	opts["mode"] = "subscription"
	opts["subscription_data"] = "monthly"
	_, err := c.For(&user{ID: 1}).Checkout(t.Context(), []cashier.Options{{"price": "price_monthly"}}, opts, nil)
	if !errors.Is(err, cashier.ErrInvalidOptions) {
		t.Fatalf("Checkout = %v, want ErrInvalidOptions", err)
	}
}
