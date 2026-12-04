package cashier_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"

	cashier "github.com/rezaulhreza/cashier-stripe-go"
	"github.com/rezaulhreza/cashier-stripe-go/cashiertest"
	"github.com/stripe/stripe-go/v87"
)

const taxIDJSON = `{"id": "txi_1", "object": "tax_id", "type": "eu_vat", "value": "BE0123456789"}`

func stripeErrorJSON(typ string) string {
	return fmt.Sprintf(`{"error": {"type": %q, "message": "test error"}}`, typ)
}

// taxIDFailures lists responses that are not "the tax ID does not exist".
var taxIDFailures = []struct {
	name   string
	status int
	typ    string
}{
	{"bad request", http.StatusBadRequest, "invalid_request_error"},
	{"unauthorised", http.StatusUnauthorized, "authentication_error"},
	{"forbidden", http.StatusForbidden, "invalid_request_error"},
	{"rate limited", http.StatusTooManyRequests, "invalid_request_error"},
}

func TestTaxMethodsReturnErrorWhenBillableFieldsIsNil(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tests := []struct {
		name string
		call func(*cashier.Customer[*noFieldsUser]) error
	}{
		{"TaxIDs", func(cu *cashier.Customer[*noFieldsUser]) error {
			_, err := cu.TaxIDs(ctx, nil)
			return err
		}},
		{"FindTaxID", func(cu *cashier.Customer[*noFieldsUser]) error {
			_, err := cu.FindTaxID(ctx, "txi_1")
			return err
		}},
		{"CreateTaxID", func(cu *cashier.Customer[*noFieldsUser]) error {
			_, err := cu.CreateTaxID(ctx, "eu_vat", "BE0123456789")
			return err
		}},
		{"DeleteTaxID", func(cu *cashier.Customer[*noFieldsUser]) error {
			return cu.DeleteTaxID(ctx, "txi_1")
		}},
		{"IsTaxExempt", func(cu *cashier.Customer[*noFieldsUser]) error {
			_, err := cu.IsTaxExempt(ctx)
			return err
		}},
		{"IsNotTaxExempt", func(cu *cashier.Customer[*noFieldsUser]) error {
			_, err := cu.IsNotTaxExempt(ctx)
			return err
		}},
		{"ReverseChargeApplies", func(cu *cashier.Customer[*noFieldsUser]) error {
			_, err := cu.ReverseChargeApplies(ctx)
			return err
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := newFakeStripe(t)
			c := cashiertest.NewCashier[*noFieldsUser](t, fake.url(), storeWithKey1())

			err := tc.call(c.For(&noFieldsUser{}))
			if !errors.Is(err, cashier.ErrInvalidCustomer) {
				t.Fatalf("err = %v, want ErrInvalidCustomer", err)
			}
			if n := len(fake.requests()); n != 0 {
				t.Errorf("requests = %d, want 0", n)
			}
		})
	}
}

func TestCreateTaxIDPostsTypeAndValue(t *testing.T) {
	t.Parallel()
	fake, _, c := setup(t)
	fake.on("POST", "/v1/customers/cus_1/tax_ids", 200, taxIDJSON)

	got, err := c.For(newAdaWithStripeID("cus_1")).CreateTaxID(context.Background(), "eu_vat", "BE0123456789")
	if err != nil {
		t.Fatalf("CreateTaxID: %v", err)
	}
	if got.Value != "BE0123456789" {
		t.Errorf("Value = %q, want BE0123456789", got.Value)
	}
	reqs := fake.requests()
	if len(reqs) != 1 {
		t.Fatalf("requests = %d, want 1", len(reqs))
	}
	if v := reqs[0].Form.Get("type"); v != "eu_vat" {
		t.Errorf("type = %q, want eu_vat", v)
	}
	if v := reqs[0].Form.Get("value"); v != "BE0123456789" {
		t.Errorf("value = %q, want BE0123456789", v)
	}
}

