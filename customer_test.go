package cashier_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	cashier "github.com/rezaulhreza/cashier-stripe-go"
	"github.com/rezaulhreza/cashier-stripe-go/cashiertest"
)

const portalSessionJSON = `{"id": "bps_1", "object": "billing_portal.session", "url": "https://billing.stripe.com/p/session/test_1"}`

func newAda() *user {
	return &user{ID: 1, Name: "Ada Lovelace", Email: "ada@example.com"}
}

func newAdaWithStripeID(id string) *user {
	u := newAda()
	u.StripeID = ptr(id)
	return u
}

func TestCreateAsStripeCustomerSendsDetailsAndStoresID(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fake, store, c := setup(t)
	fake.on("POST", "/v1/customers", 200, customerJSON("cus_123"))
	u := newAda()

	got, err := c.For(u).CreateAsStripeCustomer(ctx, nil)
	if err != nil {
		t.Fatalf("CreateAsStripeCustomer: %v", err)
	}
	if got.ID != "cus_123" {
		t.Errorf("customer ID = %q, want cus_123", got.ID)
	}

	reqs := fake.requests()
	if len(reqs) != 1 {
		t.Fatalf("requests = %d, want 1", len(reqs))
	}
	if v := reqs[0].Form.Get("name"); v != "Ada Lovelace" {
		t.Errorf("name = %q, want Ada Lovelace", v)
	}
	if v := reqs[0].Form.Get("email"); v != "ada@example.com" {
		t.Errorf("email = %q, want ada@example.com", v)
	}
	for _, k := range []string{"phone", "address[city]", "metadata[a]", "preferred_locales[0]"} {
		if reqs[0].Form.Has(k) {
			t.Errorf("form has %q, want it left out", k)
		}
	}

	if u.StripeID == nil || *u.StripeID != "cus_123" {
		t.Fatalf("model StripeID = %v, want cus_123", u.StripeID)
	}
	rec, err := store.FindBillableByStripeID(ctx, "cus_123")
	if err != nil {
		t.Fatalf("FindBillableByStripeID: %v", err)
	}
	if rec.Key != int64(1) {
		t.Errorf("stored key = %v, want int64(1)", rec.Key)
	}
}

type richUser struct {
	user
}

func (richUser) StripePhone() string { return "+441632960000" }
func (richUser) StripeAddress() *cashier.Address {
	return &cashier.Address{City: "London", Country: "GB", Line1: "1 Example Street", PostalCode: "N1 1AA"}
}
func (richUser) StripePreferredLocales() []string { return []string{"en", "fr"} }
func (richUser) StripeMetadata() map[string]string {
	return map[string]string{"plan": "pro"}
}

func TestCreateAsStripeCustomerSendsOptionalDetails(t *testing.T) {
	t.Parallel()
	fake := newFakeStripe(t)
	store := storeWithKey1()
	c := cashiertest.NewCashier[*richUser](t, fake.url(), store)
	fake.on("POST", "/v1/customers", 200, customerJSON("cus_123"))
	u := &richUser{user: user{ID: 1, Name: "Ada Lovelace", Email: "ada@example.com"}}

	if _, err := c.For(u).CreateAsStripeCustomer(context.Background(), nil); err != nil {
		t.Fatalf("CreateAsStripeCustomer: %v", err)
	}

	form := fake.requests()[0].Form
	want := map[string]string{
		"phone":                "+441632960000",
		"address[city]":        "London",
		"address[country]":     "GB",
		"address[line1]":       "1 Example Street",
		"address[postal_code]": "N1 1AA",
		"preferred_locales[0]": "en",
		"preferred_locales[1]": "fr",
		"metadata[plan]":       "pro",
	}
	for k, v := range want {
		if got := form.Get(k); got != v {
			t.Errorf("%s = %q, want %q", k, got, v)
		}
	}
	for _, k := range []string{"address[line2]", "address[state]"} {
		if form.Has(k) {
			t.Errorf("form has %q, want empty address fields left out", k)
		}
	}
}

// emptyUser implements every optional method and returns an empty value from
// each, so a create request must carry none of them.
type emptyUser struct {
	user
}

func (emptyUser) StripeName() string                { return "" }
func (emptyUser) StripeEmail() string               { return "" }
func (emptyUser) StripePhone() string               { return "" }
func (emptyUser) StripeAddress() *cashier.Address   { return &cashier.Address{} }
func (emptyUser) StripePreferredLocales() []string  { return []string{} }
func (emptyUser) StripeMetadata() map[string]string { return map[string]string{} }

