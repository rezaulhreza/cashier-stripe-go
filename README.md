# cashier-stripe-go

Stripe billing for Go applications. It keeps the Stripe customer of each paying model (a user, a team, an organisation) in step with your own database. It works with any web framework and does not need an ORM.

Package: https://pkg.go.dev/github.com/rezaulhreza/cashier-stripe-go

## Status

Early development, `v0`. The API can change before `v1.0`.

Works now:

- Create, update, sync and fetch the Stripe customer of a model.
- Subscriptions: trials, quantities, several prices, swaps, cancel and resume.
- Payment methods, one-off charges, payments and refunds.
- Invoices: one-off items, previews, lines, taxes and payments.
- Coupons, promotion codes and discounts.
- The customer balance.
- Usage billing with Stripe billing meters.
- Stripe Checkout for one-off payments and subscriptions.
- A payment page where customers complete 3D Secure and other extra steps.
- Webhooks: signature check, local state kept in step with Stripe, events for your own code.
- Billing portal links and redirects.
- Tax IDs and tax exemption checks.
- A Postgres store on pgx, with migrations for new databases.
- An in-process fake Stripe, so your tests never call Stripe.

Not yet: invoice PDFs.

## Install

Requires Go 1.25 or later.

```bash
go get github.com/rezaulhreza/cashier-stripe-go@v0.2.0
```

## Quick start

Embed `cashier.Billable` in the model that pays and tell the library how to find its row:

```go
type User struct {
	ID    int64
	Name  string
	Email string
	cashier.Billable // stripe_id, pm_type, pm_last_four, trial_ends_at
}

func (u *User) BillableKey() any    { return u.ID }
func (u *User) StripeName() string  { return u.Name }
func (u *User) StripeEmail() string { return u.Email }
```

Build the client once at start-up:

```go
pool, err := pgxpool.New(ctx, os.Getenv("DATABASE_URL"))
// handle err
store, err := pgxstore.New(pool, pgxstore.Config{}) // table "users", key "id"
// handle err
cfg, err := cashier.ConfigFromEnv() // reads STRIPE_SECRET
// handle err
billing, err := cashier.New[*User](cfg, store)
// handle err
```

Then work with one model at a time:

```go
customer, err := billing.For(&user).CreateOrGetStripeCustomer(ctx, nil)
url, err := billing.For(&user).BillingPortalURL(ctx, "https://example.com/account", nil)
```

Methods that take `cashier.Options` send those values to Stripe on top of the defaults, and your values win. A `nil` value clears the field in Stripe.

## Subscriptions

Start a subscription with a builder. The payment method ID comes from Stripe.js in the browser:

```go
sub, err := billing.For(&user).NewSubscription("default", "price_monthly").
	TrialDays(14).
	Create(ctx, paymentMethodID, nil, nil)
```

Then check access where you need it:

```go
ok, err := billing.For(&user).Subscribed(ctx, "default")
ok, err = billing.For(&user).Subscribed(ctx, "default", "price_monthly") // on this price
ok, err = billing.For(&user).OnTrial(ctx, "default")
```

Load a subscription to change it. Each change goes to Stripe first and is then saved in your database:

```go
sub, err := billing.For(&user).Subscription(ctx, "default")
err = sub.Swap(ctx, []string{"price_yearly"}, nil)
err = sub.IncrementQuantity(ctx, 1)
err = sub.NoProrate().Swap(ctx, []string{"price_basic"}, nil)
err = sub.Cancel(ctx, nil) // ends at the end of the period
err = sub.Resume(ctx)      // while on the grace period
err = sub.CancelNow(ctx, nil)
```

A subscription can hold several prices. Use the `For` methods to change one of them:

```go
sub, err := billing.For(&user).NewSubscription("default", "price_seats").
	MeteredPrice("price_api_calls").
	Create(ctx, paymentMethodID, nil, nil)
err = sub.UpdateQuantityFor(ctx, "price_seats", 10)
err = sub.AddPrice(ctx, "price_support", 1, nil)
err = sub.RemovePrice(ctx, "price_support")
```

