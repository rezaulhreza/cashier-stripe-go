package cashier

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/stripe/stripe-go/v87"
)

// TaxIDs returns one page of the customer's tax IDs. Stripe's default page size
// applies; pass "limit" or "starting_after" in opts to get more. It returns an
// error that wraps [ErrInvalidCustomer] when the model has no Stripe ID.
func (cu *Customer[M]) TaxIDs(ctx context.Context, opts Options) ([]*stripe.TaxID, error) {
	path, err := cu.taxIDsPath()
	if err != nil {
		return nil, err
	}
	var list stripe.TaxIDList
	if err := cu.c.call(ctx, http.MethodGet, path, opts, &list); err != nil {
		return nil, err
	}
	return list.Data, nil
}

// FindTaxID returns the customer's tax ID with the given ID. It returns nil
// and no error only when Stripe answers 404 with an invalid_request_error;
// every other Stripe error is returned. Stripe answers the same way for an
// unknown customer, so that case also reads as not found. It returns an error
// that wraps [ErrInvalidTaxID], without a request, when id is not usable in a
// request path.
func (cu *Customer[M]) FindTaxID(ctx context.Context, id string) (*stripe.TaxID, error) {
	path, err := cu.taxIDPath(id)
	if err != nil {
		return nil, err
	}
	var got stripe.TaxID
	if err := cu.c.call(ctx, http.MethodGet, path, nil, &got); err != nil {
		if isMissing(err) {
			return nil, nil
		}
		return nil, err
	}
	return &got, nil
}

// CreateTaxID adds a tax ID to the customer. typ is a Stripe tax ID type, for
// example "eu_vat", and value is the number.
func (cu *Customer[M]) CreateTaxID(ctx context.Context, typ, value string) (*stripe.TaxID, error) {
	path, err := cu.taxIDsPath()
	if err != nil {
		return nil, err
	}
	var created stripe.TaxID
	if err := cu.c.call(ctx, http.MethodPost, path, Options{"type": typ, "value": value}, &created); err != nil {
		return nil, err
	}
	return &created, nil
}

// DeleteTaxID removes a tax ID from the customer. It returns nil when Stripe
// answers 404 with an invalid_request_error, because the tax ID is then
// already gone; every other Stripe error is returned. Stripe answers the same
// way for an unknown customer, so that case also returns nil. It returns an
// error that wraps [ErrInvalidTaxID], without a request, when id is not usable
// in a request path.
func (cu *Customer[M]) DeleteTaxID(ctx context.Context, id string) error {
	path, err := cu.taxIDPath(id)
	if err != nil {
		return err
	}
	var deleted stripe.TaxID
	if err := cu.c.call(ctx, http.MethodDelete, path, nil, &deleted); err != nil && !isMissing(err) {
		return err
	}
	return nil
}

// IsTaxExempt reports whether the customer's Stripe tax status is "exempt".
// It fetches the customer.
func (cu *Customer[M]) IsTaxExempt(ctx context.Context) (bool, error) {
	return cu.hasTaxExempt(ctx, stripe.CustomerTaxExemptExempt)
}

// IsNotTaxExempt reports whether the customer's Stripe tax status is "none".
// It fetches the customer.
func (cu *Customer[M]) IsNotTaxExempt(ctx context.Context) (bool, error) {
	return cu.hasTaxExempt(ctx, stripe.CustomerTaxExemptNone)
}

// ReverseChargeApplies reports whether the customer's Stripe tax status is
// "reverse", where the customer accounts for the tax. It fetches the customer.
func (cu *Customer[M]) ReverseChargeApplies(ctx context.Context) (bool, error) {
	return cu.hasTaxExempt(ctx, stripe.CustomerTaxExemptReverse)
}

func (cu *Customer[M]) hasTaxExempt(ctx context.Context, want stripe.CustomerTaxExempt) (bool, error) {
	got, err := cu.AsStripeCustomer(ctx)
	if err != nil {
		return false, err
	}
	return got.TaxExempt == want, nil
}

func (cu *Customer[M]) taxIDsPath() (string, error) {
	path, err := cu.customerPath()
	if err != nil {
		return "", err
	}
	return path + "/tax_ids", nil
}

func (cu *Customer[M]) taxIDPath(id string) (string, error) {
	path, err := cu.taxIDsPath()
	if err != nil {
		return "", err
	}
	segment, ok := pathSegment(id)
	if !ok {
		return "", fmt.Errorf("%w: %q is not usable in a request path", ErrInvalidTaxID, id)
	}
	return path + "/" + segment, nil
}

// isMissing reports whether err is Stripe's answer for an object that does not
// exist: 404 with an invalid_request_error.
func isMissing(err error) bool {
	var se *stripe.Error
	return errors.As(err, &se) && se.HTTPStatusCode == http.StatusNotFound && se.Type == stripe.ErrorTypeInvalidRequest
}
