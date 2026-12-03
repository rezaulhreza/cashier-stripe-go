package cashiertest_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	cashier "github.com/rezaulhreza/cashier-stripe-go"
	"github.com/rezaulhreza/cashier-stripe-go/cashiertest"
	"github.com/stripe/stripe-go/v87"
)

type user struct {
	ID    int64
	Name  string
	Email string
	cashier.Billable
}

func (u *user) BillableKey() any    { return u.ID }
func (u *user) StripeName() string  { return u.Name }
func (u *user) StripeEmail() string { return u.Email }

// fakeSetup returns a client wired to a fresh fake, and a user with a row in
// the client's store.
func fakeSetup(t *testing.T) (*cashier.Cashier[*user], *cashiertest.FakeStripe, *user) {
	t.Helper()
	store := cashiertest.NewMemoryStore()
	store.AddBillable(int64(1))
	c, fake := cashiertest.New[*user](t, store)
	return c, fake, &user{ID: 1, Name: "Ada Lovelace", Email: "ada@example.com"}
}

func TestFakeCreatesAndReadsCustomers(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	c, fake, u := fakeSetup(t)

	created, err := c.For(u).CreateAsStripeCustomer(ctx, nil)
	if err != nil {
		t.Fatalf("CreateAsStripeCustomer: %v", err)
	}
	if created.ID != "cus_fake_1" || u.StripeID == nil || *u.StripeID != "cus_fake_1" {
		t.Fatalf("customer ID = %q, model ID = %v, want cus_fake_1", created.ID, u.StripeID)
	}
	if created.TaxExempt != stripe.CustomerTaxExemptNone {
		t.Errorf("TaxExempt = %q, want none", created.TaxExempt)
	}

	stored, ok := fake.Customer("cus_fake_1")
	if !ok || stored.Email != "ada@example.com" || stored.Name != "Ada Lovelace" {
		t.Fatalf("fake.Customer = %+v, %v", stored, ok)
	}
	got, err := c.For(u).AsStripeCustomer(ctx)
	if err != nil {
		t.Fatalf("AsStripeCustomer: %v", err)
	}
	if got.ID != "cus_fake_1" || got.Email != "ada@example.com" {
		t.Errorf("AsStripeCustomer = %+v", got)
	}
	if _, ok := fake.Customer("cus_missing"); ok {
		t.Error("fake.Customer found an ID that was never created")
	}
}

func TestFakeStoresNestedFields(t *testing.T) {
	t.Parallel()
	c, fake, u := fakeSetup(t)

	_, err := c.For(u).CreateAsStripeCustomer(context.Background(), cashier.Options{
		"description":       "Team plan",
		"phone":             "+441632960000",
		"address":           map[string]any{"line1": "1 High Street", "country": "GB"},
		"metadata":          map[string]string{"plan": "pro"},
		"preferred_locales": []string{"en", "fr"},
		"expand":            []string{"tax_ids"},
	})
	if err != nil {
		t.Fatalf("CreateAsStripeCustomer: %v", err)
	}
	got, _ := fake.Customer("cus_fake_1")
	if got.Description != "Team plan" || got.Phone != "+441632960000" {
		t.Errorf("description %q, phone %q", got.Description, got.Phone)
	}
	if got.Address == nil || got.Address.Line1 != "1 High Street" || got.Address.Country != "GB" {
		t.Errorf("Address = %+v", got.Address)
	}
	if got.Metadata["plan"] != "pro" {
		t.Errorf("Metadata = %v", got.Metadata)
	}
	if strings.Join(got.PreferredLocales, ",") != "en,fr" {
		t.Errorf("PreferredLocales = %v", got.PreferredLocales)
	}
}

func TestFakeUpdateRemovesEmptyFields(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	c, fake, u := fakeSetup(t)

	if _, err := c.For(u).CreateAsStripeCustomer(ctx, nil); err != nil {
		t.Fatalf("CreateAsStripeCustomer: %v", err)
	}
	u.Name = ""
	if _, err := c.For(u).SyncStripeCustomerDetails(ctx); err != nil {
		t.Fatalf("SyncStripeCustomerDetails: %v", err)
	}
	got, _ := fake.Customer("cus_fake_1")
	if got.Name != "" {
		t.Errorf("Name = %q, want it removed", got.Name)
	}
	if got.Email != "ada@example.com" {
		t.Errorf("Email = %q, want it kept", got.Email)
	}
}

