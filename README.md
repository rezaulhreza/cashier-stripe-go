# cashier-stripe-go

Stripe billing for Go applications. It keeps the Stripe customer of each paying model (a user, a team, an organisation) in step with your own database. It works with any web framework and does not need an ORM.

Package: https://pkg.go.dev/github.com/rezaulhreza/cashier-stripe-go

## Status

Early development, `v0`. The API can change before `v1.0`.

Works now:

- Create, update, sync and fetch the Stripe customer of a model.
- Billing portal links and redirects.
- Tax IDs and tax exemption checks.
- A Postgres store on pgx, with migrations for new databases.
- An in-process fake Stripe, so your tests never call Stripe.

Not yet: subscriptions, webhooks, payment methods, invoices and checkout.

## Install

Requires Go 1.25 or later.

```bash
go get github.com/rezaulhreza/cashier-stripe-go@v0.1.0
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

## Database

The store reads and writes four columns on your users table: `stripe_id`, `pm_type`, `pm_last_four` and `trial_ends_at`. Table and column names are configurable in `pgxstore.Config`.

For a new database, `pgxstore.Migrations` returns the SQL for these columns and the subscription tables. Run it with your migration tool, or with `Migration.Run`. If your database already has these tables, skip the migrations.

## Testing your app

`cashiertest.New` gives you a client backed by an in-process fake Stripe and a memory store:

```go
billing, fake := cashiertest.New[*User](t, cashiertest.NewMemoryStore())
```

The fake keeps customers, portal sessions and tax IDs in memory and returns the same errors as Stripe for unknown IDs.

## Configuration

`cashier.ConfigFromEnv` reads `STRIPE_SECRET` (required), `CASHIER_CURRENCY` (default `usd`) and `CASHIER_CURRENCY_LOCALE` (default `en`). See `cashier.Config` for the other settings. Printing or logging a `Config` never shows the secrets.

## Licence

MIT. See [LICENSE](LICENSE).
