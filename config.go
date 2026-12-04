package cashier

import (
	"context"
	"fmt"
	"html/template"
	"log/slog"
	"math"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/stripe/stripe-go/v87"
)

const redacted = "[redacted]"

// Config holds the settings for a client. A Config is a plain value and is
// safe to copy and to share between goroutines once it is built.
//
// New fills in these defaults for fields left at their zero value:
// WebhookTolerance 300 seconds, Path "stripe", Currency "usd" and
// CurrencyLocale "en". WebhookTolerance is first used by webhook handling.
//
// The String, GoString and LogValue methods print Secret and WebhookSecret as
// "[redacted]", and encoding/json leaves them out, so printing, logging or
// encoding a Config does not leak them.
type Config struct {
	// Secret is the Stripe secret API key. It is required.
	Secret string `json:"-"`

	// Key is the Stripe publishable key for client-side code.
	Key string

	// WebhookSecret is the signing secret of the webhook endpoint.
	WebhookSecret string `json:"-"`

	// WebhookTolerance is the oldest webhook timestamp that is accepted. Zero
	// means the default of 300 seconds, which [New] applies.
	WebhookTolerance time.Duration

	// Path is the URL path prefix for the library's HTTP routes.
	Path string

	// Currency is the three-letter ISO code used when a call names none.
	Currency string

	// CurrencyLocale is the locale used to format amounts, for example "en_GB".
	CurrencyLocale string

	// PaymentPageURL is the absolute URL where [Cashier.PaymentHandler] is
	// mounted, without the payment ID, for example
	// "https://example.com/stripe/payment". [Payment.ConfirmationURL] adds
	// the ID to it, for links in emails.
	PaymentPageURL string

	// PaymentRedirectHosts lists the host names, besides the request's own
	// host, that the payment page may send the customer back to. Leave it
	// empty to allow only the request's host.
	PaymentRedirectHosts []string

	// PaymentTemplate replaces the payment page's built-in template.
	// [Cashier.PaymentHandler] executes it with a *[PaymentPage]. When nil,
	// the built-in page is used.
	PaymentTemplate *template.Template `json:"-"`

	// BillingPortalReturnURL is where the Stripe billing portal sends the
	// customer back to.
	BillingPortalReturnURL string

	// KeepPastDueSubscriptionsActive treats past-due subscriptions as active.
	KeepPastDueSubscriptionsActive bool

	// KeepIncompleteSubscriptionsActive treats incomplete subscriptions as
	// active.
	KeepIncompleteSubscriptionsActive bool

	// CalculateTaxes turns on automatic tax calculation for new checkouts and
	// subscriptions.
	CalculateTaxes bool

	// FormatCurrency formats an amount in the smallest currency unit for
	// display. When nil, the library's default formatting is used.
	FormatCurrency func(amount int64, currency, locale string) string `json:"-"`

	// Dispatch receives the events that webhook handling raises:
	// [WebhookReceived], [WebhookHandled] and [PaymentActionRequired]. It runs
	// in the request that delivers the webhook, and an error from it fails
	// that webhook, so Stripe sends it again later. When nil, no events are
	// raised and the "payment action required" lookups are skipped.
	Dispatch func(ctx context.Context, event any) error `json:"-"`

	// Logger receives the errors that [Cashier.WebhookHandler] cannot return
	// to a caller. When nil, the handler logs nothing. The rest of the
	// library returns errors and never logs.
	Logger *slog.Logger `json:"-"`

	// Backends routes Stripe API calls. When nil, calls go to Stripe's live
	// API. Set it to point the client at a test server. It usually comes from
	// [stripe.NewBackendsWithConfig]; [New] rejects one that has no API backend.
	Backends *stripe.Backends `json:"-"`
}

// ConfigFromEnv reads a Config from the process environment. See
// [ConfigFromLookup] for the variable names.
func ConfigFromEnv() (Config, error) {
	return ConfigFromLookup(os.LookupEnv)
}