func TestCreateAsStripeCustomerLeavesOutEmptyDetails(t *testing.T) {
	t.Parallel()
	fake := newFakeStripe(t)
	c := cashiertest.NewCashier[*emptyUser](t, fake.url(), storeWithKey1())
	fake.on("POST", "/v1/customers", 200, customerJSON("cus_123"))

	if _, err := c.For(&emptyUser{user: user{ID: 1}}).CreateAsStripeCustomer(context.Background(), nil); err != nil {
		t.Fatalf("CreateAsStripeCustomer: %v", err)
	}
	if body := fake.requests()[0].Body; body != "" {
		t.Errorf("body = %q, want an empty request body", body)
	}
}

func TestCreateAsStripeCustomerCallerOptionsWin(t *testing.T) {
	t.Parallel()
	fake, _, c := setup(t)
	fake.on("POST", "/v1/customers", 200, customerJSON("cus_123"))

	_, err := c.For(newAda()).CreateAsStripeCustomer(context.Background(), cashier.Options{"name": "Override"})
	if err != nil {
		t.Fatalf("CreateAsStripeCustomer: %v", err)
	}
	if got := fake.requests()[0].Form.Get("name"); got != "Override" {
		t.Errorf("name = %q, want Override", got)
	}
}

func TestCreateAsStripeCustomerFailsWhenCustomerExists(t *testing.T) {
	t.Parallel()
	fake, _, c := setup(t)

	_, err := c.For(newAdaWithStripeID("cus_1")).CreateAsStripeCustomer(context.Background(), nil)
	if !errors.Is(err, cashier.ErrCustomerAlreadyCreated) {
		t.Fatalf("err = %v, want ErrCustomerAlreadyCreated", err)
	}
	if !strings.Contains(err.Error(), "cus_1") || !strings.Contains(err.Error(), "user") {
		t.Errorf("err = %q, want it to name the model type and cus_1", err)
	}
	if n := len(fake.requests()); n != 0 {
		t.Errorf("requests = %d, want 0", n)
	}
}

func TestCreateAsStripeCustomerKeepsModelWhenStoreFails(t *testing.T) {
	t.Parallel()
	fake := newFakeStripe(t)
	c := cashiertest.NewCashier[*user](t, fake.url(), cashiertest.NewMemoryStore())
	fake.on("POST", "/v1/customers", 200, customerJSON("cus_123"))
	u := newAda()

	got, err := c.For(u).CreateAsStripeCustomer(context.Background(), nil)
	if !errors.Is(err, cashier.ErrBillableNotFound) {
		t.Fatalf("err = %v, want ErrBillableNotFound", err)
	}
	if u.StripeID != nil {
		t.Errorf("model StripeID = %q, want nil after a store failure", *u.StripeID)
	}
	if got == nil || got.ID != "cus_123" {
		t.Errorf("customer = %+v, want the Stripe customer cus_123", got)
	}
}

func TestCreateAsStripeCustomerSendsRequestOptions(t *testing.T) {
	t.Parallel()
	fake, _, c := setup(t)
	fake.on("POST", "/v1/customers", 200, customerJSON("cus_123"))

	_, err := c.For(newAda()).CreateAsStripeCustomer(context.Background(), nil, cashier.WithIdempotencyKey("idem_1"))
	if err != nil {
		t.Fatalf("CreateAsStripeCustomer: %v", err)
	}
	if got := fake.requests()[0].Header.Get("Idempotency-Key"); got != "idem_1" {
		t.Errorf("Idempotency-Key = %q, want idem_1", got)
	}
}

func TestMethodsRequireStripeID(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		call func(*cashier.Customer[*user]) error
	}{
		{"AsStripeCustomer", func(cu *cashier.Customer[*user]) error {
			_, err := cu.AsStripeCustomer(context.Background())
			return err
		}},
		{"UpdateStripeCustomer", func(cu *cashier.Customer[*user]) error {
			_, err := cu.UpdateStripeCustomer(context.Background(), nil)
			return err
		}},
		{"SyncStripeCustomerDetails", func(cu *cashier.Customer[*user]) error {
			_, err := cu.SyncStripeCustomerDetails(context.Background())
			return err
		}},
		{"BillingPortalURL", func(cu *cashier.Customer[*user]) error {
			_, err := cu.BillingPortalURL(context.Background(), "", nil)
			return err
		}},
		{"RedirectToBillingPortal", func(cu *cashier.Customer[*user]) error {
			return cu.RedirectToBillingPortal(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil), "", nil)
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake, _, c := setup(t)
			err := tc.call(c.For(newAda()))
			if !errors.Is(err, cashier.ErrInvalidCustomer) {
				t.Fatalf("err = %v, want ErrInvalidCustomer", err)
			}
			if !strings.Contains(err.Error(), "user") {
				t.Errorf("err = %q, want it to name the model type", err)
			}
			if n := len(fake.requests()); n != 0 {
				t.Errorf("requests = %d, want 0", n)
			}
		})
	}
}