func TestFakeUpdateRemovesAnObjectField(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	c, fake, u := fakeSetup(t)

	if _, err := c.For(u).CreateAsStripeCustomer(ctx, cashier.Options{"address": map[string]any{"line1": "1 High Street"}}); err != nil {
		t.Fatalf("CreateAsStripeCustomer: %v", err)
	}
	if _, err := c.For(u).UpdateStripeCustomer(ctx, cashier.Options{"address": nil}); err != nil {
		t.Fatalf("UpdateStripeCustomer: %v", err)
	}
	if got, _ := fake.Customer("cus_fake_1"); got.Address != nil {
		t.Errorf("Address = %+v, want it removed", got.Address)
	}
}

func TestFakeUpdateMergesNestedFields(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	c, fake, u := fakeSetup(t)

	_, err := c.For(u).CreateAsStripeCustomer(ctx, cashier.Options{
		"metadata": map[string]string{"plan": "pro", "seats": "3"},
	})
	if err != nil {
		t.Fatalf("CreateAsStripeCustomer: %v", err)
	}
	_, err = c.For(u).UpdateStripeCustomer(ctx, cashier.Options{
		"metadata":    map[string]string{"seats": "", "region": "eu"},
		"tax_exempt":  "reverse",
		"description": "Updated",
	})
	if err != nil {
		t.Fatalf("UpdateStripeCustomer: %v", err)
	}
	got, _ := fake.Customer("cus_fake_1")
	if len(got.Metadata) != 2 || got.Metadata["plan"] != "pro" || got.Metadata["region"] != "eu" {
		t.Errorf("Metadata = %v, want plan and region only", got.Metadata)
	}
	if got.TaxExempt != stripe.CustomerTaxExemptReverse || got.Description != "Updated" {
		t.Errorf("TaxExempt %q, Description %q", got.TaxExempt, got.Description)
	}
}

func TestFakeIgnoresUnstoredParameters(t *testing.T) {
	t.Parallel()
	c, fake, u := fakeSetup(t)

	if _, err := c.For(u).CreateAsStripeCustomer(context.Background(), cashier.Options{"balance": 500}); err != nil {
		t.Fatalf("CreateAsStripeCustomer: %v", err)
	}
	if got, _ := fake.Customer("cus_fake_1"); got.Balance != 0 {
		t.Errorf("Balance = %d, want it not stored", got.Balance)
	}
	if reqs := fake.Requests(); len(reqs) != 1 || reqs[0].Params.Get("balance") != "500" {
		t.Errorf("Requests = %+v, want the balance parameter recorded", reqs)
	}
}

func TestFakeUpdateResetsTaxExempt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	c, fake, u := fakeSetup(t)

	if _, err := c.For(u).CreateAsStripeCustomer(ctx, cashier.Options{"tax_exempt": "reverse"}); err != nil {
		t.Fatalf("CreateAsStripeCustomer: %v", err)
	}
	if got, _ := fake.Customer("cus_fake_1"); got.TaxExempt != stripe.CustomerTaxExemptReverse {
		t.Fatalf("TaxExempt = %q, want reverse", got.TaxExempt)
	}
	if _, err := c.For(u).UpdateStripeCustomer(ctx, cashier.Options{"tax_exempt": ""}); err != nil {
		t.Fatalf("UpdateStripeCustomer: %v", err)
	}
	if got, _ := fake.Customer("cus_fake_1"); got.TaxExempt != stripe.CustomerTaxExemptNone {
		t.Errorf("TaxExempt = %q, want none", got.TaxExempt)
	}
}