func TestTaxIDsListsCustomerTaxIDs(t *testing.T) {
	t.Parallel()
	fake, _, c := setup(t)
	fake.on("GET", "/v1/customers/cus_1/tax_ids", 200,
		`{"object": "list", "url": "/v1/customers/cus_1/tax_ids", "has_more": false, "data": [`+taxIDJSON+`]}`)

	got, err := c.For(newAdaWithStripeID("cus_1")).TaxIDs(context.Background(), cashier.Options{"limit": 10})
	if err != nil {
		t.Fatalf("TaxIDs: %v", err)
	}
	if len(got) != 1 || got[0].ID != "txi_1" {
		t.Fatalf("tax IDs = %+v, want one with ID txi_1", got)
	}
	if v := fake.requests()[0].Form.Get("limit"); v != "10" {
		t.Errorf("limit = %q, want 10", v)
	}
}

func TestFindTaxIDReturnsTaxID(t *testing.T) {
	t.Parallel()
	fake, _, c := setup(t)
	fake.on("GET", "/v1/customers/cus_1/tax_ids/txi_1", 200, taxIDJSON)

	got, err := c.For(newAdaWithStripeID("cus_1")).FindTaxID(context.Background(), "txi_1")
	if err != nil {
		t.Fatalf("FindTaxID: %v", err)
	}
	if got == nil || got.ID != "txi_1" {
		t.Errorf("tax ID = %+v, want ID txi_1", got)
	}
}

func TestFindTaxIDReturnsNilOnInvalidRequest(t *testing.T) {
	t.Parallel()
	fake, _, c := setup(t)
	fake.on("GET", "/v1/customers/cus_1/tax_ids/txi_gone", http.StatusNotFound, stripeErrorJSON("invalid_request_error"))

	got, err := c.For(newAdaWithStripeID("cus_1")).FindTaxID(context.Background(), "txi_gone")
	if err != nil {
		t.Fatalf("FindTaxID: %v", err)
	}
	if got != nil {
		t.Errorf("tax ID = %+v, want nil", got)
	}
}

func TestFindTaxIDReturnsOtherErrors(t *testing.T) {
	t.Parallel()
	for _, tc := range taxIDFailures {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake, _, c := setup(t)
			fake.on("GET", "/v1/customers/cus_1/tax_ids/txi_1", tc.status, stripeErrorJSON(tc.typ))

			got, err := c.For(newAdaWithStripeID("cus_1")).FindTaxID(context.Background(), "txi_1")
			var se *stripe.Error
			if !errors.As(err, &se) {
				t.Fatalf("err = %v, want a *stripe.Error", err)
			}
			if se.HTTPStatusCode != tc.status {
				t.Errorf("status = %d, want %d", se.HTTPStatusCode, tc.status)
			}
			if got != nil {
				t.Errorf("tax ID = %+v, want nil", got)
			}
		})
	}
}

func TestFindTaxIDReturnsNotFoundThatIsNotInvalidRequest(t *testing.T) {
	t.Parallel()
	fake, _, c := setup(t)
	fake.on("GET", "/v1/customers/cus_1/tax_ids/txi_1", http.StatusNotFound, stripeErrorJSON("api_error"))

	got, err := c.For(newAdaWithStripeID("cus_1")).FindTaxID(context.Background(), "txi_1")
	var se *stripe.Error
	if !errors.As(err, &se) {
		t.Fatalf("err = %v, want a *stripe.Error", err)
	}
	if se.HTTPStatusCode != http.StatusNotFound {
		t.Errorf("status = %d, want %d", se.HTTPStatusCode, http.StatusNotFound)
	}
	if got != nil {
		t.Errorf("tax ID = %+v, want nil", got)
	}
}

func TestDeleteTaxIDDeletes(t *testing.T) {
	t.Parallel()
	fake, _, c := setup(t)
	fake.on("DELETE", "/v1/customers/cus_1/tax_ids/txi_1", 200, `{"id": "txi_1", "object": "tax_id", "deleted": true}`)

	if err := c.For(newAdaWithStripeID("cus_1")).DeleteTaxID(context.Background(), "txi_1"); err != nil {
		t.Fatalf("DeleteTaxID: %v", err)
	}
	if n := len(fake.requests()); n != 1 {
		t.Errorf("requests = %d, want 1", n)
	}
}