// noFieldsUser is a model whose BillableFields method returns nil, which a
// type can do by mistake.
type noFieldsUser struct{}

func (*noFieldsUser) BillableKey() any                  { return int64(1) }
func (*noFieldsUser) BillableFields() *cashier.Billable { return nil }

func TestMethodsReturnErrorWhenBillableFieldsIsNil(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tests := []struct {
		name string
		call func(*cashier.Customer[*noFieldsUser]) error
	}{
		{"CreateAsStripeCustomer", func(cu *cashier.Customer[*noFieldsUser]) error {
			_, err := cu.CreateAsStripeCustomer(ctx, nil)
			return err
		}},
		{"CreateOrGetStripeCustomer", func(cu *cashier.Customer[*noFieldsUser]) error {
			_, err := cu.CreateOrGetStripeCustomer(ctx, nil)
			return err
		}},
		{"UpdateOrCreateStripeCustomer", func(cu *cashier.Customer[*noFieldsUser]) error {
			_, err := cu.UpdateOrCreateStripeCustomer(ctx, nil)
			return err
		}},
		{"SyncOrCreateStripeCustomer", func(cu *cashier.Customer[*noFieldsUser]) error {
			_, err := cu.SyncOrCreateStripeCustomer(ctx, nil)
			return err
		}},
		{"UpdateStripeCustomer", func(cu *cashier.Customer[*noFieldsUser]) error {
			_, err := cu.UpdateStripeCustomer(ctx, nil)
			return err
		}},
		{"AsStripeCustomer", func(cu *cashier.Customer[*noFieldsUser]) error {
			_, err := cu.AsStripeCustomer(ctx)
			return err
		}},
		{"BillingPortalURL", func(cu *cashier.Customer[*noFieldsUser]) error {
			_, err := cu.BillingPortalURL(ctx, "", nil)
			return err
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := newFakeStripe(t)
			c := cashiertest.NewCashier[*noFieldsUser](t, fake.url(), storeWithKey1())
			cu := c.For(&noFieldsUser{})

			err := tc.call(cu)
			if !errors.Is(err, cashier.ErrInvalidCustomer) {
				t.Fatalf("err = %v, want ErrInvalidCustomer", err)
			}
			if cu.StripeID() != "" || cu.HasStripeID() {
				t.Errorf("StripeID = %q, HasStripeID = %t, want none", cu.StripeID(), cu.HasStripeID())
			}
			if n := len(fake.requests()); n != 0 {
				t.Errorf("requests = %d, want 0", n)
			}
		})
	}
}

func TestAsStripeCustomerSendsExpand(t *testing.T) {
	t.Parallel()
	fake, _, c := setup(t)
	fake.on("GET", "/v1/customers/cus_1", 200, customerJSON("cus_1"))

	got, err := c.For(newAdaWithStripeID("cus_1")).AsStripeCustomer(context.Background(), "invoice_settings.default_payment_method")
	if err != nil {
		t.Fatalf("AsStripeCustomer: %v", err)
	}
	if got.ID != "cus_1" {
		t.Errorf("customer ID = %q, want cus_1", got.ID)
	}
	if v := fake.requests()[0].Form.Get("expand[0]"); v != "invoice_settings.default_payment_method" {
		t.Errorf("expand[0] = %q, want invoice_settings.default_payment_method", v)
	}
}