A trial that needs no subscription, for example from sign-up, lives on the user row:

```go
end := time.Now().AddDate(0, 0, 14)
err := billing.For(&user).SetGenericTrial(ctx, &end)
```

### Payments that need the customer

When a payment needs the customer, for example for 3D Secure or after a declined card, the call saves the new state and returns a `*cashier.IncompletePaymentError`. Send the customer to confirm the payment:

```go
sub, err := builder.Create(ctx, paymentMethodID, nil, nil)
var incomplete *cashier.IncompletePaymentError
if errors.As(err, &incomplete) {
	link, _ := incomplete.Payment.ConfirmationURL("/billing")
	http.Redirect(w, r, link, http.StatusSeeOther) // the payment page, below
}
```

By default an incomplete or past-due subscription does not count as active. Set `Config.KeepIncompleteSubscriptionsActive` or `Config.KeepPastDueSubscriptionsActive` to change that.

### Finding subscriptions

`billing.Subscriptions` selects subscriptions across all users by state:

```go
subs, err := billing.Subscriptions(ctx, cashier.SubscriptionQuery{
	Scopes: []cashier.SubscriptionScope{cashier.ScopeOnGracePeriod},
})
```

## Payment methods

Save a card for later with a setup intent, then make it the default:

```go
intent, err := billing.For(&user).CreateSetupIntent(ctx, nil) // pass intent.ClientSecret to Stripe.js
pm, err := billing.For(&user).UpdateDefaultPaymentMethod(ctx, paymentMethodID)
methods, err := billing.For(&user).PaymentMethods(ctx, "card", nil)
err = billing.For(&user).DeletePaymentMethod(ctx, paymentMethodID)
```

## Charges

```go
payment, err := billing.For(&user).Charge(ctx, 1500, paymentMethodID, nil) // $15.00, confirmed at once
payment, err = billing.For(&user).Pay(ctx, 1500, nil)                      // the customer pays in the browser
refund, err := billing.For(&user).Refund(ctx, payment.PaymentIntent.ID, nil)
```

A charge that needs 3D Secure returns the payment with a `*cashier.IncompletePaymentError`, as subscriptions do.

## Payment page

The library serves a page where the customer completes a payment that needs them, for example for 3D Secure. The page uses Stripe.js and the Payment Element, shows the amount and the result, and links back to the app. Set the publishable key and mount the handler on a GET route with the payment ID in the path:

```go
cfg.Key = os.Getenv("STRIPE_KEY") // ConfigFromEnv reads it too
cfg.PaymentPageURL = "https://example.com/stripe/payment"
```

`net/http`:

```go
mux.Handle("GET /stripe/payment/{id}", billing.PaymentHandler())
```

Chi (v5.0.12 or later, which sets the path value):

```go
r.Method(http.MethodGet, "/stripe/payment/{id}", billing.PaymentHandler())
```

Laravel Go, in a route function:

```go
route.Handle("GET /stripe/payment/{id}", billing.PaymentHandler())
```

The handler also reads the ID from the `payment_intent` query parameter, for routers that do not set path values. `Payment.ConfirmationURL(redirect)` builds the link from `Config.PaymentPageURL`, for an email or a redirect. To come back to the page after a bank's own page, use the same link as `return_url` when you charge.

The `redirect` parameter says where "Go back" leads; the page adds `success=true` or `success=false`, and `message` after a failure. A redirect to another host is refused with 403, so the page cannot send customers to another site. To allow more hosts, list them in `Config.PaymentRedirectHosts`.

Anyone with the link can complete the payment. To limit the page to the signed-in customer, put your own check in front of the handler. To use your own design, set `Config.PaymentTemplate` to an `html/template` that renders a `*cashier.PaymentPage`, or call `billing.PaymentPage(r, id)` in your own handler.

## Invoices

Add one-off items and invoice them at once, or list the customer's invoices:

