package cashier_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	cashier "github.com/rezaulhreza/cashier-stripe-go"
	"github.com/rezaulhreza/cashier-stripe-go/cashiertest"
	"github.com/rezaulhreza/cashier-stripe-go/internal/form"
	"github.com/stripe/stripe-go/v87"
)

func TestNewRequiresSecretAndStore(t *testing.T) {
	t.Parallel()
	store := cashiertest.NewMemoryStore()

	tests := []struct {
		name  string
		cfg   cashier.Config
		store cashier.Store
	}{
		{"empty secret", cashier.Config{}, store},
		{"blank secret", cashier.Config{Secret: " \t\n"}, store},
		{"nil store", cashier.Config{Secret: "sk"}, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c, err := cashier.New[*user](tc.cfg, tc.store)
			if !errors.Is(err, cashier.ErrMissingConfig) {
				t.Fatalf("err = %v, want ErrMissingConfig", err)
			}
			if c != nil {
				t.Errorf("client = %v, want nil", c)
			}
		})
	}
}

func TestNewTrimsSecret(t *testing.T) {
	t.Parallel()
	f := newFakeStripe(t)
	f.on("GET", "/v1/customers/cus_1", 200, customerJSON("cus_1"))
	c, err := cashier.New[*user](cashier.Config{
		Secret: " sk\n",
		Backends: stripe.NewBackendsWithConfig(&stripe.BackendConfig{
			URL:               stripe.String(f.url()),
			MaxNetworkRetries: stripe.Int64(0),
			LeveledLogger:     &stripe.LeveledLogger{Level: stripe.LevelNull},
		}),
	}, cashiertest.NewMemoryStore())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if got := c.Config().Secret; got != "sk" {
		t.Errorf("Config().Secret = %q, want sk", got)
	}

	var cust stripe.Customer
	if err := cashier.Call(c, context.Background(), "GET", "/v1/customers/cus_1", nil, &cust); err != nil {
		t.Fatalf("Call: %v", err)
	}
	if got := f.requests()[0].Header.Get("Authorization"); got != "Bearer sk" {
		t.Errorf("Authorization = %q, want %q", got, "Bearer sk")
	}
}

func TestNewRejectsBackendsWithoutAPI(t *testing.T) {
	t.Parallel()
	cfg := cashier.Config{Secret: "sk", Backends: &stripe.Backends{}}
	if _, err := cashier.New[*user](cfg, cashiertest.NewMemoryStore()); !errors.Is(err, cashier.ErrMissingConfig) {
		t.Fatalf("err = %v, want ErrMissingConfig", err)
	}
}

func TestConfigDefaults(t *testing.T) {
	t.Parallel()
	c, err := cashier.New[*user](cashier.Config{Secret: "sk"}, cashiertest.NewMemoryStore())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	cfg := c.Config()
	if cfg.Path != "stripe" {
		t.Errorf("Path = %q, want stripe", cfg.Path)
	}
	if cfg.Currency != "usd" {
		t.Errorf("Currency = %q, want usd", cfg.Currency)
	}
	if cfg.CurrencyLocale != "en" {
		t.Errorf("CurrencyLocale = %q, want en", cfg.CurrencyLocale)
	}
	if cfg.WebhookTolerance != 300*time.Second {
		t.Errorf("WebhookTolerance = %v, want 5m0s", cfg.WebhookTolerance)
	}
}

func TestNewKeepsConfiguredValues(t *testing.T) {
	t.Parallel()
	in := cashier.Config{Secret: "sk", Path: "billing", Currency: "eur", CurrencyLocale: "de", WebhookTolerance: time.Minute}
	c, err := cashier.New[*user](in, cashiertest.NewMemoryStore())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	got := c.Config()
	if got.Path != "billing" || got.Currency != "eur" || got.CurrencyLocale != "de" || got.WebhookTolerance != time.Minute {
		t.Errorf("Config() = %+v, configured values were replaced", got)
	}
	if c.Stripe() == nil {
		t.Errorf("Stripe() = nil")
	}
}

func TestStripeAPIVersion(t *testing.T) {
	t.Parallel()
	if stripe.APIVersion != "2026-11-18.endive" {
		t.Errorf("stripe.APIVersion = %q, want 2026-11-18.endive: review the SDK upgrade before changing this", stripe.APIVersion)
	}
}

