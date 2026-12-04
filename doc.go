// Package cashier adds Stripe billing to a Go application: customers,
// payment methods, charges, subscriptions, usage billing, invoices, coupons,
// taxes, the customer balance, Stripe Checkout, the billing portal and
// webhooks.
//
// It works in any framework. The package imports only the standard library
// and stripe-go, and its HTTP parts are plain [net/http.Handler] values.
//
// It keeps your existing billing tables: four columns on the table of the
// model that pays (stripe_id, pm_type, pm_last_four, trial_ends_at) and the
// subscriptions and subscription_items tables. A [Store] reads and writes
// them; the pgxstore package is the store for Postgres.
//
// # Set-up
//
//  1. Embed [Billable] in the model that pays, for example a user or a team.
//  2. Add a BillableKey method to that model so the library can find its row.
//     Optional methods such as StripeName and StripeEmail, listed at
//     [StripeNamer], supply the customer's details.
//  3. Choose a [Store], such as pgxstore.New.
//  4. Build a [Cashier] once at start-up with [New], passing a [Config] from
//     [ConfigFromEnv] or [ConfigFromLookup], and the store.
//
// Then call the methods on a [Customer], the handle for one model:
//
//	customer, err := billing.For(&user).CreateOrGetStripeCustomer(ctx, nil)
//	sub, err := billing.For(&user).NewSubscription("default", "price_monthly").
//		TrialDays(14).
//		Create(ctx, paymentMethodID, nil, nil)
//	ok, err := billing.For(&user).Subscribed(ctx, "default")
//
// # Main types
//
//   - [Customer]: the Stripe customer, payment methods, charges, invoices,
//     discounts, tax IDs, the balance, meter events and Checkout.
//   - [SubscriptionBuilder] and [Subscription]: trials, quantities, swaps,
//     several prices, metered prices, cancel and resume.
//   - [Payment]: a payment intent, with [IncompletePaymentError] when it needs
//     the customer.
//   - [Invoice] and [InvoiceLineItem]: totals, taxes, discounts and payments.
//     The invoicepdf package renders an invoice as a PDF.
//   - [Checkout] and [CheckoutBuilder]: Stripe Checkout sessions.
//   - [Coupon], [Discount] and [PromotionCode].
//
// Methods that take [Options] send those values to Stripe on top of the
// defaults, and your values win.
//
// # HTTP
//
// [Cashier.WebhookHandler] checks the signature of Stripe webhooks and keeps
// your database in step; mount it on a POST route, or call
// [Cashier.HandleWebhook] with the raw body. Config.Dispatch receives the
// webhook events, and [Cashier.OnWebhook] adds handlers for more event types.
// [CreateWebhookEndpoint] and the stripe-webhook command create the endpoint
// at Stripe.
//
// [Cashier.PaymentHandler] serves the page where a customer completes a
// payment that needs them, for example for 3D Secure; the link comes from
// [Payment.ConfirmationURL].
//
// # Errors
//
// Errors that the package creates wrap a sentinel such as [ErrInvalidCustomer]
// or [ErrIncompletePayment], for [errors.Is]. Errors from Stripe are a
// *stripe.Error.
//
// # Testing
//
// The cashiertest package has a fake Stripe and a memory store, so tests of
// your app need neither the network nor a database.
//
// A [Config] holds the Stripe secret and the webhook secret. Its String,
// GoString and LogValue methods print both as "[redacted]", so a configuration
// that is logged or printed does not leak them.
package cashier