func TestFakeBillingPortalSession(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	c, fake, u := fakeSetup(t)

	if _, err := c.For(u).CreateAsStripeCustomer(ctx, nil); err != nil {
		t.Fatalf("CreateAsStripeCustomer: %v", err)
	}
	url, err := c.For(u).BillingPortalURL(ctx, "https://app.example/home", nil)
	if err != nil {
		t.Fatalf("BillingPortalURL: %v", err)
	}
	if want := "https://billing.stripe.com/p/session/fake_1"; url != want {
		t.Errorf("url = %q, want %q", url, want)
	}
	url, err = c.For(u).BillingPortalURL(ctx, "", nil)
	if err != nil {
		t.Fatalf("second BillingPortalURL: %v", err)
	}
	if want := "https://billing.stripe.com/p/session/fake_2"; url != want {
		t.Errorf("second url = %q, want %q", url, want)
	}

	var session stripe.BillingPortalSession
	err = fake.Backends().API.CallRaw(http.MethodPost, "/v1/billing_portal/sessions", "sk_test_fake",
		[]byte("customer=cus_fake_1&return_url=https%3A%2F%2Fapp.example%2Fhome"), nil, &session)
	if err != nil {
		t.Fatalf("CallRaw: %v", err)
	}
	if session.ReturnURL != "https://app.example/home" {
		t.Errorf("ReturnURL = %q", session.ReturnURL)
	}
}

func TestFakeBillingPortalNeedsExistingCustomer(t *testing.T) {
	t.Parallel()
	c, fake, u := fakeSetup(t)
	u.StripeID = ptr("cus_missing")

	if _, err := c.For(u).BillingPortalURL(context.Background(), "", nil); !isMissing(err) {
		t.Errorf("unknown customer: err = %v, want a 404 *stripe.Error", err)
	}

	var session stripe.BillingPortalSession
	err := fake.Backends().API.CallRaw(http.MethodPost, "/v1/billing_portal/sessions", "sk_test_fake", nil, nil, &session)
	var se *stripe.Error
	if !errors.As(err, &se) || se.HTTPStatusCode != http.StatusBadRequest || se.Code != stripe.ErrorCodeParameterMissing {
		t.Errorf("no customer: err = %v, want a 400 parameter_missing *stripe.Error", err)
	}
}

func TestFakeTaxIDs(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	c, _, u := fakeSetup(t)
	cu := c.For(u)

	if _, err := cu.CreateAsStripeCustomer(ctx, nil); err != nil {
		t.Fatalf("CreateAsStripeCustomer: %v", err)
	}
	created, err := cu.CreateTaxID(ctx, "eu_vat", "BE0123456789")
	if err != nil {
		t.Fatalf("CreateTaxID: %v", err)
	}
	if created.ID != "txi_fake_1" || created.Country != "BE" || created.Value != "BE0123456789" || created.Type != stripe.TaxIDTypeEUVAT {
		t.Errorf("created = %+v", created)
	}

	ids, err := cu.TaxIDs(ctx, nil)
	if err != nil || len(ids) != 1 || ids[0].ID != "txi_fake_1" {
		t.Fatalf("TaxIDs = %+v, %v", ids, err)
	}
	found, err := cu.FindTaxID(ctx, "txi_fake_1")
	if err != nil || found == nil || found.Value != "BE0123456789" {
		t.Fatalf("FindTaxID = %+v, %v", found, err)
	}
	missing, err := cu.FindTaxID(ctx, "txi_missing")
	if err != nil || missing != nil {
		t.Fatalf("FindTaxID(txi_missing) = %+v, %v, want nil, nil", missing, err)
	}

	if err := cu.DeleteTaxID(ctx, "txi_fake_1"); err != nil {
		t.Fatalf("DeleteTaxID: %v", err)
	}
	if ids, err := cu.TaxIDs(ctx, nil); err != nil || len(ids) != 0 {
		t.Fatalf("TaxIDs after delete = %+v, %v", ids, err)
	}
	if err := cu.DeleteTaxID(ctx, "txi_fake_1"); err != nil {
		t.Errorf("second DeleteTaxID: %v", err)
	}
}

func TestFakeListsTaxIDsNewestFirst(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	c, _, u := fakeSetup(t)
	cu := c.For(u)

	if _, err := cu.CreateAsStripeCustomer(ctx, nil); err != nil {
		t.Fatalf("CreateAsStripeCustomer: %v", err)
	}
	for _, value := range []string{"GB123456789", "GB987654321", "GB555555555"} {
		if _, err := cu.CreateTaxID(ctx, "gb_vat", value); err != nil {
			t.Fatalf("CreateTaxID(%s): %v", value, err)
		}
	}
	ids, err := cu.TaxIDs(ctx, nil)
	if err != nil {
		t.Fatalf("TaxIDs: %v", err)
	}
	var got []string
	for _, id := range ids {
		got = append(got, id.ID)
	}
	if want := "txi_fake_3,txi_fake_2,txi_fake_1"; strings.Join(got, ",") != want {
		t.Errorf("TaxIDs = %s, want %s", strings.Join(got, ","), want)
	}
}

