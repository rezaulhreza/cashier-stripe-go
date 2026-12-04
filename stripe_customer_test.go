package cashier_test

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	cashier "github.com/rezaulhreza/cashier-stripe-go"
	"github.com/rezaulhreza/cashier-stripe-go/cashiertest"
	"github.com/stripe/stripe-go/v87"
)

// These tests call the real Stripe API in test mode. They skip unless
// STRIPE_SECRET is set, and they refuse to run with a key that is not a
// test-mode key. CI does not set the variable.

// stripeUser is the billable model for the Stripe test-mode tests. Its fields
// are exported so that a test can change what the model sends to Stripe.
type stripeUser struct {
	cashier.Billable
	Name, Email, Phone string
	Address            *cashier.Address
	TaxRateIDs         []string
}

func (u *stripeUser) BillableKey() any                { return int64(1) }
func (u *stripeUser) StripeName() string              { return u.Name }
func (u *stripeUser) StripeEmail() string             { return u.Email }
func (u *stripeUser) StripePhone() string             { return u.Phone }
func (u *stripeUser) StripeAddress() *cashier.Address { return u.Address }
func (u *stripeUser) TaxRates() []string              { return u.TaxRateIDs }

var errNotTestKey = errors.New("STRIPE_SECRET must be a test-mode key that starts with sk_test_ or rk_test_")

// checkStripeTestKey decides what a Stripe test-mode test does with the value
// of STRIPE_SECRET. It returns skip for an unset or blank value and an error
// for a key that is not a test-mode key.
func checkStripeTestKey(raw string) (skip bool, err error) {
	key := strings.TrimSpace(raw)
	switch {
	case key == "":
		return true, nil
	case strings.HasPrefix(key, "sk_test_"), strings.HasPrefix(key, "rk_test_"):
		return false, nil
	default:
		return false, errNotTestKey
	}
}

func TestCheckStripeTestKey(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		raw      string
		wantSkip bool
		wantErr  bool
	}{
		{name: "unset", raw: "", wantSkip: true},
		{name: "blank", raw: " \t\n", wantSkip: true},
		{name: "secret test key", raw: "sk_test_abc"},
		{name: "restricted test key", raw: "rk_test_abc"},
		{name: "test key with white space", raw: " sk_test_abc\n"},
		{name: "live secret key", raw: "sk_live_abc", wantErr: true},
		{name: "live restricted key", raw: "rk_live_abc", wantErr: true},
		{name: "publishable test key", raw: "pk_test_abc", wantErr: true},
		{name: "no prefix", raw: "abc", wantErr: true},
		{name: "prefix only inside the key", raw: "live_sk_test_abc", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			skip, err := checkStripeTestKey(tt.raw)
			if skip != tt.wantSkip {
				t.Errorf("skip = %v, want %v", skip, tt.wantSkip)
			}
			if (err != nil) != tt.wantErr {
				t.Errorf("err = %v, want error: %v", err, tt.wantErr)
			}
		})
	}
}