func TestDeleteTaxIDIgnoresInvalidRequest(t *testing.T) {
	t.Parallel()
	fake, _, c := setup(t)
	fake.on("DELETE", "/v1/customers/cus_1/tax_ids/txi_gone", http.StatusNotFound, stripeErrorJSON("invalid_request_error"))

	if err := c.For(newAdaWithStripeID("cus_1")).DeleteTaxID(context.Background(), "txi_gone"); err != nil {
		t.Fatalf("DeleteTaxID: %v", err)
	}
}

func TestDeleteTaxIDReturnsNotFoundThatIsNotInvalidRequest(t *testing.T) {
	t.Parallel()
	fake, _, c := setup(t)
	fake.on("DELETE", "/v1/customers/cus_1/tax_ids/txi_1", http.StatusNotFound, stripeErrorJSON("api_error"))

	err := c.For(newAdaWithStripeID("cus_1")).DeleteTaxID(context.Background(), "txi_1")
	var se *stripe.Error
	if !errors.As(err, &se) {
		t.Fatalf("err = %v, want a *stripe.Error", err)
	}
	if se.HTTPStatusCode != http.StatusNotFound {
		t.Errorf("status = %d, want %d", se.HTTPStatusCode, http.StatusNotFound)
	}
}

func TestDeleteTaxIDReturnsOtherErrors(t *testing.T) {
	t.Parallel()
	for _, tc := range taxIDFailures {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake, _, c := setup(t)
			fake.on("DELETE", "/v1/customers/cus_1/tax_ids/txi_1", tc.status, stripeErrorJSON(tc.typ))

			err := c.For(newAdaWithStripeID("cus_1")).DeleteTaxID(context.Background(), "txi_1")
			var se *stripe.Error
			if !errors.As(err, &se) {
				t.Fatalf("err = %v, want a *stripe.Error", err)
			}
			if se.HTTPStatusCode != tc.status {
				t.Errorf("status = %d, want %d", se.HTTPStatusCode, tc.status)
			}
		})
	}
}

func TestRejectsUnsafeTaxIDs(t *testing.T) {
	t.Parallel()
	calls := []struct {
		name string
		call func(*cashier.Customer[*user], string) error
	}{
		{"FindTaxID", func(cu *cashier.Customer[*user], id string) error {
			_, err := cu.FindTaxID(context.Background(), id)
			return err
		}},
		{"DeleteTaxID", func(cu *cashier.Customer[*user], id string) error {
			return cu.DeleteTaxID(context.Background(), id)
		}},
	}
	for _, tc := range calls {
		for _, id := range []string{"", " ", ".", ".."} {
			t.Run(fmt.Sprintf("%s %q", tc.name, id), func(t *testing.T) {
				t.Parallel()
				fake, _, c := setup(t)
				err := tc.call(c.For(newAdaWithStripeID("cus_1")), id)
				if !errors.Is(err, cashier.ErrInvalidTaxID) {
					t.Fatalf("err = %v, want ErrInvalidTaxID", err)
				}
				if n := len(fake.requests()); n != 0 {
					t.Errorf("requests = %d, want 0", n)
				}
			})
		}
	}
}

func TestTaxIDIsPathEscaped(t *testing.T) {
	t.Parallel()
	fake, _, c := setup(t)
	fake.on("GET", "/v1/customers/cus_1/tax_ids/txi%2Fx", 200, taxIDJSON)

	if _, err := c.For(newAdaWithStripeID("cus_1")).FindTaxID(context.Background(), "txi/x"); err != nil {
		t.Fatalf("FindTaxID: %v", err)
	}
	reqs := fake.requests()
	if len(reqs) != 1 || reqs[0].Path != "/v1/customers/cus_1/tax_ids/txi%2Fx" {
		t.Errorf("requests = %+v, want one for /v1/customers/cus_1/tax_ids/txi%%2Fx", reqs)
	}
}