func TestFakeCreateTaxIDNeedsTypeAndValue(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, body, param string
	}{
		{"no type", "value=GB123456789", "type"},
		{"empty type", "type=&value=GB123456789", "type"},
		{"no value", "type=gb_vat", "value"},
		{"empty value", "type=gb_vat&value=", "value"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			c, fake, u := fakeSetup(t)
			if _, err := c.For(u).CreateAsStripeCustomer(ctx, nil); err != nil {
				t.Fatalf("CreateAsStripeCustomer: %v", err)
			}

			var created stripe.TaxID
			err := fake.Backends().API.CallRaw(http.MethodPost, "/v1/customers/cus_fake_1/tax_ids", "sk_test_fake", []byte(tt.body), nil, &created)
			var se *stripe.Error
			if !errors.As(err, &se) {
				t.Fatalf("err = %v, want a *stripe.Error", err)
			}
			if se.HTTPStatusCode != http.StatusBadRequest || se.Type != stripe.ErrorTypeInvalidRequest || se.Code != stripe.ErrorCodeParameterMissing || se.Param != tt.param {
				t.Errorf("error = %+v, want 400 invalid_request_error parameter_missing with Param %q", se, tt.param)
			}
			if ids, err := c.For(u).TaxIDs(ctx, nil); err != nil || len(ids) != 0 {
				t.Errorf("TaxIDs = %+v, %v, want none stored", ids, err)
			}
		})
	}
}

func TestFakeDerivesCountryOnlyForEUVAT(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	c, _, u := fakeSetup(t)
	cu := c.For(u)
	if _, err := cu.CreateAsStripeCustomer(ctx, nil); err != nil {
		t.Fatalf("CreateAsStripeCustomer: %v", err)
	}
	created, err := cu.CreateTaxID(ctx, "gb_vat", "GB123456789")
	if err != nil {
		t.Fatalf("CreateTaxID: %v", err)
	}
	if created.Country != "" {
		t.Errorf("Country = %q, want none for gb_vat", created.Country)
	}
}

func TestFakeMissingTaxIDNamesTheIDParam(t *testing.T) {
	t.Parallel()
	c, fake, u := fakeSetup(t)
	if _, err := c.For(u).CreateAsStripeCustomer(context.Background(), nil); err != nil {
		t.Fatalf("CreateAsStripeCustomer: %v", err)
	}

	var got stripe.TaxID
	err := fake.Backends().API.CallRaw(http.MethodGet, "/v1/customers/cus_fake_1/tax_ids/txi_missing", "sk_test_fake", nil, nil, &got)
	var se *stripe.Error
	if !errors.As(err, &se) || se.Code != stripe.ErrorCodeResourceMissing || se.Param != "id" {
		t.Errorf("err = %v, want a resource_missing *stripe.Error with Param id", err)
	}
}