func TestCreateOrGetReturnsExistingCustomer(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		expand any
	}{
		{"string slice", []string{"tax"}},
		{"any slice", []any{"tax"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake, _, c := setup(t)
			fake.on("GET", "/v1/customers/cus_1", 200, customerJSON("cus_1"))

			got, err := c.For(newAdaWithStripeID("cus_1")).CreateOrGetStripeCustomer(context.Background(), cashier.Options{"expand": tc.expand})
			if err != nil {
				t.Fatalf("CreateOrGetStripeCustomer: %v", err)
			}
			if got.ID != "cus_1" {
				t.Errorf("customer ID = %q, want cus_1", got.ID)
			}
			reqs := fake.requests()
			if len(reqs) != 1 || reqs[0].Method != "GET" {
				t.Fatalf("requests = %+v, want one GET", reqs)
			}
			if v := reqs[0].Form.Get("expand[0]"); v != "tax" {
				t.Errorf("expand[0] = %q, want tax", v)
			}
		})
	}
}

func TestCreateOrGetCreatesWhenNoID(t *testing.T) {
	t.Parallel()
	fake, _, c := setup(t)
	fake.on("POST", "/v1/customers", 200, customerJSON("cus_123"))

	got, err := c.For(newAda()).CreateOrGetStripeCustomer(context.Background(), nil)
	if err != nil {
		t.Fatalf("CreateOrGetStripeCustomer: %v", err)
	}
	if got.ID != "cus_123" {
		t.Errorf("customer ID = %q, want cus_123", got.ID)
	}
}

func TestCreateOrGetRejectsInvalidExpand(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		expand any
	}{
		{"string", "tax"},
		{"any slice with a number", []any{"tax", 1}},
		{"int slice", []int{1}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake, _, c := setup(t)

			_, err := c.For(newAdaWithStripeID("cus_1")).CreateOrGetStripeCustomer(context.Background(), cashier.Options{"expand": tc.expand})
			if !errors.Is(err, cashier.ErrInvalidOptions) {
				t.Fatalf("err = %v, want ErrInvalidOptions", err)
			}
			if n := len(fake.requests()); n != 0 {
				t.Errorf("requests = %d, want 0", n)
			}
		})
	}
}

func TestUpdateOrCreateUpdatesWhenIDExists(t *testing.T) {
	t.Parallel()
	fake, _, c := setup(t)
	fake.on("POST", "/v1/customers/cus_1", 200, customerJSON("cus_1"))

	_, err := c.For(newAdaWithStripeID("cus_1")).UpdateOrCreateStripeCustomer(context.Background(), cashier.Options{"description": "Hello World"})
	if err != nil {
		t.Fatalf("UpdateOrCreateStripeCustomer: %v", err)
	}
	reqs := fake.requests()
	if len(reqs) != 1 || reqs[0].Path != "/v1/customers/cus_1" {
		t.Fatalf("requests = %+v, want one POST to /v1/customers/cus_1", reqs)
	}
	if v := reqs[0].Form.Get("description"); v != "Hello World" {
		t.Errorf("description = %q, want Hello World", v)
	}
}

func TestUpdateOrCreateCreatesWhenNoID(t *testing.T) {
	t.Parallel()
	fake, _, c := setup(t)
	fake.on("POST", "/v1/customers", 200, customerJSON("cus_123"))

	_, err := c.For(newAda()).UpdateOrCreateStripeCustomer(context.Background(), cashier.Options{"description": "Hello World"})
	if err != nil {
		t.Fatalf("UpdateOrCreateStripeCustomer: %v", err)
	}
	if v := fake.requests()[0].Form.Get("description"); v != "Hello World" {
		t.Errorf("description = %q, want Hello World", v)
	}
}

func TestOrCreateMethodsSendRequestOptionsOnCreate(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		call func(*cashier.Customer[*user], ...cashier.RequestOption) error
	}{
		{"UpdateOrCreateStripeCustomer", func(cu *cashier.Customer[*user], ro ...cashier.RequestOption) error {
			_, err := cu.UpdateOrCreateStripeCustomer(context.Background(), nil, ro...)
			return err
		}},
		{"SyncOrCreateStripeCustomer", func(cu *cashier.Customer[*user], ro ...cashier.RequestOption) error {
			_, err := cu.SyncOrCreateStripeCustomer(context.Background(), nil, ro...)
			return err
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake, _, c := setup(t)
			fake.on("POST", "/v1/customers", 200, customerJSON("cus_123"))

			if err := tc.call(c.For(newAda()), cashier.WithIdempotencyKey("idem_1")); err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
			if got := fake.requests()[0].Header.Get("Idempotency-Key"); got != "idem_1" {
				t.Errorf("Idempotency-Key = %q, want idem_1", got)
			}
		})
	}
}

