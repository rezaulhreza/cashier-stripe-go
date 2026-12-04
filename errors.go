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

	// ErrSubscriptionNotFound reports a subscription that the store cannot
	// find.
	ErrSubscriptionNotFound = errors.New("cashier: subscription not found")

	// ErrSubscriptionItemNotFound reports a subscription item that the store
	// cannot find, or a price that the subscription does not have.
	ErrSubscriptionItemNotFound = errors.New("cashier: subscription item not found")

	// ErrInvalidSubscription reports a subscription ID or item ID that is
	// empty, only white space, "." or "..", which cannot name one object in a
	// request path. The call makes no request.
	ErrInvalidSubscription = errors.New("cashier: invalid subscription")

	// ErrDetached reports a call to Stripe on a [Subscription], a
	// [SubscriptionItem] or a [Payment] that the library did not return, such
	// as one built by hand. Load it through the library first, for example
	// with [Customer.Subscription].
	ErrDetached = errors.New("cashier: value has no client")

	// ErrSubscriptionUpdate reports a change that a subscription cannot take:
	// its first payment is incomplete, the price is already on it, or the
	// price is the last one.
	ErrSubscriptionUpdate = errors.New("cashier: subscription cannot be updated")

	// ErrInvalidArgument reports an argument that the call cannot use, such
	// as no price, a missing price on a subscription with several prices, or
	// a trial end in the past. The call makes no request.
	ErrInvalidArgument = errors.New("cashier: invalid argument")

	// ErrNotOnGracePeriod reports an attempt to resume a subscription that is
	// not cancelled with time left before it ends.
	ErrNotOnGracePeriod = errors.New("cashier: subscription is not on its grace period")

	// ErrInvalidSignature reports a webhook whose Stripe-Signature header is
	// missing, malformed, signed with another secret, or older than
	// Config.WebhookTolerance. The webhook changes nothing.
	ErrInvalidSignature = errors.New("cashier: invalid webhook signature")

	// ErrInvalidWebhookPayload reports a correctly signed webhook body that
	// is not a Stripe event: not JSON, or without a type. The webhook
	// changes nothing.
	ErrInvalidWebhookPayload = errors.New("cashier: invalid webhook payload")

	// ErrInvalidPaymentMethod reports a payment method that is attached to
	// another customer, or to none, where the call needs one of the
	// customer's own.
	ErrInvalidPaymentMethod = errors.New("cashier: invalid payment method")

	// ErrInvalidInvoice reports an invoice that belongs to another customer,
	// or a change to a preview invoice, which Stripe has not stored.
	ErrInvalidInvoice = errors.New("cashier: invalid invoice")

	// ErrInvalidBalanceTransaction reports a customer balance transaction
	// that belongs to another customer.
	ErrInvalidBalanceTransaction = errors.New("cashier: invalid balance transaction")

	// ErrIncompletePayment reports a payment that needs more from the
	// customer: a new payment method, an extra step such as 3D Secure, or a
	// confirmation. The error is an [*IncompletePaymentError], which holds
	// the [Payment].
	ErrIncompletePayment = errors.New("cashier: incomplete payment")

	// ErrPaymentNotFound reports a payment intent that Stripe does not have,
	// or an ID that cannot name one in a request path.
	ErrPaymentNotFound = errors.New("cashier: payment not found")

	// ErrInvalidRedirect reports a redirect URL that could send the customer
	// to another site: a host other than the request's host or an allowed
	// one, or a scheme other than http or https.
	ErrInvalidRedirect = errors.New("cashier: invalid redirect URL")
)
