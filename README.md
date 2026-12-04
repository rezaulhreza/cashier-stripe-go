# cashier-stripe-go

Stripe billing for Go applications: customers, payment methods, charges, subscriptions, usage billing, invoices with PDF documents, coupons, taxes, the customer balance, Checkout and webhooks.

It works in any framework. The core package uses only the standard library and stripe-go. HTTP parts are plain `http.Handler` values, so they mount on `net/http`, Chi, Laravel Go or any other router.

It keeps your existing billing tables. The library reads and writes four columns on your users table (`stripe_id`, `pm_type`, `pm_last_four`, `trial_ends_at`) and two tables, `subscriptions` and `subscription_items`. If your database already has them, you need no migration. If it does not, the library gives you the SQL.

Package documentation: https://pkg.go.dev/github.com/rezaulhreza/cashier-stripe-go

## Contents

- [Install](#install)
- [Quick start](#quick-start)
- [Customers](#customers)
- [Payment methods](#payment-methods)
- [Charges and payments](#charges-and-payments)
- [Subscriptions](#subscriptions)
- [Usage billing with meters](#usage-billing-with-meters)
- [Invoices and PDF invoices](#invoices-and-pdf-invoices)
- [Coupons, discounts and promotion codes](#coupons-discounts-and-promotion-codes)
- [Taxes](#taxes)
- [Customer balance](#customer-balance)
- [Checkout](#checkout)
- [Webhooks](#webhooks)
- [Payment confirmation page](#payment-confirmation-page)
- [Webhook setup tool](#webhook-setup-tool)
- [Testing with cashiertest](#testing-with-cashiertest)
- [Stores and schema](#stores-and-schema)
- [Configuration reference](#configuration-reference)
- [Errors](#errors)

## Install

Requires Go 1.25 or later.

```bash
go get github.com/rezaulhreza/cashier-stripe-go@v1.0.0
```

The module has these packages:

| Package | Use |
| --- | --- |
| `cashier` | The client, customers, subscriptions, invoices, webhooks and the payment page. |
| `pgxstore` | A Postgres store on pgx, with migrations. |
| `invoicepdf` | PDF invoices and downloads. An app that does not import it does not build it. |
| `cashiertest` | A fake Stripe and a memory store for your tests. |
| `cmd/stripe-webhook` | A command that creates the webhook endpoint at Stripe. |

## Quick start

Embed `cashier.Billable` in the model that pays, for example a user or a team, and tell the library how to find its row:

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
if err != nil {
	return err
}
store, err := pgxstore.New(pool, pgxstore.Config{}) // table "users", key "id"
if err != nil {
	return err
}
cfg, err := cashier.ConfigFromEnv() // reads STRIPE_SECRET and the other variables
if err != nil {
	return err
}
billing, err := cashier.New[*User](cfg, store)
if err != nil {
	return err
}
```

Then work with one model at a time through `billing.For`:

```go
sub, err := billing.For(&user).NewSubscription("default", "price_monthly").
	TrialDays(14).
	Create(ctx, paymentMethodID, nil, nil)

ok, err := billing.For(&user).Subscribed(ctx, "default")
```

Methods that take `cashier.Options` send those values to Stripe on top of the defaults, and your values win. A `nil` value clears the field at Stripe. Methods that call Stripe or the store take a `context.Context` first and return an error.

## Customers

The library creates the Stripe customer when it first needs one. You can also create, update and sync it yourself:

```go
customer, err := billing.For(&user).CreateOrGetStripeCustomer(ctx, nil)
customer, err = billing.For(&user).UpdateStripeCustomer(ctx, cashier.Options{"phone": "+44 20 7946 0000"})
customer, err = billing.For(&user).SyncStripeCustomerDetails(ctx) // name, email, phone, address from the model
```

The model supplies its details through optional methods: `StripeName`, `StripeEmail`, `StripePhone`, `StripeAddress`, `StripePreferredLocales`, `StripeMetadata` and `PreferredCurrency`. A missing method sends nothing.

`CreateAsStripeCustomer` takes `cashier.WithIdempotencyKey`, so a retry after a failed database write returns the same Stripe customer.

Send the customer to the Stripe billing portal from a handler:

```go
func billingPortal(w http.ResponseWriter, r *http.Request) {
	user := currentUser(r)
	if err := billing.For(user).RedirectToBillingPortal(w, r, "https://example.com/account", nil); err != nil {
		http.Error(w, "The billing portal is not available.", http.StatusBadGateway)
	}
}
```

## Payment methods

Collect a card with a setup intent and Stripe.js, then make it the default:

```go
intent, err := billing.For(&user).CreateSetupIntent(ctx, nil) // send intent.ClientSecret to Stripe.js

// After the browser confirms the setup intent:
pm, err := billing.For(&user).UpdateDefaultPaymentMethod(ctx, paymentMethodID)
```

The default payment method's type and last four digits are saved in `pm_type` and `pm_last_four`. To list, find and remove payment methods:

```go
methods, err := billing.For(&user).PaymentMethods(ctx, "card", nil)
hasCard := billing.For(&user).HasDefaultPaymentMethod() // reads pm_type, no request
err = billing.For(&user).DeletePaymentMethod(ctx, paymentMethodID)
```

## Charges and payments

`Charge` takes an amount in the smallest unit of the currency and confirms the payment at once. `Pay` creates a payment that the customer completes in the browser with any payment method that is turned on in your Stripe Dashboard. `PayWith` limits that to the types you name:

```go
payment, err := billing.For(&user).Charge(ctx, 1500, paymentMethodID, nil) // $15.00
payment, err = billing.For(&user).Pay(ctx, 1500, nil)
payment, err = billing.For(&user).PayWith(ctx, 1500, []string{"card", "ideal"}, cashier.Options{"currency": "eur"})

fmt.Println(payment.Amount(), payment.PaymentIntent.ClientSecret)
refund, err := billing.For(&user).Refund(ctx, payment.PaymentIntent.ID, nil)
```

`PayWith` sends the types as `allowed_payment_method_types`. Stripe leaves out the types that do not suit the currency, amount or customer; the rest are in `payment.PaymentIntent.PaymentMethodTypes`.

When a charge needs the customer, for example for 3D Secure, it returns the payment together with a `*cashier.IncompletePaymentError`. Send the customer to the [payment confirmation page](#payment-confirmation-page):

```go
payment, err := billing.For(&user).Charge(ctx, 1500, paymentMethodID, nil)
var incomplete *cashier.IncompletePaymentError
if errors.As(err, &incomplete) {
	link, err := incomplete.Payment.ConfirmationURL("/orders")
	if err != nil {
		return err
	}
	http.Redirect(w, r, link, http.StatusSeeOther)
	return nil
}
```

## Subscriptions

A subscription has a type, such as "default" or "premium", and one or more prices. The builder sets the options, then creates the subscription at Stripe and saves it in your database:

```go
sub, err := billing.For(&user).NewSubscription("default", "price_monthly").
	Quantity(3).
	TrialDays(14).
	WithCoupon("SPRING").
	Create(ctx, paymentMethodID, nil, nil)
```

Check access where you need it:

```go
ok, err := billing.For(&user).Subscribed(ctx, "default")
ok, err = billing.For(&user).SubscribedToPrice(ctx, "default", "price_monthly")
ok, err = billing.For(&user).OnTrial(ctx, "default")
```

A `*cashier.Subscription` also answers `Valid`, `Active`, `OnTrial`, `OnGracePeriod`, `Canceled`, `Ended`, `PastDue` and `Incomplete`. By default an incomplete or past-due subscription is not active; set `Config.KeepIncompleteSubscriptionsActive` or `Config.KeepPastDueSubscriptionsActive` to change that.

### Trials

`TrialDays` and `TrialUntil` start a trial on the subscription. A trial without a subscription, for example from sign-up, is saved on the user row:

```go
end := time.Now().AddDate(0, 0, 14)
err := billing.For(&user).SetGenericTrial(ctx, &end)
onTrial := billing.For(&user).OnGenericTrial()
```

On an existing subscription, `EndTrial` stops the trial now and `ExtendTrial` moves its end.

### Quantities

```go
sub, err := billing.For(&user).Subscription(ctx, "default")
err = sub.IncrementQuantity(ctx, 1)
err = sub.DecrementQuantity(ctx, 1)
err = sub.UpdateQuantity(ctx, 10)
err = sub.IncrementAndInvoice(ctx, 1) // invoice the change now
```

### Swaps

`Swap` moves the subscription to other prices. Proration follows Stripe's default; `NoProrate` and `AlwaysInvoice` change it for one call:

```go
err = sub.Swap(ctx, []string{"price_yearly"}, nil)
err = sub.NoProrate().Swap(ctx, []string{"price_basic"}, nil)
err = sub.SwapAndInvoice(ctx, []string{"price_pro"}, nil)
```

### Cancel and resume

```go
err = sub.Cancel(ctx, nil) // at the end of the period
err = sub.CancelAt(ctx, time.Now().AddDate(0, 1, 0), nil)
err = sub.Resume(ctx)         // while on the grace period
err = sub.CancelNow(ctx, nil) // at once
```

### Multiple prices

One subscription can hold several prices, for example seats and a support plan. The `For` methods change one price:

```go
sub, err := billing.For(&user).NewSubscription("default", "price_seats", "price_support").
	Create(ctx, paymentMethodID, nil, nil)
err = sub.UpdateQuantityFor(ctx, "price_seats", 10)
err = sub.AddPrice(ctx, "price_backups", 1, nil)
err = sub.RemovePrice(ctx, "price_support")
```

### Metered prices

A metered price bills the usage that a Stripe billing meter counts. Add it with `MeteredPrice` on the builder or `AddMeteredPrice` on a subscription, then report usage as described in [Usage billing with meters](#usage-billing-with-meters).

```go
sub, err := billing.For(&user).NewSubscription("default", "price_seats").
	MeteredPrice("price_api_calls").
	Create(ctx, paymentMethodID, nil, nil)
```

### Finding subscriptions across users

`billing.Subscriptions` selects subscriptions by state, for example for a daily job:

```go
subs, err := billing.Subscriptions(ctx, cashier.SubscriptionQuery{
	Scopes: []cashier.SubscriptionScope{cashier.ScopeOnGracePeriod},
})
```

## Usage billing with meters

Create a billing meter and a metered price in the Stripe Dashboard. Then report usage on the subscription, or straight to the meter's event name:

```go
event, err := sub.ReportUsageFor(ctx, "price_api_calls", 15, time.Time{}) // now
event, err = billing.For(&user).ReportMeterEvent(ctx, "api_calls", 15, nil)

summaries, err := sub.UsageRecordsFor(ctx, "price_api_calls", nil)
```

Set `"identifier"` in the options of `ReportMeterEvent` to a value of your own, so that Stripe counts a repeated event once. `MeterEventSummaries` reads the totals of one meter for a time range.

## Invoices and PDF invoices

Invoice one-off items, list invoices, and preview the next one:

```go
invoice, err := billing.For(&user).InvoiceFor(ctx, "Set-up fee", 4900, nil, nil)
invoices, err := billing.For(&user).Invoices(ctx, nil)
next, err := billing.For(&user).UpcomingInvoice(ctx, nil)

fmt.Println(invoice.Date().Format("2 Jan 2006"), invoice.Total(), invoice.Tax())
```

`Tab` adds an item to the next invoice without invoicing now. A `*cashier.Invoice` gives the lines, taxes, discounts and payments, with amounts formatted in the invoice's currency.

The `invoicepdf` package renders an invoice as a PDF. The document shows your details and the customer's, the invoice number and dates, the lines with quantity, unit price, tax and amount, the period of subscription lines, and the subtotal, discounts, taxes, total, balance applied, amount paid and amount due. Long invoices run onto more pages. The package has no third-party dependency.

```go
opts := invoicepdf.Options{
	Vendor: invoicepdf.Party{
		Name:    "Example Ltd",
		Address: []string{"1 High Street", "Bristol BS1 1AA"},
		Email:   "billing@example.com",
		TaxIDs:  []string{"VAT GB123456789"},
	},
}

func downloadInvoice(w http.ResponseWriter, r *http.Request) {
	inv, err := billing.For(currentUser(r)).FindInvoice(r.Context(), r.PathValue("id"))
	if err != nil || inv == nil {
		http.NotFound(w, r) // no such invoice, or another customer's
		return
	}
	if err := invoicepdf.Download(r.Context(), w, inv, "", opts); err != nil {
		http.Error(w, "The invoice is not available.", http.StatusBadGateway)
	}
}
```

Mount it on a GET route:

```go
mux.HandleFunc("GET /invoices/{id}", downloadInvoice)                 // net/http
r.Get("/invoices/{id}", downloadInvoice)                              // Chi 5.0.12 or later
route.Handle("GET /invoices/{id}", http.HandlerFunc(downloadInvoice)) // Laravel Go
```

`Download` sends `Content-Type: application/pdf` and a file name such as `invoice-2026-12-04-ABC-0001.pdf`; pass your own name as the fourth argument. `invoicepdf.Render` writes the PDF to any `io.Writer`, for example to attach it to an email. When `Options.Customer` is empty, the customer's details come from the invoice. The labels are in English. The PDF fonts cover the Windows-1252 character set, which includes English and most Western European languages; other characters print as "?", and a currency symbol outside the set prints as the currency code.

## Coupons, discounts and promotion codes

```go
err := billing.For(&user).ApplyCoupon(ctx, "SPRING")                         // the primary subscription
err = billing.For(&user).ApplyPromotionCode(ctx, promotionCodeID, "premium") // one subscription type
err = billing.For(&user).ApplyCouponToAllSubscriptions(ctx, "SPRING")

code, err := billing.For(&user).FindActivePromotionCode(ctx, "SPRING25", nil)
discount, err := sub.Discount(ctx)
```

A new subscription takes a coupon or promotion code from the builder (`WithCoupon`, `WithPromotionCode`). Checkout takes them from `WithCoupon`, `WithPromotionCode` and `AllowPromotionCodes` on the customer handle.

## Taxes

Set `Config.CalculateTaxes` to turn on Stripe Tax for new subscriptions, invoices and Checkout sessions. For invoice previews before the customer has an address, tell Stripe where the customer is:

```go
cfg.CalculateTaxes = true

preview, err := billing.For(&user).
	WithTaxIPAddress(clientIP). // the visitor's IP address, without the port
	UpcomingInvoice(ctx, nil)
```

Manage the customer's tax IDs and read their tax status:

```go
taxID, err := billing.For(&user).CreateTaxID(ctx, "gb_vat", "GB123456789")
ids, err := billing.For(&user).TaxIDs(ctx, nil)
exempt, err := billing.For(&user).IsTaxExempt(ctx)
```

For fixed tax rates instead of Stripe Tax, give the model a `TaxRates() []string` method with the Stripe tax rate IDs, or `PriceTaxRates() map[string][]string` for rates per price.

## Customer balance

The balance is credit that Stripe takes off the customer's next invoices:

```go
tx, err := billing.For(&user).CreditBalance(ctx, 500, "Goodwill credit", nil)
balance, err := billing.For(&user).Balance(ctx) // "-$5.00", a credit
history, err := billing.For(&user).BalanceTransactions(ctx, 10, nil)
```

## Checkout

Stripe Checkout hosts the payment form. Create a session and redirect with 303:

```go
func buy(w http.ResponseWriter, r *http.Request) {
	checkout, err := billing.For(currentUser(r)).Checkout(r.Context(),
		[]cashier.Options{{"price": "price_tshirt", "quantity": 2}},
		cashier.Options{"success_url": "https://example.com/done", "cancel_url": "https://example.com/cart"},
		nil)
	if err != nil {
		http.Error(w, "Checkout is not available.", http.StatusBadGateway)
		return
	}
	_ = checkout.Redirect(w, r)
}
```

`NewSubscription(...).Checkout(ctx, sessionOpts, nil)` starts a subscription the same way, `CheckoutCharge` sells a one-off amount, and `billing.GuestCheckout()` serves visitors without an account. With `ui_mode` set to `embedded_page`, pass `checkout.Session.ClientSecret` to Stripe.js instead of redirecting.

## Webhooks

Stripe tells your app about changes that happen outside it: a renewal that fails, a subscription changed in the Dashboard, a card that the bank replaced. The webhook handler checks the signature and keeps your database in step.

Set the endpoint's signing secret, then mount the handler on a POST route. Put nothing in front of it that reads the body or checks CSRF, because the signature covers the raw body.

```go
cfg.WebhookSecret = os.Getenv("STRIPE_WEBHOOK_SECRET") // ConfigFromEnv reads it too
```

`net/http`:

```go
mux.Handle("POST /stripe/webhook", billing.WebhookHandler())
```

Chi:

```go
r.Method(http.MethodPost, "/stripe/webhook", billing.WebhookHandler())
```

Laravel Go, in a route function passed as `Bare` in `laravel.Routes`, so that the route has no session or CSRF check:

```go
func Webhooks(route *routing.Router, cfg *config.Config) {
	route.Handle("POST /stripe/webhook", billing.WebhookHandler())
}
```

The Laravel Go examples in this README are tested with Laravel Go 0.2.

Other frameworks can call the plain function with the raw body and the header:

```go
err := billing.HandleWebhook(ctx, body, r.Header.Get("Stripe-Signature"))
```

The handler answers 200 for every event it accepts, including types it does not handle, 403 when the signature check fails, and 500 on any other error, so that Stripe sends the event again. Events older than five minutes are refused; `Config.WebhookTolerance` changes that. Set `Config.Logger` to see the errors.

`Config.Dispatch` receives `cashier.WebhookReceived`, `cashier.WebhookHandled` and, when a renewal needs the customer, `cashier.PaymentActionRequired`. Send your own email from there:

```go
cfg.Dispatch = func(ctx context.Context, event any) error {
	if e, ok := event.(cashier.PaymentActionRequired); ok {
		return mailer.SendConfirmPayment(ctx, e.Billable.Key, e.Payment)
	}
	return nil
}
```

To handle more event types, add a handler. For a type that the library handles, yours runs after it:

```go
billing.OnWebhook("invoice.paid", func(ctx context.Context, event *stripe.Event) error {
	var invoice stripe.Invoice
	if err := json.Unmarshal(event.Data.Raw, &invoice); err != nil {
		return err
	}
	return receipts.Record(ctx, &invoice)
})
```

During development, the Stripe CLI forwards events to your machine and prints the signing secret:

```bash
stripe listen --forward-to localhost:8080/stripe/webhook
```

## Payment confirmation page

The library serves a page where the customer completes a payment that needs them, for example for 3D Secure. The page uses Stripe.js and the Payment Element, shows the amount and the result, and links back to your app. Set the publishable key and the page address, then mount the handler on a GET route with the payment ID in the path:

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

The handler also reads the ID from the `payment_intent` query parameter, for routers that do not set path values. `Payment.ConfirmationURL(redirect)` builds the link from `Config.PaymentPageURL`, for an email or a redirect. To come back to the page after a bank's own page, pass the same link as `return_url` when you charge.

The `redirect` parameter says where the "Go back" link leads. The page adds `success=true` or `success=false`, and `message` after a failure. A redirect to another host is refused with 403; list extra hosts in `Config.PaymentRedirectHosts`.

Anyone with the link can complete the payment. To limit the page to the signed-in customer, put your own check in front of the handler. For your own design, set `Config.PaymentTemplate` to an `html/template` that renders a `*cashier.PaymentPage`, or call `billing.PaymentPage(r, id)` in your own handler.

## Webhook setup tool

The `stripe-webhook` command creates the webhook endpoint at Stripe. It reads the secret key from `STRIPE_SECRET`, subscribes to the events that the library handles (`cashier.WebhookEvents()`) on the API version that the library uses, and prints the signing secret:

```bash
go install github.com/rezaulhreza/cashier-stripe-go/cmd/stripe-webhook@latest
STRIPE_SECRET=sk_test_... stripe-webhook -url https://example.com/stripe/webhook
```

Add `-disabled` to create the endpoint turned off, and `-description` to label it. From Go, call `cashier.CreateWebhookEndpoint`.

## Testing with cashiertest

`cashiertest.New` gives you a client backed by an in-process fake Stripe. With `cashiertest.NewMemoryStore`, your tests need neither the network nor a database:

```go
func TestUpgrade(t *testing.T) {
	store := cashiertest.NewMemoryStore()
	store.AddBillable(int64(1))
	billing, fake := cashiertest.New[*User](t, store)
	fake.AddPrice("price_monthly", "prod_app", 1000)

	user := &User{ID: 1, Email: "ada@example.com"}
	sub, err := billing.For(user).NewSubscription("default", "price_monthly").
		Create(t.Context(), "pm_card_visa", nil, nil)
	if err != nil || !sub.Active() {
		t.Fatalf("Create = %+v, %v", sub, err)
	}
}
```

The fake keeps customers, payment methods, payments, subscriptions, invoices, coupons, promotion codes, balances, meter events, Checkout sessions and webhook endpoints in memory, and returns Stripe's errors for unknown IDs. Payments succeed, except with the test payment methods `pm_card_chargeDeclined` and `pm_card_threeDSecure2Required`. `fake.Requests()` lists the requests that your code sent. The fake has no tax calculation and no prorations.

To test your webhook route, sign the body with stripe-go's `webhook.GenerateTestSignedPayload` and the same secret as `Config.WebhookSecret`.

## Stores and schema

A `cashier.Store` reads and writes the billing columns and the subscription tables. The `pgxstore` package is the store for Postgres.

```go
store, err := pgxstore.New(pool, pgxstore.Config{
	BillableTable:      "teams",   // default "users"
	BillableKey:        "id",      // default "id"
	BillableForeignKey: "team_id", // default "user_id"
})
```

### Migrations

For a new database, `pgxstore.Migrations` returns the SQL for the four columns and the two subscription tables. Run it with your migration tool, or with `Migration.Run`:

```go
migrations, err := pgxstore.Migrations(pgxstore.Config{})
if err != nil {
	return err
}
for _, m := range migrations {
	if err := m.Run(ctx, pool); err != nil {
		return err
	}
}
```

If your database already has these tables and columns, skip the migrations.

### Key types

Integer keys work as they are. For a `uuid` or `text` key, return a string from `BillableKey` and give the type to the migrations and the store:

```go
func (u *User) BillableKey() any { return u.ID.String() }

cfg := pgxstore.Config{BillableKeyType: "uuid"} // or "text"
migrations, err := pgxstore.Migrations(cfg)
store, err := pgxstore.New(pool, cfg)
```

The store returns the key as a string, and integer keys as `int64`. Every method that writes to your database expects the model's row to exist and be committed, or the store must run on the same transaction.

### Writing your own store

For another database, implement `cashier.Store`: find a billable by Stripe ID, set its three billing fields, list billables and subscriptions by query, and create, update and delete subscriptions with their items. Check your store with the conformance test:

```go
func TestMyStore(t *testing.T) {
	store := newMyStore(t) // empty tables
	cashiertest.TestStore(t, store, func(ctx context.Context, key any) error {
		return store.insertUser(ctx, key)
	})
}
```

## Configuration reference

`cashier.ConfigFromEnv` reads the environment variables in this table. `cashier.New` fills in the defaults.

| Field | Variable | Default | Use |
| --- | --- | --- | --- |
| `Secret` | `STRIPE_SECRET` | required | Stripe secret key. |
| `Key` | `STRIPE_KEY` | | Publishable key, for the payment page. |
| `WebhookSecret` | `STRIPE_WEBHOOK_SECRET` | | Signing secret of the webhook endpoint. |
| `WebhookTolerance` | `STRIPE_WEBHOOK_TOLERANCE` (seconds) | 300 seconds | Oldest webhook that is accepted. |
| `Path` | `CASHIER_PATH` | `stripe` | URL path prefix, for your own route set-up. |
| `Currency` | `CASHIER_CURRENCY` | `usd` | Currency when a call names none. |
| `CurrencyLocale` | `CASHIER_CURRENCY_LOCALE` | `en` | Locale passed to amount formatting. |
| `FormatCurrency` | | | Your own amount formatter. |
| `PaymentPageURL` | | | Absolute address of the payment page. |
| `PaymentRedirectHosts` | | | Extra hosts the payment page may redirect to. |
| `PaymentTemplate` | | built-in page | Your own payment page template. |
| `BillingPortalReturnURL` | | | Default return address of the billing portal. |
| `KeepPastDueSubscriptionsActive` | | `false` | Count past-due subscriptions as active. |
| `KeepIncompleteSubscriptionsActive` | | `false` | Count incomplete subscriptions as active. |
| `CalculateTaxes` | | `false` | Turn on Stripe Tax. |
| `Dispatch` | | | Receives webhook events. |
| `Logger` | | | Receives webhook handler errors. |
| `Backends` | | Stripe's API | Send Stripe calls to another server, for tests. |

Printing or logging a `Config` shows the secrets as `[redacted]`.

## Errors

Errors that the library creates wrap a sentinel, so you can branch with `errors.Is`:

```go
inv, err := billing.For(&user).FindInvoice(ctx, id)
switch {
case errors.Is(err, cashier.ErrInvalidInvoice):
	http.Error(w, "Forbidden", http.StatusForbidden)
case err != nil:
	http.Error(w, "Try again later.", http.StatusBadGateway)
case inv == nil:
	http.NotFound(w, r)
}
```

The main sentinels are `ErrMissingConfig`, `ErrInvalidCustomer` (the model has no Stripe customer), `ErrBillableNotFound`, `ErrSubscriptionNotFound`, `ErrSubscriptionUpdate`, `ErrNotOnGracePeriod`, `ErrIncompletePayment`, `ErrInvalidInvoice`, `ErrInvalidPaymentMethod`, `ErrInvalidSignature`, `ErrInvalidRedirect` and `ErrInvalidArgument`. The package documentation lists them all.

A payment that needs the customer is a `*cashier.IncompletePaymentError`, which wraps `ErrIncompletePayment` and holds the payment. Errors from Stripe pass through as `*stripe.Error`, for example a declined card:

```go
var se *stripe.Error
if errors.As(err, &se) && se.Code == stripe.ErrorCodeCardDeclined {
	// ask for another card
}
```

## Licence

MIT. See [LICENSE](LICENSE).
