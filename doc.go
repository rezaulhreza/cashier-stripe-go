// Package cashier adds Stripe billing to a Go application. It creates and
// updates Stripe customers for the models in your own database, runs their
// subscriptions with trials, quantities, swaps and cancellations, and
// handles Stripe webhooks. It also covers payment methods, one-off charges,
// invoices, coupons, the customer balance, usage billing with meters, Stripe
// Checkout, the billing portal and tax IDs. It does not depend on a web
// framework, an ORM or a database driver.
//
// To set it up:
//
//  1. Embed [Billable] in the model that pays, for example a user or a team.
//  2. Add a BillableKey method to that model so the library can find its row.
//  3. Choose a [Store], which reads and writes the billing columns of your
//     models. For Postgres, use pgxstore.New from the pgxstore package.
//  4. Build a client once at start-up with [New], passing a [Config] from
//     [ConfigFromEnv] or [ConfigFromLookup], and the [Store].
//
// Then call the methods on a handle for one model:
//
//	customer, err := billing.For(&user).CreateOrGetStripeCustomer(ctx, nil)
//	sub, err := billing.For(&user).NewSubscription("default", "price_monthly").
//		TrialDays(14).
//		Create(ctx, paymentMethodID, nil, nil)
//	ok, err := billing.For(&user).Subscribed(ctx, "default")
//
// To keep your database in step with changes made at Stripe, mount
// [Cashier.WebhookHandler] on a POST route, or call [Cashier.HandleWebhook]
// with the raw body and the Stripe-Signature header. Config.Dispatch
// receives the webhook events, and [Cashier.OnWebhook] adds handlers for
// more event types. [CreateWebhookEndpoint] and the stripe-webhook command
// create the endpoint at Stripe.
//
// When a payment needs the customer, for example for 3D Secure, send them to
// the payment page that [Cashier.PaymentHandler] serves; the address comes
// from [Payment.ConfirmationURL].
//
// A [Config] holds the Stripe secret and the webhook secret. Its String,
// GoString and LogValue methods print both as "[redacted]", so a configuration
// that is logged or printed does not leak them.
package cashier