// newStripeClient returns a client for the Stripe test account, backed by a
// MemoryStore that holds a row for u. It skips the test when STRIPE_SECRET is
// not set and stops it when the key is not a test-mode key. It deletes u's
// Stripe customer when the test ends. Each edit changes the config first.
func newStripeClient(t *testing.T, u *stripeUser, edits ...func(*cashier.Config)) *cashier.Cashier[*stripeUser] {
	t.Helper()
	skip, err := checkStripeTestKey(os.Getenv("STRIPE_SECRET"))
	if err != nil {
		t.Fatal(err)
	}
	if skip {
		t.Skip("needs STRIPE_SECRET (Stripe test mode)")
	}
	cfg, err := cashier.ConfigFromEnv()
	if err != nil {
		t.Fatalf("ConfigFromEnv: %v", err)
	}
	for _, edit := range edits {
		edit(&cfg)
	}

	store := cashiertest.NewMemoryStore()
	store.AddBillable(u.BillableKey())
	c, err := cashier.New[*stripeUser](cfg, store)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	t.Cleanup(func() {
		id := c.For(u).StripeID()
		if id == "" {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if _, err := c.Stripe().V1Customers.Delete(ctx, id, nil); err != nil {
			t.Errorf("delete Stripe customer %s: %v", id, err)
		}
	})
	return c
}

func baker() *cashier.Address {
	return &cashier.Address{Line1: "221B Baker Street", City: "London", PostalCode: "NW1 6XE", Country: "GB"}
}

func checkBakerAddress(t *testing.T, got *stripe.Address) {
	t.Helper()
	if got == nil {
		t.Fatal("address = nil, want the Baker Street address")
	}
	if got.Line1 != "221B Baker Street" || got.City != "London" || got.PostalCode != "NW1 6XE" || got.Country != "GB" {
		t.Errorf("address = %+v, want 221B Baker Street, London, NW1 6XE, GB", got)
	}
}

func TestStripeCustomerCanBeUpdated(t *testing.T) {
	ctx := t.Context()
	u := &stripeUser{Name: "Ada Lovelace", Email: "ada@example.com"}
	c := newStripeClient(t, u)
	cu := c.For(u)

	if _, err := cu.CreateAsStripeCustomer(ctx, nil); err != nil {
		t.Fatalf("CreateAsStripeCustomer: %v", err)
	}

	updated, err := cu.UpdateStripeCustomer(ctx, cashier.Options{
		"description": "Ada Lovelace",
		"address": cashier.Options{
			"line1":       "221B Baker Street",
			"city":        "London",
			"postal_code": "NW1 6XE",
			"country":     "GB",
		},
	})
	if err != nil {
		t.Fatalf("UpdateStripeCustomer: %v", err)
	}
	if updated.Description != "Ada Lovelace" {
		t.Errorf("description = %q, want Ada Lovelace", updated.Description)
	}
	checkBakerAddress(t, updated.Address)

	fetched, err := cu.AsStripeCustomer(ctx)
	if err != nil {
		t.Fatalf("AsStripeCustomer: %v", err)
	}
	if fetched.Description != "Ada Lovelace" {
		t.Errorf("fetched description = %q, want Ada Lovelace", fetched.Description)
	}
	checkBakerAddress(t, fetched.Address)
}

func TestStripeCustomerCanBeCreatedOrUpdated(t *testing.T) {
	ctx := t.Context()
	u := &stripeUser{Name: "Ada Lovelace", Email: "ada@example.com"}
	c := newStripeClient(t, u)
	cu := c.For(u)

	created, err := cu.UpdateOrCreateStripeCustomer(ctx, cashier.Options{"description": "Hello World"})
	if err != nil {
		t.Fatalf("first UpdateOrCreateStripeCustomer: %v", err)
	}
	if created.Description != "Hello World" {
		t.Errorf("created description = %q, want Hello World", created.Description)
	}
	if !cu.HasStripeID() || cu.StripeID() != created.ID {
		t.Fatalf("model Stripe ID = %q, want %q", cu.StripeID(), created.ID)
	}

	updated, err := cu.UpdateOrCreateStripeCustomer(ctx, cashier.Options{"description": "Random details"})
	if err != nil {
		t.Fatalf("second UpdateOrCreateStripeCustomer: %v", err)
	}
	if updated.ID != created.ID {
		t.Errorf("second call used customer %q, want the first customer %q", updated.ID, created.ID)
	}
	if updated.Description != "Random details" {
		t.Errorf("updated description = %q, want Random details", updated.Description)
	}
}

func TestStripeCustomerDetailsCanBeSynced(t *testing.T) {
	ctx := t.Context()
	u := &stripeUser{}
	c := newStripeClient(t, u)
	cu := c.For(u)

	if _, err := cu.CreateAsStripeCustomer(ctx, nil); err != nil {
		t.Fatalf("CreateAsStripeCustomer: %v", err)
	}

	u.Name = "Ada Lovelace"
	u.Email = "ada@example.com"
	u.Phone = "+44 20 7946 0000"
	u.Address = baker()
	synced, err := cu.SyncStripeCustomerDetails(ctx)
	if err != nil {
		t.Fatalf("SyncStripeCustomerDetails: %v", err)
	}
	if synced.Name != "Ada Lovelace" || synced.Email != "ada@example.com" || synced.Phone != "+44 20 7946 0000" {
		t.Errorf("synced name, email, phone = %q, %q, %q", synced.Name, synced.Email, synced.Phone)
	}
	checkBakerAddress(t, synced.Address)

	fetched, err := cu.AsStripeCustomer(ctx)
	if err != nil {
		t.Fatalf("AsStripeCustomer: %v", err)
	}
	if fetched.Name != "Ada Lovelace" || fetched.Email != "ada@example.com" || fetched.Phone != "+44 20 7946 0000" {
		t.Errorf("fetched name, email, phone = %q, %q, %q", fetched.Name, fetched.Email, fetched.Phone)
	}
	checkBakerAddress(t, fetched.Address)
}

func TestStripeCustomerDetailsCanBeSyncedOrCreated(t *testing.T) {
	ctx := t.Context()
	u := &stripeUser{Name: "Ada Lovelace", Email: "ada@example.com"}
	c := newStripeClient(t, u)
	cu := c.For(u)

	created, err := cu.SyncOrCreateStripeCustomer(ctx, nil)
	if err != nil {
		t.Fatalf("first SyncOrCreateStripeCustomer: %v", err)
	}
	if created.Name != "Ada Lovelace" || created.Email != "ada@example.com" {
		t.Errorf("created name, email = %q, %q", created.Name, created.Email)
	}

	u.Name = "Grace Hopper"
	u.Email = "grace@example.com"
	synced, err := cu.SyncOrCreateStripeCustomer(ctx, nil)
	if err != nil {
		t.Fatalf("second SyncOrCreateStripeCustomer: %v", err)
	}
	if synced.ID != created.ID {
		t.Errorf("second call used customer %q, want the first customer %q", synced.ID, created.ID)
	}
	if synced.Name != "Grace Hopper" || synced.Email != "grace@example.com" {
		t.Errorf("synced name, email = %q, %q, want Grace Hopper, grace@example.com", synced.Name, synced.Email)
	}
}

// billingPortalConfigurationID returns the ID of the first active portal
// configuration of the account. When the account has none, it creates a
// minimal one and returns its ID, because Stripe refuses a portal session
// without one.
func billingPortalConfigurationID[M cashier.BillableModel](t *testing.T, c *cashier.Cashier[M]) string {
	t.Helper()
	ctx := t.Context()
	configs := c.Stripe().V1BillingPortalConfigurations
	list := configs.List(ctx, &stripe.BillingPortalConfigurationListParams{
		Active:     stripe.Bool(true),
		ListParams: stripe.ListParams{Limit: stripe.Int64(1)},
	})
	for config, err := range list.All(ctx) {
		if err != nil {
			t.Fatalf("list billing portal configurations: %v", err)
		}
		return config.ID
	}

	created, err := configs.Create(ctx, &stripe.BillingPortalConfigurationCreateParams{
		Name: stripe.String("test portal"),
		Features: &stripe.BillingPortalConfigurationCreateFeaturesParams{
			InvoiceHistory: &stripe.BillingPortalConfigurationCreateFeaturesInvoiceHistoryParams{
				Enabled: stripe.Bool(true),
			},
		},
	})
	if err != nil {
		t.Fatalf("create billing portal configuration: %v", err)
	}
	return created.ID
}

func TestStripeBillingPortalURL(t *testing.T) {
	ctx := t.Context()
	u := &stripeUser{Name: "Ada Lovelace", Email: "ada@example.com"}
	c := newStripeClient(t, u)
	cu := c.For(u)

	if _, err := cu.CreateAsStripeCustomer(ctx, nil); err != nil {
		t.Fatalf("CreateAsStripeCustomer: %v", err)
	}
	configID := billingPortalConfigurationID(t, c)

	got, err := cu.BillingPortalURL(ctx, "https://app.example/home", cashier.Options{"configuration": configID})
	if err != nil {
		t.Fatalf("BillingPortalURL: %v", err)
	}
	if !strings.HasPrefix(got, "https://billing.stripe.com/") {
		t.Errorf("URL = %q, want it to start with https://billing.stripe.com/", got)
	}
}

func TestStripeCustomerTaxIDs(t *testing.T) {
	ctx := t.Context()
	u := &stripeUser{Name: "Ada Lovelace", Email: "ada@example.com"}
	c := newStripeClient(t, u)
	cu := c.For(u)

	if _, err := cu.CreateAsStripeCustomer(ctx, nil); err != nil {
		t.Fatalf("CreateAsStripeCustomer: %v", err)
	}

	created, err := cu.CreateTaxID(ctx, "eu_vat", "BE0123456789")
	if err != nil {
		t.Fatalf("CreateTaxID: %v", err)
	}
	if created.Country != "BE" {
		t.Errorf("tax ID country = %q, want BE", created.Country)
	}
	if created.Type != stripe.TaxIDTypeEUVAT || created.Value != "BE0123456789" {
		t.Errorf("tax ID type, value = %q, %q, want eu_vat, BE0123456789", created.Type, created.Value)
	}

	ids, err := cu.TaxIDs(ctx, nil)
	if err != nil {
		t.Fatalf("TaxIDs: %v", err)
	}
	if len(ids) != 1 || ids[0].ID != created.ID {
		t.Fatalf("tax IDs = %d entries, want 1 with ID %q", len(ids), created.ID)
	}

	if err := cu.DeleteTaxID(ctx, created.ID); err != nil {
		t.Fatalf("DeleteTaxID: %v", err)
	}
	ids, err = cu.TaxIDs(ctx, nil)
	if err != nil {
		t.Fatalf("TaxIDs after delete: %v", err)
	}
	if len(ids) != 0 {
		t.Errorf("tax IDs after delete = %d entries, want 0", len(ids))
	}
}