func TestFakeStopsOnDoneContext(t *testing.T) {
	t.Parallel()
	c, fake, u := fakeSetup(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := c.For(u).CreateAsStripeCustomer(ctx, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if reqs := fake.Requests(); len(reqs) != 0 {
		t.Errorf("Requests = %+v, want none recorded", reqs)
	}
	if _, ok := fake.Customer("cus_fake_1"); ok {
		t.Error("a customer was created for a cancelled context")
	}
}

func TestFakeDeleteTaxIDReturnsDeletedObject(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	c, fake, u := fakeSetup(t)
	if _, err := c.For(u).CreateAsStripeCustomer(ctx, nil); err != nil {
		t.Fatalf("CreateAsStripeCustomer: %v", err)
	}
	if _, err := c.For(u).CreateTaxID(ctx, "gb_vat", "GB123456789"); err != nil {
		t.Fatalf("CreateTaxID: %v", err)
	}

	var deleted stripe.TaxID
	err := fake.Backends().API.CallRaw(http.MethodDelete, "/v1/customers/cus_fake_1/tax_ids/txi_fake_1", "sk_test_fake", nil, nil, &deleted)
	if err != nil {
		t.Fatalf("CallRaw: %v", err)
	}
	if deleted.ID != "txi_fake_1" || !deleted.Deleted {
		t.Errorf("deleted = %+v", deleted)
	}
}

func TestFakeUnknownCustomer(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		call func(context.Context, *cashier.Customer[*user]) error
	}{
		{"read", func(ctx context.Context, cu *cashier.Customer[*user]) error {
			_, err := cu.AsStripeCustomer(ctx)
			return err
		}},
		{"update", func(ctx context.Context, cu *cashier.Customer[*user]) error {
			_, err := cu.UpdateStripeCustomer(ctx, cashier.Options{"name": "Ada"})
			return err
		}},
		{"list tax IDs", func(ctx context.Context, cu *cashier.Customer[*user]) error {
			_, err := cu.TaxIDs(ctx, nil)
			return err
		}},
		{"create tax ID", func(ctx context.Context, cu *cashier.Customer[*user]) error {
			_, err := cu.CreateTaxID(ctx, "eu_vat", "BE0123456789")
			return err
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c, _, u := fakeSetup(t)
			u.StripeID = ptr("cus_missing")

			err := tt.call(context.Background(), c.For(u))
			var se *stripe.Error
			if !errors.As(err, &se) {
				t.Fatalf("err = %v, want a *stripe.Error", err)
			}
			if se.HTTPStatusCode != http.StatusNotFound || se.Type != stripe.ErrorTypeInvalidRequest || se.Code != stripe.ErrorCodeResourceMissing {
				t.Errorf("error = %+v, want 404 invalid_request_error resource_missing", se)
			}
			if se.Param != "id" {
				t.Errorf("Param = %q, want id", se.Param)
			}
		})
	}
}

func TestFakeRejectsUnsupportedEndpoints(t *testing.T) {
	t.Parallel()
	_, fake, _ := fakeSetup(t)
	backends := fake.Backends()
	var customer stripe.Customer

	tests := []struct {
		name string
		call func() error
		want string
	}{
		{"CallRaw", func() error {
			return backends.API.CallRaw(http.MethodPost, "/v1/charges", "sk_test_fake", nil, nil, &customer)
		}, "POST /v1/charges"},
		{"CallRaw wrong method", func() error {
			return backends.API.CallRaw(http.MethodDelete, "/v1/customers/cus_fake_1", "sk_test_fake", nil, nil, &customer)
		}, "DELETE /v1/customers/cus_fake_1"},
		{"Call", func() error {
			return backends.API.Call(http.MethodGet, "/v1/charges", "sk_test_fake", nil, &customer)
		}, "GET /v1/charges"},
		{"CallStreaming", func() error {
			return backends.API.CallStreaming(http.MethodGet, "/v1/files", "sk_test_fake", nil, nil)
		}, "GET /v1/files"},
		{"CallMultipart", func() error {
			return backends.API.CallMultipart(http.MethodPost, "/v1/files", "sk_test_fake", "b", nil, nil, &customer)
		}, "POST /v1/files"},
		{"Connect", func() error {
			return backends.Connect.CallRaw(http.MethodPost, "/v1/accounts", "sk_test_fake", nil, nil, &customer)
		}, "POST /v1/accounts"},
		{"Uploads", func() error {
			return backends.Uploads.CallRaw(http.MethodPost, "/v1/files", "sk_test_fake", nil, nil, &customer)
		}, "POST /v1/files"},
		{"MeterEvents", func() error {
			return backends.MeterEvents.CallRaw(http.MethodPost, "/v1/billing/meter_events", "sk_test_fake", nil, nil, &customer)
		}, "POST /v1/billing/meter_events"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := tt.call()
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want one that names %q", err, tt.want)
			}
			if !errors.Is(err, cashiertest.ErrUnsupportedRequest) {
				t.Errorf("err = %v, want it to wrap ErrUnsupportedRequest", err)
			}
		})
	}
}

func TestFakeDecodesPercentEncodedPaths(t *testing.T) {
	t.Parallel()
	c, fake, u := fakeSetup(t)
	if _, err := c.For(u).CreateAsStripeCustomer(context.Background(), nil); err != nil {
		t.Fatalf("CreateAsStripeCustomer: %v", err)
	}
	api := fake.Backends().API

	var got stripe.Customer
	if err := api.CallRaw(http.MethodGet, "/v1/customers/cus%5Ffake%5F1", "sk_test_fake", nil, nil, &got); err != nil {
		t.Fatalf("CallRaw with an encoded ID: %v", err)
	}
	if got.ID != "cus_fake_1" {
		t.Errorf("ID = %q, want cus_fake_1", got.ID)
	}

	err := api.CallRaw(http.MethodGet, "/v1/customers/%zz", "sk_test_fake", nil, nil, &got)
	if !errors.Is(err, cashiertest.ErrUnsupportedRequest) {
		t.Errorf("invalid escape: err = %v, want ErrUnsupportedRequest", err)
	}
}