func TestTaxExemptionFollowsCustomer(t *testing.T) {
	t.Parallel()
	tests := []struct {
		status                     string
		exempt, notExempt, reverse bool
	}{
		{"none", false, true, false},
		{"exempt", true, false, false},
		{"reverse", false, false, true},
	}
	for _, tc := range tests {
		t.Run(tc.status, func(t *testing.T) {
			t.Parallel()
			fake, _, c := setup(t)
			fake.on("GET", "/v1/customers/cus_1", 200, fmt.Sprintf(`{"id": "cus_1", "object": "customer", "tax_exempt": %q}`, tc.status))
			cu := c.For(newAdaWithStripeID("cus_1"))
			ctx := context.Background()

			for _, check := range []struct {
				name string
				got  func() (bool, error)
				want bool
			}{
				{"IsTaxExempt", func() (bool, error) { return cu.IsTaxExempt(ctx) }, tc.exempt},
				{"IsNotTaxExempt", func() (bool, error) { return cu.IsNotTaxExempt(ctx) }, tc.notExempt},
				{"ReverseChargeApplies", func() (bool, error) { return cu.ReverseChargeApplies(ctx) }, tc.reverse},
			} {
				got, err := check.got()
				if err != nil {
					t.Fatalf("%s: %v", check.name, err)
				}
				if got != check.want {
					t.Errorf("%s = %t, want %t", check.name, got, check.want)
				}
			}
		})
	}
}

func TestTaxMethodsRequireStripeID(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tests := []struct {
		name string
		call func(*cashier.Customer[*user]) error
	}{
		{"TaxIDs", func(cu *cashier.Customer[*user]) error { _, err := cu.TaxIDs(ctx, nil); return err }},
		{"FindTaxID", func(cu *cashier.Customer[*user]) error { _, err := cu.FindTaxID(ctx, "txi_1"); return err }},
		{"CreateTaxID", func(cu *cashier.Customer[*user]) error {
			_, err := cu.CreateTaxID(ctx, "eu_vat", "BE0123456789")
			return err
		}},
		{"DeleteTaxID", func(cu *cashier.Customer[*user]) error { return cu.DeleteTaxID(ctx, "txi_1") }},
		{"IsTaxExempt", func(cu *cashier.Customer[*user]) error { _, err := cu.IsTaxExempt(ctx); return err }},
		{"IsNotTaxExempt", func(cu *cashier.Customer[*user]) error { _, err := cu.IsNotTaxExempt(ctx); return err }},
		{"ReverseChargeApplies", func(cu *cashier.Customer[*user]) error { _, err := cu.ReverseChargeApplies(ctx); return err }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake, _, c := setup(t)
			err := tc.call(c.For(newAda()))
			if !errors.Is(err, cashier.ErrInvalidCustomer) {
				t.Fatalf("err = %v, want ErrInvalidCustomer", err)
			}
			if n := len(fake.requests()); n != 0 {
				t.Errorf("requests = %d, want 0", n)
			}
		})
	}
}

func TestTaxEstimateGoesToInvoicePreviews(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	c, fake, u := payingCustomer(t, "pm_card_visa")
	fake.AddPrice("price_basic", "prod_app", 1000)
	if _, err := c.For(u).NewSubscription("default", "price_basic").Create(ctx, "", nil, nil); err != nil {
		t.Fatal(err)
	}
	inv, err := c.For(u).WithTaxIPAddress("203.0.113.7").WithTaxAddress("GB", "NW1 6XE", "").UpcomingInvoice(ctx, nil)
	if err != nil || inv == nil {
		t.Fatalf("UpcomingInvoice = %v, %v", inv, err)
	}
	reqs := fake.Requests()
	form := reqs[len(reqs)-1].Params
	if form.Get("customer_details[tax][ip_address]") != "203.0.113.7" || form.Get("customer_details[address][country]") != "GB" ||
		form.Get("customer_details[address][postal_code]") != "NW1 6XE" || form.Has("customer_details[address][state]") {
		t.Fatalf("preview request = %v", form)
	}

	if _, err := c.For(u).UpcomingInvoice(ctx, nil); err != nil {
		t.Fatal(err)
	}
	reqs = fake.Requests()
	if form := reqs[len(reqs)-1].Params; form.Has("customer_details[tax][ip_address]") {
		t.Fatalf("a new handle kept the estimate: %v", form)
	}
}