func TestSyncStripeCustomerDetailsUnsetsEmptyValues(t *testing.T) {
	t.Parallel()
	fake, _, c := setup(t)
	fake.on("POST", "/v1/customers/cus_1", 200, customerJSON("cus_1"))
	u := newAdaWithStripeID("cus_1")
	u.Name = ""

	if _, err := c.For(u).SyncStripeCustomerDetails(context.Background()); err != nil {
		t.Fatalf("SyncStripeCustomerDetails: %v", err)
	}

	form := fake.requests()[0].Form
	for _, k := range []string{"name", "phone"} {
		if !form.Has(k) || form.Get(k) != "" {
			t.Errorf("%s = %q (present %t), want a key with an empty value", k, form.Get(k), form.Has(k))
		}
	}
	if v := form.Get("email"); v != "ada@example.com" {
		t.Errorf("email = %q, want ada@example.com", v)
	}
	for _, k := range []string{"address", "metadata", "preferred_locales"} {
		for field := range form {
			if strings.HasPrefix(field, k) {
				t.Errorf("form has %q, want %s left out", field, k)
			}
		}
	}
}

func TestSyncOrCreateCreatesWhenNoID(t *testing.T) {
	t.Parallel()
	fake, _, c := setup(t)
	fake.on("POST", "/v1/customers", 200, customerJSON("cus_123"))

	_, err := c.For(newAda()).SyncOrCreateStripeCustomer(context.Background(), cashier.Options{"description": "Hello World"})
	if err != nil {
		t.Fatalf("SyncOrCreateStripeCustomer: %v", err)
	}
	if v := fake.requests()[0].Form.Get("description"); v != "Hello World" {
		t.Errorf("description = %q, want Hello World", v)
	}
}

func TestSyncOrCreateSyncsWhenIDExists(t *testing.T) {
	t.Parallel()
	fake, _, c := setup(t)
	fake.on("POST", "/v1/customers/cus_1", 200, customerJSON("cus_1"))

	if _, err := c.For(newAdaWithStripeID("cus_1")).SyncOrCreateStripeCustomer(context.Background(), nil); err != nil {
		t.Fatalf("SyncOrCreateStripeCustomer: %v", err)
	}
	if v := fake.requests()[0].Form.Get("email"); v != "ada@example.com" {
		t.Errorf("email = %q, want ada@example.com", v)
	}
}

func TestBillingPortalURL(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		cfgURL     string
		arg        string
		opts       cashier.Options
		wantURL    string
		wantAbsent bool
	}{
		{name: "argument", arg: "https://app.example/home", wantURL: "https://app.example/home"},
		{name: "config fallback", cfgURL: "https://app.example/cfg", wantURL: "https://app.example/cfg"},
		{name: "argument beats config", cfgURL: "https://app.example/cfg", arg: "https://app.example/home", wantURL: "https://app.example/home"},
		{name: "none", wantAbsent: true},
		{name: "options win", arg: "https://app.example/home", opts: cashier.Options{"return_url": "https://app.example/x"}, wantURL: "https://app.example/x"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := newFakeStripe(t)
			c := newClientWithConfig(t, fake.url(), cashier.Config{BillingPortalReturnURL: tc.cfgURL})
			fake.on("POST", "/v1/billing_portal/sessions", 200, portalSessionJSON)

			got, err := c.For(newAdaWithStripeID("cus_1")).BillingPortalURL(context.Background(), tc.arg, tc.opts)
			if err != nil {
				t.Fatalf("BillingPortalURL: %v", err)
			}
			if got != "https://billing.stripe.com/p/session/test_1" {
				t.Errorf("url = %q, want the session URL", got)
			}
			form := fake.requests()[0].Form
			if v := form.Get("customer"); v != "cus_1" {
				t.Errorf("customer = %q, want cus_1", v)
			}
			if tc.wantAbsent {
				if form.Has("return_url") {
					t.Errorf("return_url = %q, want it left out", form.Get("return_url"))
				}
				return
			}
			if v := form.Get("return_url"); v != tc.wantURL {
				t.Errorf("return_url = %q, want %q", v, tc.wantURL)
			}
		})
	}
}

