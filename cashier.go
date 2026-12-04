package cashier

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/rezaulhreza/cashier-stripe-go/internal/form"
	"github.com/stripe/stripe-go/v87"
)

const (
	defaultPath             = "stripe"
	defaultCurrency         = "usd"
	defaultCurrencyLocale   = "en"
	defaultWebhookTolerance = 300 * time.Second
)

// Cashier is the billing client. Build one at start-up with [New] and share
// it. The type parameter M is your billable model, for example *app.User.
//
// A Cashier is safe for concurrent use, provided its [Store] is. Only
// [Cashier.OnWebhook] changes it after [New] returns.
type Cashier[M BillableModel] struct {
	*engine
	client *stripe.Client
}

// engine holds what every request needs. It is not generic, so subscriptions
// and payments can keep a pointer to it without knowing the model type.
type engine struct {
	cfg      Config
	store    Store
	backends *stripe.Backends

	webhookMu       sync.RWMutex
	webhookHandlers map[string][]WebhookHandlerFunc

	// now replaces time.Now in the webhook age check; tests set it.
	now func() time.Time
}

// New builds a Cashier from cfg and store. It applies the defaults that
// [Config] lists to a copy of cfg and leaves cfg unchanged.
//
// New returns an error that wraps [ErrMissingConfig] when cfg.Secret is empty
// or only white space, store is nil, cfg.WebhookTolerance is negative, or
// cfg.Backends is set without an API backend. It stores both secrets without
// leading or trailing white space, so a trailing newline from a file or an
// environment variable cannot reach the request headers or the signature
// check. It makes no network call.
func New[M BillableModel](cfg Config, store Store) (*Cashier[M], error) {
	cfg.Secret = strings.TrimSpace(cfg.Secret)
	if cfg.Secret == "" {
		return nil, fmt.Errorf("%w: Secret is blank", ErrMissingConfig)
	}
	if store == nil {
		return nil, fmt.Errorf("%w: store is nil", ErrMissingConfig)
	}
	if cfg.WebhookTolerance < 0 {
		return nil, fmt.Errorf("%w: WebhookTolerance is negative", ErrMissingConfig)
	}
	cfg.WebhookSecret = strings.TrimSpace(cfg.WebhookSecret)

	if cfg.Path == "" {
		cfg.Path = defaultPath
	}
	if cfg.Currency == "" {
		cfg.Currency = defaultCurrency
	}
	if cfg.CurrencyLocale == "" {
		cfg.CurrencyLocale = defaultCurrencyLocale
	}
	if cfg.WebhookTolerance == 0 {
		cfg.WebhookTolerance = defaultWebhookTolerance
	}

	backends, err := configBackends(cfg)
	if err != nil {
		return nil, err
	}
	return &Cashier[M]{
		engine: &engine{cfg: cfg, store: store, backends: backends},
		client: stripe.NewClient(cfg.Secret, stripe.WithBackends(backends)),
	}, nil
}

// configBackends returns cfg.Backends, or Stripe's live API when it is nil.
func configBackends(cfg Config) (*stripe.Backends, error) {
	if cfg.Backends == nil {
		return stripe.NewBackends(nil), nil
	}
	if cfg.Backends.API == nil {
		return nil, fmt.Errorf("%w: Backends has no API backend", ErrMissingConfig)
	}
	return cfg.Backends, nil
}

// Config returns a copy of the configuration with the defaults applied.
func (c *Cashier[M]) Config() Config { return c.cfg }

// Stripe returns the stripe-go client that uses the same key and backends as
// the Cashier. Use it for Stripe calls that the library does not cover.
func (c *Cashier[M]) Stripe() *stripe.Client { return c.client }

// Store returns the [Store] that was passed to [New].
func (c *Cashier[M]) Store() Store { return c.store }

// FormatAmount writes amount, in the smallest unit of currency, as text. An
// empty currency or locale means the configured value. When
// Config.FormatCurrency is set, it formats the amount and opts have no effect;
// otherwise [FormatAmount] does.
func (c *Cashier[M]) FormatAmount(amount int64, currency, locale string, opts ...FormatOption) string {
	if currency == "" {
		currency = c.cfg.Currency
	}
	if locale == "" {
		locale = c.cfg.CurrencyLocale
	}
	if c.cfg.FormatCurrency != nil {
		return c.cfg.FormatCurrency(amount, currency, locale)
	}
	return FormatAmount(amount, currency, locale, opts...)
}

// FindBillable returns the record whose Stripe customer ID is stripeID. The
// error wraps [ErrBillableNotFound] when the [Store] has no such row.
func (c *Cashier[M]) FindBillable(ctx context.Context, stripeID string) (*BillableRecord, error) {
	return c.store.FindBillableByStripeID(ctx, stripeID)
}

// requestOptions holds the settings that RequestOption values change.
type requestOptions struct {
	idempotencyKey string
	stripeAccount  string
}

// RequestOption changes how one Stripe API request is sent.
type RequestOption func(*requestOptions)

// WithIdempotencyKey sets the Idempotency-Key header, so that Stripe applies a
// repeated request only once. An empty or blank key sets no header of your own;
// stripe-go then sends a generated key with every write request.
func WithIdempotencyKey(key string) RequestOption {
	return func(o *requestOptions) { o.idempotencyKey = key }
}

// WithStripeAccount sets the Stripe-Account header, which makes the request on
// behalf of a connected account. An empty or blank id sets no header.
func WithStripeAccount(id string) RequestOption {
	return func(o *requestOptions) { o.stripeAccount = id }
}

// call sends one request to the Stripe API and decodes the response into v.
// The method must be an HTTP method and path starts with "/v1/". For GET and
// DELETE the encoded params go in the query string; otherwise in the body.
//
// A *stripe.Error from Stripe is returned unchanged, so callers use errors.As.
// Params that cannot be encoded return an error that wraps both
// [ErrInvalidOptions] and the encoding error, and no request is sent.
func (c *engine) call(ctx context.Context, method, path string, params Options, v stripe.LastResponseSetter, opts ...RequestOption) error {
	body, err := form.Encode(params)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidOptions, err)
	}

	var ro requestOptions
	for _, opt := range opts {
		opt(&ro)
	}
	sp := &stripe.Params{Context: ctx}
	if strings.TrimSpace(ro.idempotencyKey) != "" {
		sp.IdempotencyKey = stripe.String(ro.idempotencyKey)
	}
	if strings.TrimSpace(ro.stripeAccount) != "" {
		sp.StripeAccount = stripe.String(ro.stripeAccount)
	}
	return c.backends.API.CallRaw(method, path, c.cfg.Secret, []byte(body), sp, v)
}
