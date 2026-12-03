package cashier

import "github.com/stripe/stripe-go/v87"

// WebhookReceived is dispatched to Config.Dispatch for every webhook that
// passes the signature check, before any handler runs.
type WebhookReceived struct {
	Event *stripe.Event
}

// WebhookHandled is dispatched to Config.Dispatch after the handlers for a
// webhook ran without an error. It is not dispatched for an event type that
// has no handler.
type WebhookHandled struct {
	Event *stripe.Event
}

// PaymentActionRequired is dispatched to Config.Dispatch when a renewal or
// other off-session payment needs the customer, for example to complete
// 3D Secure. Send the customer to a page where they confirm the payment,
// usually by email. It is not dispatched for invoices of an on-session
// checkout, where the customer is already on the payment page.
type PaymentActionRequired struct {
	// Billable is the store's record of the customer; load your model by
	// its Key.
	Billable *BillableRecord
	// Payment is the payment that needs the customer.
	Payment *Payment
	// Event is the invoice.payment_action_required event.
	Event *stripe.Event
}
