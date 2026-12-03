package cashier

import "errors"

// Every error that the package itself creates wraps one of these sentinels,
// so callers can branch with [errors.Is]. Errors from Stripe (*stripe.Error)
// and from your [Store] pass through, wrapped with context where the package
// adds any.
var (
	// ErrMissingConfig reports a required setting that is absent or not valid.
	ErrMissingConfig = errors.New("cashier: missing config")

	// ErrInvalidCustomer reports a model that has no Stripe customer ID, or an
	// ID that cannot be used in a request path. The call makes no request.
	// Errors that Stripe returns, including a 404 for an unknown customer, are
	// a *stripe.Error and do not wrap this error.
	ErrInvalidCustomer = errors.New("cashier: invalid customer")

	// ErrInvalidTaxID reports a tax ID that is empty, only white space, "." or
	// "..", which cannot name one tax ID in a request path. The call makes no
	// request.
	ErrInvalidTaxID = errors.New("cashier: invalid tax ID")

	// ErrCustomerAlreadyCreated reports an attempt to create a Stripe customer
	// for a billable that already has one.
	ErrCustomerAlreadyCreated = errors.New("cashier: customer already created")

	// ErrInvalidOptions reports options whose values cannot be encoded for a
	// request, or an option of the wrong type, such as an expand value that is
	// not a list of strings. The call makes no request.
	ErrInvalidOptions = errors.New("cashier: invalid options")

	// ErrBillableNotFound reports a billable that the store cannot find.
	ErrBillableNotFound = errors.New("cashier: billable not found")
)