func TestFormatAmountUsesConfig(t *testing.T) {
	t.Parallel()
	store := cashiertest.NewMemoryStore()

	t.Run("empty currency uses the configured currency", func(t *testing.T) {
		t.Parallel()
		c, err := cashier.New[*user](cashier.Config{Secret: "sk", Currency: "gbp"}, store)
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		if got := c.FormatAmount(500, "", ""); got != "£5.00" {
			t.Errorf("FormatAmount = %q, want £5.00", got)
		}
	})

	t.Run("FormatCurrency takes precedence", func(t *testing.T) {
		t.Parallel()
		c, err := cashier.New[*user](cashier.Config{
			Secret: "sk",
			FormatCurrency: func(a int64, cur, _ string) string {
				return fmt.Sprintf("%d %s", a, cur)
			},
		}, store)
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		if got := c.FormatAmount(500, "usd", ""); got != "500 usd" {
			t.Errorf("FormatAmount = %q, want %q", got, "500 usd")
		}
	})

	t.Run("options reach the default formatter", func(t *testing.T) {
		t.Parallel()
		c, err := cashier.New[*user](cashier.Config{Secret: "sk"}, store)
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		if got := c.FormatAmount(1000, "usd", "en", cashier.WithMinFractionDigits(0)); got != "$10" {
			t.Errorf("FormatAmount = %q, want $10", got)
		}
	})
}

func TestFindBillable(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := cashiertest.NewMemoryStore()
	store.AddBillable(int64(1))
	id := "cus_1"
	if err := store.SetBillableStripeID(ctx, int64(1), &id); err != nil {
		t.Fatalf("set stripe id: %v", err)
	}
	c := cashiertest.NewCashier[*user](t, newFakeStripe(t).url(), store)

	rec, err := c.FindBillable(ctx, "cus_1")
	if err != nil {
		t.Fatalf("FindBillable cus_1: %v", err)
	}
	if rec.Key != int64(1) {
		t.Errorf("Key = %#v, want int64(1)", rec.Key)
	}

	if _, err := c.FindBillable(ctx, "cus_2"); !errors.Is(err, cashier.ErrBillableNotFound) {
		t.Errorf("FindBillable cus_2 err = %v, want ErrBillableNotFound", err)
	}
}

func TestStoreReturnsTheStore(t *testing.T) {
	t.Parallel()
	store := cashiertest.NewMemoryStore()
	c := cashiertest.NewCashier[*user](t, newFakeStripe(t).url(), store)
	if c.Store() != cashier.Store(store) {
		t.Errorf("Store() is not the store passed to New")
	}
}

func TestCallPostsFormAndDecodes(t *testing.T) {
	t.Parallel()
	f := newFakeStripe(t)
	f.on("POST", "/v1/customers", 200, customerJSON("cus_123"))
	c := cashiertest.NewCashier[*user](t, f.url(), cashiertest.NewMemoryStore())

	var cust stripe.Customer
	err := cashier.Call(c, context.Background(), "POST", "/v1/customers", cashier.Options{"name": "Ada Lovelace"}, &cust)
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if cust.ID != "cus_123" {
		t.Errorf("cust.ID = %q, want cus_123", cust.ID)
	}

	reqs := f.requests()
	if len(reqs) != 1 {
		t.Fatalf("got %d requests, want 1", len(reqs))
	}
	req := reqs[0]
	if got := req.Header.Get("Authorization"); got != "Bearer sk_test_123" {
		t.Errorf("Authorization = %q, want Bearer sk_test_123", got)
	}
	if got := req.Form.Get("name"); got != "Ada Lovelace" {
		t.Errorf("form name = %q, want Ada Lovelace", got)
	}
	if got := req.Header.Get("Stripe-Version"); got != stripe.APIVersion {
		t.Errorf("Stripe-Version = %q, want %q", got, stripe.APIVersion)
	}
}

func TestCallGetSendsQuery(t *testing.T) {
	t.Parallel()
	f := newFakeStripe(t)
	f.on("GET", "/v1/customers/cus_1", 200, customerJSON("cus_1"))
	c := cashiertest.NewCashier[*user](t, f.url(), cashiertest.NewMemoryStore())

	var cust stripe.Customer
	err := cashier.Call(c, context.Background(), "GET", "/v1/customers/cus_1", cashier.Options{"expand": []string{"tax"}}, &cust)
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	reqs := f.requests()
	if len(reqs) != 1 {
		t.Fatalf("got %d requests, want 1", len(reqs))
	}
	if got := reqs[0].Form.Get("expand[0]"); got != "tax" {
		t.Errorf("query expand[0] = %q, want tax", got)
	}
}