func TestRedirectToBillingPortal(t *testing.T) {
	t.Parallel()

	t.Run("redirects", func(t *testing.T) {
		t.Parallel()
		fake, _, c := setup(t)
		fake.on("POST", "/v1/billing_portal/sessions", 200, portalSessionJSON)
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/billing", nil)

		err := c.For(newAdaWithStripeID("cus_1")).RedirectToBillingPortal(w, r, "https://app.example/home", nil)
		if err != nil {
			t.Fatalf("RedirectToBillingPortal: %v", err)
		}
		if w.Code != http.StatusFound {
			t.Errorf("status = %d, want 302", w.Code)
		}
		if got := w.Header().Get("Location"); got != "https://billing.stripe.com/p/session/test_1" {
			t.Errorf("Location = %q, want the session URL", got)
		}
	})

	t.Run("writes nothing on error", func(t *testing.T) {
		t.Parallel()
		fake, _, c := setup(t)
		fake.on("POST", "/v1/billing_portal/sessions", 400, `{"error":{"type":"invalid_request_error","message":"No such customer"}}`)
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/billing", nil)

		if err := c.For(newAdaWithStripeID("cus_1")).RedirectToBillingPortal(w, r, "", nil); err == nil {
			t.Fatal("RedirectToBillingPortal: err = nil, want the Stripe error")
		}
		if w.Code != http.StatusOK || w.Body.Len() != 0 || len(w.Header()) != 0 {
			t.Errorf("recorder = code %d, body %q, headers %v; want it untouched", w.Code, w.Body, w.Header())
		}
	})
}

func TestCustomerIDIsPathEscaped(t *testing.T) {
	t.Parallel()
	tests := []struct{ name, id, path string }{
		{"slashes and dots", "cus/../x", "/v1/customers/cus%2F%2E%2E%2Fx"},
		{"query and fragment", "cus?x#y", "/v1/customers/cus%3Fx%23y"},
		{"non-ASCII and space", "cus é", "/v1/customers/cus%20%C3%A9"},
		{"unreserved bytes", "cus_1-a~B", "/v1/customers/cus_1-a~B"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake, _, c := setup(t)
			fake.on("GET", tc.path, 200, customerJSON(tc.id))

			if _, err := c.For(newAdaWithStripeID(tc.id)).AsStripeCustomer(context.Background()); err != nil {
				t.Fatalf("AsStripeCustomer: %v", err)
			}
			if got := fake.requests()[0].Path; got != tc.path {
				t.Errorf("path = %q, want %q", got, tc.path)
			}
		})
	}
}

func TestRejectsUnsafeCustomerIDs(t *testing.T) {
	t.Parallel()
	tests := []struct{ name, id string }{
		{"empty", ""},
		{"space", " "},
		{"tab and newline", "\t\n"},
		{"dot", "."},
		{"double dot", ".."},
	}
	for _, tc := range tests {
		id := tc.id
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake, _, c := setup(t)
			_, err := c.For(newAdaWithStripeID(id)).AsStripeCustomer(context.Background())
			if !errors.Is(err, cashier.ErrInvalidCustomer) {
				t.Fatalf("err = %v, want ErrInvalidCustomer", err)
			}
			if n := len(fake.requests()); n != 0 {
				t.Errorf("requests = %d, want 0", n)
			}
		})
	}
}

type euroUser struct {
	user
}

func (euroUser) PreferredCurrency() string { return "eur" }

func TestPreferredCurrency(t *testing.T) {
	t.Parallel()
	fake := newFakeStripe(t)

	if got := cashiertest.NewCashier[*user](t, fake.url(), storeWithKey1()).For(newAda()).PreferredCurrency(); got != "usd" {
		t.Errorf("default = %q, want usd", got)
	}
	if got := cashiertest.NewCashier[*euroUser](t, fake.url(), storeWithKey1()).For(&euroUser{}).PreferredCurrency(); got != "eur" {
		t.Errorf("model value = %q, want eur", got)
	}
}

func TestModelAndStripeID(t *testing.T) {
	t.Parallel()
	_, _, c := setup(t)
	u := newAda()
	cu := c.For(u)

	if cu.Model() != u {
		t.Errorf("Model() = %p, want %p", cu.Model(), u)
	}
	if cu.HasStripeID() || cu.StripeID() != "" {
		t.Errorf("StripeID() = %q, HasStripeID() = %t; want empty and false", cu.StripeID(), cu.HasStripeID())
	}
	u.StripeID = ptr("cus_1")
	if !cu.HasStripeID() || cu.StripeID() != "cus_1" {
		t.Errorf("StripeID() = %q, HasStripeID() = %t; want cus_1 and true", cu.StripeID(), cu.HasStripeID())
	}
}