```go
invoice, err := billing.For(&user).InvoiceFor(ctx, "Set-up fee", 4900, nil, nil)
invoices, err := billing.For(&user).Invoices(ctx, nil)
next, err := billing.For(&user).UpcomingInvoice(ctx, nil)
fmt.Println(invoice.Date().Format("2 Jan 2006"), invoice.Total(), invoice.Tax())
```

`FindInvoice` returns `cashier.ErrInvalidInvoice` for an invoice of another customer, so an invoice page can answer 403. `Invoice.ExpandDetails` loads what an invoice document shows; a PDF renderer comes later.

## Coupons and discounts

```go
err := billing.For(&user).ApplyCoupon(ctx, "coupon_spring")          // the primary subscription
err = billing.For(&user).ApplyPromotionCode(ctx, promoID, "premium") // one subscription type
code, err := billing.For(&user).FindActivePromotionCode(ctx, "SPRING", nil)
discount, err := sub.Discount(ctx)
```

## Customer balance

```go
tx, err := billing.For(&user).CreditBalance(ctx, 500, "Goodwill credit", nil)
balance, err := billing.For(&user).Balance(ctx) // "-$5.00"
```

Stripe takes the credit off the next invoices.

## Usage billing

Metered prices bill the usage that a Stripe billing meter counts. Report usage on the subscription:

```go
event, err := sub.ReportUsageFor(ctx, "price_api_calls", 15, time.Time{})
usage, err := sub.UsageRecordsFor(ctx, "price_api_calls", nil)
```

## Checkout

Stripe Checkout hosts the payment page. Create a session and redirect with 303:

```go
checkout, err := billing.For(&user).Checkout(ctx, []cashier.Options{{"price": "price_tshirt", "quantity": 2}},
	cashier.Options{"success_url": "https://example.com/done", "cancel_url": "https://example.com/cart"}, nil)
if err != nil {
	return err
}
return checkout.Redirect(w, r)
```

`NewSubscription(...).Checkout(ctx, sessionOpts, nil)` starts a subscription the same way, `CheckoutCharge` sells a one-off amount, and `billing.GuestCheckout()` serves visitors without an account. With `ui_mode` set to `embedded`, pass `checkout.Session.ClientSecret` to Stripe.js instead.

## Webhooks

Stripe tells your app about changes that happen outside it: a renewal that fails, a subscription changed in the dashboard, a card the bank replaced. The webhook handler keeps your database in step.

Set the endpoint's signing secret, then mount the handler on a POST route. Put nothing in front of it that reads the body or checks CSRF, because the signature covers the raw body.

```go
cfg.WebhookSecret = os.Getenv("STRIPE_WEBHOOK_SECRET") // ConfigFromEnv reads it too
```

`net/http`:

```go
mux := http.NewServeMux()
mux.Handle("POST /stripe/webhook", billing.WebhookHandler())
```

Chi:

```go
r := chi.NewRouter()
r.Method(http.MethodPost, "/stripe/webhook", billing.WebhookHandler())
```

Laravel Go, in a route function passed as `Bare` in `laravel.Routes`, so the route has no session or CSRF check:

```go
func Webhooks(route *routing.Router, cfg *config.Config) {
	route.Handle("POST /stripe/webhook", billing.WebhookHandler())
}
```

Other frameworks can call the plain function with the raw body and the header:

```go
err := billing.HandleWebhook(ctx, body, r.Header.Get("Stripe-Signature"))
```

Create the endpoint at Stripe with the `stripe-webhook` tool. It reads the secret key from `STRIPE_SECRET`, asks Stripe for the events that the library handles (`cashier.WebhookEvents()`), on the API version that the library uses, and prints the signing secret:

```bash
go install github.com/rezaulhreza/cashier-stripe-go/cmd/stripe-webhook@latest
STRIPE_SECRET=sk_test_... stripe-webhook -url https://example.com/stripe/webhook
```