func TestCallSendsNothingForEmptyOptions(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		method  string
		path    string
		options cashier.Options
	}{
		{"GET with nil options", "GET", "/v1/customers/cus_1", nil},
		{"GET with an empty nested map", "GET", "/v1/customers/cus_1", cashier.Options{"metadata": map[string]any{}}},
		{"POST with an empty slice", "POST", "/v1/customers", cashier.Options{"locales": []string{}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFakeStripe(t)
			f.on(tc.method, tc.path, 200, customerJSON("cus_1"))
			c := cashiertest.NewCashier[*user](t, f.url(), cashiertest.NewMemoryStore())

			var cust stripe.Customer
			if err := cashier.Call(c, context.Background(), tc.method, tc.path, tc.options, &cust); err != nil {
				t.Fatalf("Call: %v", err)
			}
			reqs := f.requests()
			if len(reqs) != 1 {
				t.Fatalf("got %d requests, want 1", len(reqs))
			}
			if reqs[0].RawQuery != "" {
				t.Errorf("raw query = %q, want empty", reqs[0].RawQuery)
			}
			if strings.Contains(reqs[0].RequestURI, "?") {
				t.Errorf("request URI = %q, want no \"?\"", reqs[0].RequestURI)
			}
			if reqs[0].Body != "" {
				t.Errorf("body = %q, want empty", reqs[0].Body)
			}
		})
	}
}

func TestCallSendsRequestOptions(t *testing.T) {
	t.Parallel()

	t.Run("idempotency key and account", func(t *testing.T) {
		t.Parallel()
		f := newFakeStripe(t)
		f.on("POST", "/v1/customers", 200, customerJSON("cus_1"))
		c := cashiertest.NewCashier[*user](t, f.url(), cashiertest.NewMemoryStore())

		var cust stripe.Customer
		err := cashier.Call(c, context.Background(), "POST", "/v1/customers", nil, &cust,
			cashier.WithIdempotencyKey("idem_1"), cashier.WithStripeAccount("acct_1"))
		if err != nil {
			t.Fatalf("Call: %v", err)
		}
		req := f.requests()[0]
		if got := req.Header.Get("Idempotency-Key"); got != "idem_1" {
			t.Errorf("Idempotency-Key = %q, want idem_1", got)
		}
		if got := req.Header.Get("Stripe-Account"); got != "acct_1" {
			t.Errorf("Stripe-Account = %q, want acct_1", got)
		}
	})

	for _, blank := range []string{"", "   "} {
		t.Run(fmt.Sprintf("blank key and account %q send no header of their own", blank), func(t *testing.T) {
			t.Parallel()
			f := newFakeStripe(t)
			f.on("GET", "/v1/customers/cus_1", 200, customerJSON("cus_1"))
			c := cashiertest.NewCashier[*user](t, f.url(), cashiertest.NewMemoryStore())

			var cust stripe.Customer
			err := cashier.Call(c, context.Background(), "GET", "/v1/customers/cus_1", nil, &cust,
				cashier.WithIdempotencyKey(blank), cashier.WithStripeAccount(blank))
			if err != nil {
				t.Fatalf("Call: %v", err)
			}
			req := f.requests()[0]
			for _, h := range []string{"Idempotency-Key", "Stripe-Account"} {
				if _, ok := req.Header[h]; ok {
					t.Errorf("header %s is present, want none", h)
				}
			}
		})
	}
}

func TestCallReturnsStripeError(t *testing.T) {
	t.Parallel()
	f := newFakeStripe(t)
	f.on("GET", "/v1/customers/cus_x", 400, `{"error":{"type":"invalid_request_error","message":"No such customer"}}`)
	c := cashiertest.NewCashier[*user](t, f.url(), cashiertest.NewMemoryStore())

	var cust stripe.Customer
	err := cashier.Call(c, context.Background(), "GET", "/v1/customers/cus_x", nil, &cust)
	var se *stripe.Error
	if !errors.As(err, &se) {
		t.Fatalf("err = %v, want a *stripe.Error", err)
	}
	if se.Type != stripe.ErrorTypeInvalidRequest {
		t.Errorf("Type = %q, want %q", se.Type, stripe.ErrorTypeInvalidRequest)
	}
}

func TestCallRejectsUnencodableOptions(t *testing.T) {
	t.Parallel()
	f := newFakeStripe(t)
	c := cashiertest.NewCashier[*user](t, f.url(), cashiertest.NewMemoryStore())

	var cust stripe.Customer
	err := cashier.Call(c, context.Background(), "POST", "/v1/customers", cashier.Options{"x": struct{}{}}, &cust)
	if !errors.Is(err, cashier.ErrInvalidOptions) {
		t.Fatalf("err = %v, want ErrInvalidOptions", err)
	}
	if !errors.Is(err, form.ErrUnsupported) {
		t.Errorf("err = %v, want it to wrap form.ErrUnsupported", err)
	}
	if n := len(f.requests()); n != 0 {
		t.Errorf("fake server saw %d requests, want 0", n)
	}
}
