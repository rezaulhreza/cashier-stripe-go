package cashier_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	cashier "github.com/rezaulhreza/cashier-stripe-go"
)

type taxedUser struct {
	user
	rates      []string
	priceRates map[string][]string
}

func (u *taxedUser) TaxRates() []string                 { return u.rates }
func (u *taxedUser) PriceTaxRates() map[string][]string { return u.priceRates }

func TestBuilderNormalisesPrices(t *testing.T) {
	t.Parallel()
	_, _, c := setup(t)
	b := c.For(&user{ID: 1}).NewSubscription("default", "price_foo").
		PriceItem(cashier.Options{"price": "price_bux"}).
		PriceItem(cashier.Options{"price": "price_bar", "quantity": 1}).
		PriceItem(cashier.Options{"price": "price_baz", "quantity": 0})
	want := []cashier.Options{
		{"price": "price_foo", "quantity": int64(1)},
		{"price": "price_bux", "quantity": int64(1)},
		{"price": "price_bar", "quantity": int64(1)},
		{"price": "price_baz", "quantity": int64(0)},
	}
	if got := b.Items(); !reflect.DeepEqual(got, want) {
		t.Errorf("Items = %v, want %v", got, want)
	}
	b.PriceWithQuantity("price_foo", 4)
	if got := b.Items()[0]["quantity"]; got != int64(4) {
		t.Errorf("adding price_foo again: quantity = %v, want 4", got)
	}
	if n := len(b.Items()); n != 4 {
		t.Errorf("adding price_foo again: %d items, want 4", n)
	}
}

func TestBuilderAppliesPriceTaxRates(t *testing.T) {
	t.Parallel()
	fake := newFakeStripe(t)
	c := newTaxedClient(t, fake.url())
	u := &taxedUser{user: user{ID: 1}, priceRates: map[string][]string{"price_bar": {"txr_123"}}}
	b := c.For(u).NewSubscription("default", "price_foo").PriceWithQuantity("price_bar", 2)
	want := []cashier.Options{
		{"price": "price_foo", "quantity": int64(1)},
		{"price": "price_bar", "quantity": int64(2), "tax_rates": []string{"txr_123"}},
	}
	if got := b.Items(); !reflect.DeepEqual(got, want) {
		t.Errorf("Items = %v, want %v", got, want)
	}
}

func TestBuilderReportsMisuseOnCreate(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		build func(*cashier.SubscriptionBuilder) *cashier.SubscriptionBuilder
	}{
		{"quantity without a price", func(b *cashier.SubscriptionBuilder) *cashier.SubscriptionBuilder { return b.Quantity(1) }},
		{"quantity with two prices", func(b *cashier.SubscriptionBuilder) *cashier.SubscriptionBuilder {
			return b.Price("price_a").Price("price_b").Quantity(2)
		}},
		{"no price", func(b *cashier.SubscriptionBuilder) *cashier.SubscriptionBuilder { return b }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			fake, _, c := setup(t)
			b := tt.build(c.For(&user{ID: 1}).NewSubscription(""))
			sub, err := b.Create(context.Background(), "", nil, nil)
			if !errors.Is(err, cashier.ErrInvalidArgument) || sub != nil {
				t.Errorf("Create = %v, %v; want nil and ErrInvalidArgument", sub, err)
			}
			if n := len(fake.requests()); n != 0 {
				t.Errorf("%d requests, want 0", n)
			}
		})
	}
}