func TestFakeIsSafeForConcurrentUse(t *testing.T) {
	t.Parallel()
	const n = 20
	store := cashiertest.NewMemoryStore()
	c, fake := cashiertest.New[*user](t, store)

	users := make([]*user, n)
	for i := range users {
		users[i] = &user{ID: int64(i + 1), Email: fmt.Sprintf("user%d@example.com", i+1)}
		store.AddBillable(users[i].ID)
	}

	var wg sync.WaitGroup
	errs := make(chan error, n)
	for _, u := range users {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := c.For(u).CreateAsStripeCustomer(context.Background(), nil)
			errs <- err
			_ = fake.Requests()
			_, _ = fake.Customer("cus_fake_1")
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("CreateAsStripeCustomer: %v", err)
		}
	}

	seen := make(map[string]bool)
	for _, u := range users {
		id := *u.StripeID
		if seen[id] {
			t.Errorf("customer ID %q was used twice", id)
		}
		seen[id] = true
	}
	if len(seen) != n || len(fake.Requests()) != n {
		t.Errorf("%d distinct IDs and %d requests, want %d of each", len(seen), len(fake.Requests()), n)
	}
}

func TestFakeRecordsRequests(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	c, fake, u := fakeSetup(t)

	if _, err := c.For(u).CreateAsStripeCustomer(ctx, nil); err != nil {
		t.Fatalf("CreateAsStripeCustomer: %v", err)
	}
	if _, err := c.For(u).AsStripeCustomer(ctx, "tax_ids"); err != nil {
		t.Fatalf("AsStripeCustomer: %v", err)
	}

	reqs := fake.Requests()
	if len(reqs) != 2 {
		t.Fatalf("len(Requests) = %d, want 2", len(reqs))
	}
	if reqs[0].Method != http.MethodPost || reqs[0].Path != "/v1/customers" || reqs[0].Params.Get("email") != "ada@example.com" {
		t.Errorf("Requests()[0] = %+v", reqs[0])
	}
	if reqs[1].Method != http.MethodGet || reqs[1].Path != "/v1/customers/cus_fake_1" || reqs[1].Params.Get("expand[0]") != "tax_ids" {
		t.Errorf("Requests()[1] = %+v", reqs[1])
	}

	reqs[0].Params.Set("email", "changed@example.com")
	if got := fake.Requests()[0].Params.Get("email"); got != "ada@example.com" {
		t.Errorf("Requests returned a slice that shares memory with the fake: email = %q", got)
	}
}

func TestFakeCustomerReturnsCopies(t *testing.T) {
	t.Parallel()
	c, fake, u := fakeSetup(t)
	if _, err := c.For(u).CreateAsStripeCustomer(context.Background(), cashier.Options{"metadata": map[string]string{"plan": "pro"}}); err != nil {
		t.Fatalf("CreateAsStripeCustomer: %v", err)
	}

	got, _ := fake.Customer("cus_fake_1")
	got.Email = "changed@example.com"
	got.Metadata["plan"] = "changed"

	again, _ := fake.Customer("cus_fake_1")
	if again.Email != "ada@example.com" || again.Metadata["plan"] != "pro" {
		t.Errorf("a change to a returned customer reached the fake: %+v", again)
	}
}

func TestNewUsesTheFakeKeyAndBackends(t *testing.T) {
	t.Parallel()
	c, fake := cashiertest.New[*user](t, cashiertest.NewMemoryStore())
	if got := c.Config().Secret; got != "sk_test_fake" {
		t.Errorf("Secret = %q, want sk_test_fake", got)
	}
	if fake == nil {
		t.Fatal("New returned a nil FakeStripe")
	}
}

func isMissing(err error) bool {
	var se *stripe.Error
	return errors.As(err, &se) && se.HTTPStatusCode == http.StatusNotFound
}

func ptr[T any](v T) *T { return &v }