Add `-disabled` to create it turned off, and `-description` to label it. From Go, call `cashier.CreateWebhookEndpoint`.

The handler answers 200 for every event it accepts, including types it does not handle, and 403 when the signature check fails. Timestamps older than five minutes are rejected; set `Config.WebhookTolerance` to change that. On any other error it answers 500, so Stripe sends the event again. Set `Config.Logger` to see those errors.

During development, the Stripe CLI forwards events to your machine and prints the signing secret:

```bash
stripe listen --forward-to localhost:8080/stripe/webhook
```

### Your own code

`Config.Dispatch` receives `cashier.WebhookReceived` for every checked event and `cashier.WebhookHandled` after the handlers ran. When a renewal needs the customer, for example for 3D Secure, it receives `cashier.PaymentActionRequired`. Send your own email from there:

```go
cfg.Dispatch = func(ctx context.Context, event any) error {
	switch e := event.(type) {
	case cashier.PaymentActionRequired:
		return mailer.SendConfirmPayment(ctx, e.Billable.Key, e.Payment)
	}
	return nil
}
```

An error from `Dispatch` fails the webhook, so Stripe sends it again.

To handle more event types, add a handler. For a type the library handles, yours runs after it:

```go
billing.OnWebhook("invoice.paid", func(ctx context.Context, event *stripe.Event) error {
	var invoice stripe.Invoice
	if err := json.Unmarshal(event.Data.Raw, &invoice); err != nil {
		return err
	}
	return receipts.Record(ctx, &invoice)
})
```

## Database

The store reads and writes four columns on your users table: `stripe_id`, `pm_type`, `pm_last_four` and `trial_ends_at`. Table and column names are configurable in `pgxstore.Config`.

For a new database, `pgxstore.Migrations` returns the SQL for these columns and the subscription tables. Run it with your migration tool, or with `Migration.Run`. If your database already has these tables, skip the migrations.

The `subscriptions` and `subscription_items` tables hold each user's subscriptions. The store writes a subscription and its items in one transaction.

### UUID or string keys

If your users table has a `uuid` or `text` key, return it as a string from `BillableKey` and tell the migrations its type:

```go
func (u *User) BillableKey() any { return u.ID.String() }

cfg := pgxstore.Config{BillableKeyType: "uuid"} // or "text"
migrations, err := pgxstore.Migrations(cfg)
store, err := pgxstore.New(pool, cfg)
```

The store returns the key as a string. Integer keys come back as `int64`.

Every method that writes to your database expects the user's row to exist and be committed before the call, or the store must run on the same transaction.

## Testing your app

`cashiertest.New` gives you a client backed by an in-process fake Stripe and a memory store:

```go
billing, fake := cashiertest.New[*User](t, cashiertest.NewMemoryStore())
```

The fake keeps customers, payment methods, payments, subscriptions, invoices, coupons, balances, meter events and Checkout sessions in memory, and returns the same errors as Stripe for unknown IDs. Add the prices and coupons your tests use first:

```go
fake.AddPrice("price_monthly", "prod_app", 1000)
sub, err := billing.For(&user).NewSubscription("default", "price_monthly").Create(ctx, "pm_card_visa", nil, nil)
```

In the fake, payments succeed, except with the test payment methods `pm_card_chargeDeclined` and `pm_card_threeDSecure2Required`.

To test your webhook route, sign the body with stripe-go's `webhook.GenerateTestSignedPayload` and the same secret as `Config.WebhookSecret`.

## Configuration

`cashier.ConfigFromEnv` reads `STRIPE_SECRET` (required), `STRIPE_KEY` (the publishable key), `STRIPE_WEBHOOK_SECRET`, `STRIPE_WEBHOOK_TOLERANCE` (seconds, default 300), `CASHIER_CURRENCY` (default `usd`) and `CASHIER_CURRENCY_LOCALE` (default `en`). See `cashier.Config` for the other settings. Printing or logging a `Config` never shows the secrets.

## Licence

MIT. See [LICENSE](LICENSE).