// ConfigFromLookup reads a Config through lookup, which has the signature of
// [os.LookupEnv]. A variable that is empty or only white space counts as
// unset, and other values lose their leading and trailing white space.
//
// It reads STRIPE_SECRET (required), STRIPE_KEY, STRIPE_WEBHOOK_SECRET,
// STRIPE_WEBHOOK_TOLERANCE (whole seconds), CASHIER_PATH, CASHIER_CURRENCY and
// CASHIER_CURRENCY_LOCALE. It does not apply defaults; [New] does. A missing
// STRIPE_SECRET or an invalid STRIPE_WEBHOOK_TOLERANCE returns an error that
// wraps [ErrMissingConfig] and names the variable.
func ConfigFromLookup(lookup func(string) (string, bool)) (Config, error) {
	if lookup == nil {
		return Config{}, fmt.Errorf("%w: no lookup function given", ErrMissingConfig)
	}
	get := func(name string) string {
		v, _ := lookup(name)
		return strings.TrimSpace(v)
	}

	cfg := Config{
		Secret:         get("STRIPE_SECRET"),
		Key:            get("STRIPE_KEY"),
		WebhookSecret:  get("STRIPE_WEBHOOK_SECRET"),
		Path:           get("CASHIER_PATH"),
		Currency:       get("CASHIER_CURRENCY"),
		CurrencyLocale: get("CASHIER_CURRENCY_LOCALE"),
	}
	if cfg.Secret == "" {
		return Config{}, fmt.Errorf("%w: STRIPE_SECRET is not set", ErrMissingConfig)
	}

	if raw := get("STRIPE_WEBHOOK_TOLERANCE"); raw != "" {
		seconds, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || seconds < 0 || seconds > math.MaxInt64/int64(time.Second) {
			return Config{}, fmt.Errorf("%w: STRIPE_WEBHOOK_TOLERANCE must be a whole number of seconds, got %q", ErrMissingConfig, raw)
		}
		cfg.WebhookTolerance = time.Duration(seconds) * time.Second
	}
	return cfg, nil
}

// String returns the Config as text with the secrets redacted.
func (c Config) String() string {
	return fmt.Sprintf("cashier.Config%+v", c.view())
}

// GoString returns the same redacted text as [Config.String], so the %#v verb
// does not leak the secrets.
func (c Config) GoString() string {
	return c.String()
}

// LogValue implements [slog.LogValuer] and logs the Config with the secrets
// redacted.
func (c Config) LogValue() slog.Value {
	v := c.view()
	return slog.GroupValue(
		slog.String("Secret", v.Secret),
		slog.String("Key", v.Key),
		slog.String("WebhookSecret", v.WebhookSecret),
		slog.Duration("WebhookTolerance", v.WebhookTolerance),
		slog.String("Path", v.Path),
		slog.String("Currency", v.Currency),
		slog.String("CurrencyLocale", v.CurrencyLocale),
		slog.String("PaymentPageURL", v.PaymentPageURL),
		slog.Any("PaymentRedirectHosts", v.PaymentRedirectHosts),
		slog.Bool("PaymentTemplate", v.PaymentTemplate),
		slog.String("BillingPortalReturnURL", v.BillingPortalReturnURL),
		slog.Bool("KeepPastDueSubscriptionsActive", v.KeepPastDueSubscriptionsActive),
		slog.Bool("KeepIncompleteSubscriptionsActive", v.KeepIncompleteSubscriptionsActive),
		slog.Bool("CalculateTaxes", v.CalculateTaxes),
		slog.Bool("FormatCurrency", v.FormatCurrency),
		slog.Bool("Dispatch", v.Dispatch),
		slog.Bool("Logger", v.Logger),
		slog.Bool("Backends", v.Backends),
	)
}

// configView is the printable form of a Config. It holds plain data only, so
// printing it never follows a pointer or shows a function address.
type configView struct {
	Secret, Key, WebhookSecret        string
	WebhookTolerance                  time.Duration
	Path, Currency, CurrencyLocale    string
	PaymentPageURL                    string
	PaymentRedirectHosts              []string
	PaymentTemplate                   bool
	BillingPortalReturnURL            string
	KeepPastDueSubscriptionsActive    bool
	KeepIncompleteSubscriptionsActive bool
	CalculateTaxes                    bool
	FormatCurrency, Dispatch, Logger  bool
	Backends                          bool
}

func (c Config) view() configView {
	return configView{
		Secret:                            redact(c.Secret),
		Key:                               c.Key,
		WebhookSecret:                     redact(c.WebhookSecret),
		WebhookTolerance:                  c.WebhookTolerance,
		Path:                              c.Path,
		Currency:                          c.Currency,
		CurrencyLocale:                    c.CurrencyLocale,
		PaymentPageURL:                    c.PaymentPageURL,
		PaymentRedirectHosts:              c.PaymentRedirectHosts,
		PaymentTemplate:                   c.PaymentTemplate != nil,
		BillingPortalReturnURL:            c.BillingPortalReturnURL,
		KeepPastDueSubscriptionsActive:    c.KeepPastDueSubscriptionsActive,
		KeepIncompleteSubscriptionsActive: c.KeepIncompleteSubscriptionsActive,
		CalculateTaxes:                    c.CalculateTaxes,
		FormatCurrency:                    c.FormatCurrency != nil,
		Dispatch:                          c.Dispatch != nil,
		Logger:                            c.Logger != nil,
		Backends:                          c.Backends != nil,
	}
}

func redact(s string) string {
	if s == "" {
		return ""
	}
	return redacted
}