func TestCreateSubscriptionSendsPayloadAndStores(t *testing.T) {
	t.Parallel()
	fake, store, cu, _ := customerWithSubscription(t, nil)
	fake.on("GET", "/v1/customers/cus_1", 200, customerJSON("cus_1"))
	fake.on("POST", "/v1/subscriptions", 200, subscriptionJSON("sub_1", "trialing", nil,
		stripeItem{ID: "si_1", Price: "price_monthly", Quantity: 2}))

	trialEnd := time.Now().Add(14 * 24 * time.Hour)
	sub, err := cu.NewSubscription("", "price_monthly").Quantity(2).TrialUntil(trialEnd).
		WithMetadata(map[string]string{"plan": "pro"}).WithCoupon("coupon_5").
		Create(context.Background(), "", nil, cashier.Options{"description": "Team plan"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	reqs := fake.requests()
	form := reqs[len(reqs)-1].Form
	want := map[string]string{
		"customer": "cus_1", "items[0][price]": "price_monthly", "items[0][quantity]": "2",
		"billing_mode[type]": "classic", "expand[0]": "latest_invoice.confirmation_secret",
		"off_session": "true", "payment_behavior": "default_incomplete", "proration_behavior": "create_prorations",
		"trial_end": strconv.FormatInt(trialEnd.Unix(), 10), "metadata[plan]": "pro",
		"discounts[0][coupon]": "coupon_5", "description": "Team plan",
	}
	for k, v := range want {
		if got := form.Get(k); got != v {
			t.Errorf("form %s = %q, want %q", k, got, v)
		}
	}
	if form.Has("automatic_tax[enabled]") {
		t.Error("automatic_tax sent without CalculateTaxes")
	}

	stored := reload(t, store, "sub_1")
	if stored.Type != "default" || stored.StripeStatus != "trialing" || *stored.StripePrice != "price_monthly" || *stored.Quantity != 2 {
		t.Errorf("stored = %s %s %v %v", stored.Type, stored.StripeStatus, *stored.StripePrice, *stored.Quantity)
	}
	if stored.TrialEndsAt == nil || !stored.TrialEndsAt.Equal(trialEnd.Truncate(time.Second)) {
		t.Errorf("TrialEndsAt = %v, want %v", stored.TrialEndsAt, trialEnd.Truncate(time.Second))
	}
	if len(stored.Items) != 1 || stored.Items[0].StripeID != "si_1" || stored.Items[0].StripeProduct != "prod_1" {
		t.Errorf("items = %+v", stored.Items)
	}
	if sub.ID != stored.ID || !sub.OnTrial() {
		t.Errorf("returned subscription: ID %d, OnTrial %v", sub.ID, sub.OnTrial())
	}
}

func TestCreateSubscriptionSkipsTrialAndAddsTaxes(t *testing.T) {
	t.Parallel()
	fake := newFakeStripe(t)
	c := newClientWithConfig(t, fake.url(), cashier.Config{CalculateTaxes: true})
	u := &user{ID: 1}
	u.StripeID = ptr("cus_1")
	if err := c.Store().SetBillableStripeID(context.Background(), int64(1), u.StripeID); err != nil {
		t.Fatal(err)
	}
	fake.on("GET", "/v1/customers/cus_1", 200, customerJSON("cus_1"))
	fake.on("POST", "/v1/subscriptions", 200, subscriptionJSON("sub_1", "active", nil, stripeItem{ID: "si_1", Price: "price_a", Quantity: 1}))

	sub, err := c.For(u).NewSubscription("", "price_a").TrialDays(7).SkipTrial().NoProrate().ErrorIfPaymentFails().
		Create(context.Background(), "", nil, nil)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	form := fake.requests()[1].Form
	for k, v := range map[string]string{"trial_end": "now", "automatic_tax[enabled]": "true", "proration_behavior": "none", "payment_behavior": "error_if_incomplete"} {
		if got := form.Get(k); got != v {
			t.Errorf("form %s = %q, want %q", k, got, v)
		}
	}
	if sub.TrialEndsAt != nil {
		t.Errorf("TrialEndsAt = %v, want nil", sub.TrialEndsAt)
	}
}

func TestCreateSubscriptionStoresMeteredItems(t *testing.T) {
	t.Parallel()
	fake, store, cu, _ := customerWithSubscription(t, nil)
	fake.on("GET", "/v1/customers/cus_1", 200, customerJSON("cus_1"))
	fake.on("POST", "/v1/subscriptions", 200, subscriptionJSON("sub_1", "active", nil,
		stripeItem{ID: "si_1", Price: "price_a", Quantity: 1},
		stripeItem{ID: "si_2", Price: "price_metered", Product: "prod_2", Meter: "mtr_1"}))
	fake.on("GET", "/v1/billing/meters/mtr_1", 200, `{"id":"mtr_1","object":"billing.meter","event_name":"api_calls"}`)

	if _, err := cu.NewSubscription("", "price_a").MeteredPrice("price_metered").Create(context.Background(), "", nil, nil); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if form := fake.requests()[1].Form; form.Has("items[1][quantity]") || form.Get("items[1][price]") != "price_metered" {
		t.Errorf("metered item form = %v", form)
	}
	stored := reload(t, store, "sub_1")
	if stored.StripePrice != nil || stored.Quantity != nil {
		t.Errorf("two prices: StripePrice %v, Quantity %v; want nil", stored.StripePrice, stored.Quantity)
	}
	metered := stored.Items[1]
	if metered.Quantity != nil || metered.MeterID == nil || *metered.MeterID != "mtr_1" || *metered.MeterEventName != "api_calls" {
		t.Errorf("metered item = %+v", metered)
	}
}

func TestCreateSubscriptionReturnsExistingRow(t *testing.T) {
	t.Parallel()
	fake, store, cu, existing := customerWithSubscription(t, singlePriceSubscription("active"))
	fake.on("GET", "/v1/customers/cus_1", 200, customerJSON("cus_1"))
	fake.on("POST", "/v1/subscriptions", 200, subscriptionJSON("sub_1", "active", nil, stripeItem{ID: "si_a", Price: "price_a", Quantity: 3}))

	sub, err := cu.NewSubscription("other", "price_a").Create(context.Background(), "", nil, nil)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if sub.ID != existing.ID || sub.Type != "default" {
		t.Errorf("Create returned ID %d type %s, want the existing row %d", sub.ID, sub.Type, existing.ID)
	}
	all, _ := store.Subscriptions(context.Background(), cashier.SubscriptionQuery{})
	if len(all) != 1 {
		t.Errorf("%d rows, want 1", len(all))
	}
}

func TestCreateSubscriptionReportsStoreFailure(t *testing.T) {
	t.Parallel()
	fake, store, cu, _ := customerWithSubscription(t, nil)
	// A row with the same item ID makes the insert fail.
	created := time.Now()
	if err := store.CreateSubscription(context.Background(), &cashier.Subscription{
		BillableKey: int64(2), Type: "default", StripeID: "sub_other", StripeStatus: "active", CreatedAt: &created,
		Items: []*cashier.SubscriptionItem{{StripeID: "si_1", StripePrice: "p", StripeProduct: "p"}},
	}); err != nil {
		t.Fatal(err)
	}
	fake.on("GET", "/v1/customers/cus_1", 200, customerJSON("cus_1"))
	fake.on("POST", "/v1/subscriptions", 200, subscriptionJSON("sub_new", "active", nil, stripeItem{ID: "si_1", Price: "price_a", Quantity: 1}))

	sub, err := cu.NewSubscription("", "price_a").Create(context.Background(), "", nil, nil)
	if err == nil || sub != nil || !strings.Contains(err.Error(), "sub_new") {
		t.Errorf("Create = %v, %v; want nil and an error naming sub_new", sub, err)
	}
}

func TestCreateSubscriptionReturnsIncompletePayment(t *testing.T) {
	t.Parallel()
	fake, store, cu, _ := customerWithSubscription(t, nil)
	fake.on("GET", "/v1/customers/cus_1", 200, customerJSON("cus_1"))
	fake.on("POST", "/v1/subscriptions", 200, subscriptionJSON("sub_1", "incomplete", nil, stripeItem{ID: "si_1", Price: "price_a", Quantity: 1}))
	fake.on("GET", "/v1/subscriptions/sub_1", 200, subscriptionJSON("sub_1", "incomplete", map[string]any{
		"latest_invoice": map[string]any{"id": "in_1", "object": "invoice", "payments": map[string]any{"object": "list", "data": []any{
			map[string]any{"id": "inpay_1", "object": "invoice_payment", "payment": map[string]any{"type": "payment_intent", "payment_intent": "pi_1"}},
		}}},
	}, stripeItem{ID: "si_1", Price: "price_a", Quantity: 1}))
	fake.on("GET", "/v1/payment_intents/pi_1", 200, `{"id":"pi_1","object":"payment_intent","status":"requires_action","amount":1000,"currency":"usd","client_secret":"pi_1_secret"}`)

	sub, err := cu.NewSubscription("", "price_a").Create(context.Background(), "", nil, nil)
	var ipe *cashier.IncompletePaymentError
	if !errors.As(err, &ipe) || !errors.Is(err, cashier.ErrIncompletePayment) {
		t.Fatalf("Create error = %v, want an IncompletePaymentError", err)
	}
	if sub == nil || !sub.Incomplete() || reload(t, store, "sub_1").StripeStatus != "incomplete" {
		t.Errorf("Create returned %v; want the stored incomplete subscription", sub)
	}
	if !ipe.Payment.RequiresAction() || ipe.Payment.ClientSecret() != "pi_1_secret" || ipe.Payment.Amount() != "$10.00" {
		t.Errorf("payment = %+v", ipe.Payment.PaymentIntent)
	}
	if got := fake.requests()[2].Form.Get("expand[0]"); got != "latest_invoice.payments" {
		t.Errorf("latest payment expand = %q", got)
	}
}

func TestCreateSubscriptionConfirmsPaymentWithPaymentMethod(t *testing.T) {
	t.Parallel()
	fake, store, cu, _ := customerWithSubscription(t, nil)
	fake.on("GET", "/v1/customers/cus_1", 200, customerJSON("cus_1"))
	fake.on("GET", "/v1/payment_methods/pm_1", 200, `{"id":"pm_1","object":"payment_method","type":"card","card":{"brand":"visa","last4":"4242"}}`)
	fake.on("POST", "/v1/payment_methods/pm_1/attach", 200, `{"id":"pm_1","object":"payment_method","type":"card","customer":"cus_1","card":{"brand":"visa","last4":"4242"}}`)
	fake.on("POST", "/v1/customers/cus_1", 200, customerJSON("cus_1"))
	fake.on("POST", "/v1/subscriptions", 200, subscriptionJSON("sub_1", "incomplete", nil, stripeItem{ID: "si_1", Price: "price_a", Quantity: 1}))
	fake.on("GET", "/v1/subscriptions/sub_1", 200, subscriptionJSON("sub_1", "active", map[string]any{
		"latest_invoice": map[string]any{"id": "in_1", "object": "invoice", "payments": map[string]any{"object": "list", "data": []any{
			map[string]any{"id": "inpay_1", "object": "invoice_payment", "payment": map[string]any{"type": "payment_intent", "payment_intent": "pi_1"}},
		}}},
	}, stripeItem{ID: "si_1", Price: "price_a", Quantity: 1}))
	fake.on("GET", "/v1/payment_intents/pi_1", 200, `{"id":"pi_1","object":"payment_intent","status":"requires_confirmation"}`)
	fake.on("POST", "/v1/payment_intents/pi_1/confirm", 200, `{"id":"pi_1","object":"payment_intent","status":"succeeded"}`)

	u := cu.Model()
	sub, err := cu.NewSubscription("", "price_a").WithPaymentConfirmationOptions(cashier.Options{"return_url": "https://app.example/done"}).
		Create(context.Background(), "pm_1", nil, nil)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	var confirm recordedRequest
	for _, r := range fake.requests() {
		if r.Path == "/v1/payment_intents/pi_1/confirm" {
			confirm = r
		}
	}
	if confirm.Form.Get("payment_method") != "pm_1" || confirm.Form.Get("return_url") != "https://app.example/done" {
		t.Errorf("confirm form = %v", confirm.Form)
	}
	if sub.StripeStatus != "active" || reload(t, store, "sub_1").StripeStatus != "active" {
		t.Errorf("status = %s, want active after confirming", sub.StripeStatus)
	}
	if u.PMType == nil || *u.PMType != "visa" || *u.PMLastFour != "4242" {
		t.Errorf("model payment method = %v %v", u.PMType, u.PMLastFour)
	}
	rec, _ := store.FindBillableByStripeID(context.Background(), "cus_1")
	if rec.PMType == nil || *rec.PMType != "visa" {
		t.Errorf("stored payment method = %v", rec.PMType)
	}
}

func TestCreateAndSendInvoice(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		opts    cashier.Options
		wantDue string
	}{{nil, "30"}, {cashier.Options{"days_until_due": 10, "collection_method": "charge_automatically"}, "10"}} {
		t.Run(fmt.Sprint(tt.wantDue), func(t *testing.T) {
			t.Parallel()
			fake, _, cu, _ := customerWithSubscription(t, nil)
			fake.on("GET", "/v1/customers/cus_1", 200, customerJSON("cus_1"))
			fake.on("POST", "/v1/subscriptions", 200, subscriptionJSON("sub_1", "active", nil, stripeItem{ID: "si_1", Price: "price_a", Quantity: 1}))
			if _, err := cu.NewSubscription("", "price_a").CreateAndSendInvoice(context.Background(), nil, tt.opts); err != nil {
				t.Fatalf("CreateAndSendInvoice: %v", err)
			}
			form := fake.requests()[1].Form
			if form.Get("collection_method") != "send_invoice" || form.Get("days_until_due") != tt.wantDue {
				t.Errorf("collection_method %q, days_until_due %q", form.Get("collection_method"), form.Get("days_until_due"))
			}
		})
	}
}
