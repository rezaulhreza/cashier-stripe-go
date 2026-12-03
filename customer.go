package cashier

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/stripe/stripe-go/v87"
)

// Customer is a handle on one billable model and its Stripe customer. Get one
// from [Cashier.For]. A Customer reads and writes the model's Stripe ID
// through the model, so it is not safe for concurrent use on one model.
type Customer[M BillableModel] struct {
	c     *Cashier[M]
	model M
}

// For returns the [Customer] handle for m. It makes no request. The model m
// must not be nil; the handle panics on first use otherwise. When m's
// BillableFields method returns nil, the methods that need the billing columns
// return an error that wraps [ErrInvalidCustomer].
func (c *Cashier[M]) For(m M) *Customer[M] {
	return &Customer[M]{c: c, model: m}
}

// Model returns the billable model that the handle wraps.
func (cu *Customer[M]) Model() M { return cu.model }

// StripeID returns the model's Stripe customer ID, or "" when it has none.
func (cu *Customer[M]) StripeID() string {
	if f := cu.model.BillableFields(); f != nil && f.StripeID != nil {
		return *f.StripeID
	}
	return ""
}

// HasStripeID reports whether the model has a Stripe customer ID.
func (cu *Customer[M]) HasStripeID() bool { return cu.StripeID() != "" }

// PreferredCurrency returns the currency from the model's PreferredCurrency
// method, or Config.Currency when the model has none.
func (cu *Customer[M]) PreferredCurrency() string {
	if p, ok := any(cu.model).(CurrencyPreferrer); ok {
		if cur := p.PreferredCurrency(); cur != "" {
			return cur
		}
	}
	return cu.c.cfg.Currency
}

// CreateAsStripeCustomer creates a Stripe customer for the model and stores
// its ID with the [Store] and on the model. The model's optional name, email,
// phone, address, locale and metadata methods fill the request; keys in opts
// replace them. It returns an error that wraps [ErrCustomerAlreadyCreated],
// without a request, when the model already has a Stripe ID, and one that
// wraps [ErrInvalidCustomer] when the model has no billing columns to store it
// in.
//
// The model's row must already be visible to the [Store] when the method runs.
// Commit the row first, or build the store on the same transaction. Otherwise
// the store reports the billable as not found after Stripe has created the
// customer.
//
// When the store write fails after Stripe created the customer, the method
// returns that customer together with the store error, and the customer has no
// local record. Pass [WithIdempotencyKey] so that a retry returns the same
// Stripe customer and does not create a second one.
func (cu *Customer[M]) CreateAsStripeCustomer(ctx context.Context, opts Options, reqOpts ...RequestOption) (*stripe.Customer, error) {
	if cu.model.BillableFields() == nil {
		return nil, cu.noStripeID()
	}
	if cu.HasStripeID() {
		return nil, fmt.Errorf("%w: %T already has Stripe customer %s", ErrCustomerAlreadyCreated, cu.model, cu.StripeID())
	}

	var created stripe.Customer
	if err := cu.c.call(ctx, http.MethodPost, "/v1/customers", mergeOptions(cu.details(), opts), &created, reqOpts...); err != nil {
		return nil, err
	}

	// A copy, so that the model does not share memory with the returned customer.
	id := created.ID
	if err := cu.c.store.SetBillableStripeID(ctx, cu.model.BillableKey(), &id); err != nil {
		return &created, fmt.Errorf("cashier: store the Stripe ID of %T: %w", cu.model, err)
	}
	cu.model.BillableFields().StripeID = &id
	return &created, nil
}

// UpdateStripeCustomer updates the model's Stripe customer with opts. It
// returns an error that wraps [ErrInvalidCustomer] when the model has no
// Stripe ID.
func (cu *Customer[M]) UpdateStripeCustomer(ctx context.Context, opts Options) (*stripe.Customer, error) {
	path, err := cu.customerPath()
	if err != nil {
		return nil, err
	}
	var updated stripe.Customer
	if err := cu.c.call(ctx, http.MethodPost, path, opts, &updated); err != nil {
		return nil, err
	}
	return &updated, nil
}

// CreateOrGetStripeCustomer returns the model's Stripe customer, and creates
// it first when the model has no Stripe ID. When the customer exists,
// opts["expand"], a []string or a []any of strings, lists the fields to
// expand; any other type returns an error that wraps [ErrInvalidOptions], and
// the other keys are ignored. When the model has no Stripe ID, all of opts go
// to [Customer.CreateAsStripeCustomer].
func (cu *Customer[M]) CreateOrGetStripeCustomer(ctx context.Context, opts Options, reqOpts ...RequestOption) (*stripe.Customer, error) {
	if !cu.HasStripeID() {
		return cu.CreateAsStripeCustomer(ctx, opts, reqOpts...)
	}
	expand, err := expandFrom(opts)
	if err != nil {
		return nil, err
	}
	return cu.AsStripeCustomer(ctx, expand...)
}

// UpdateOrCreateStripeCustomer updates the model's Stripe customer with opts,
// and creates it with opts when the model has no Stripe ID. reqOpts apply to
// the create request only.
func (cu *Customer[M]) UpdateOrCreateStripeCustomer(ctx context.Context, opts Options, reqOpts ...RequestOption) (*stripe.Customer, error) {
	if !cu.HasStripeID() {
		return cu.CreateAsStripeCustomer(ctx, opts, reqOpts...)
	}
	return cu.UpdateStripeCustomer(ctx, opts)
}

// SyncOrCreateStripeCustomer copies the model's details to its Stripe customer
// with [Customer.SyncStripeCustomerDetails], and creates the customer with
// opts when the model has no Stripe ID. reqOpts apply to the create request
// only.
func (cu *Customer[M]) SyncOrCreateStripeCustomer(ctx context.Context, opts Options, reqOpts ...RequestOption) (*stripe.Customer, error) {
	if !cu.HasStripeID() {
		return cu.CreateAsStripeCustomer(ctx, opts, reqOpts...)
	}
	return cu.SyncStripeCustomerDetails(ctx)
}

// AsStripeCustomer fetches the model's Stripe customer. expand lists the
// fields that Stripe returns in full, for example
// "invoice_settings.default_payment_method". It returns an error that wraps
// [ErrInvalidCustomer] when the model has no Stripe ID.
func (cu *Customer[M]) AsStripeCustomer(ctx context.Context, expand ...string) (*stripe.Customer, error) {
	path, err := cu.customerPath()
	if err != nil {
		return nil, err
	}
	var params Options
	if len(expand) > 0 {
		params = Options{"expand": expand}
	}
	var got stripe.Customer
	if err := cu.c.call(ctx, http.MethodGet, path, params, &got); err != nil {
		return nil, err
	}
	return &got, nil
}

// SyncStripeCustomerDetails copies the model's name, email, phone, address,
// locales and metadata to its Stripe customer. A name, email or phone that is
// empty clears the field at Stripe; an empty address, locale list or metadata
// map leaves the Stripe value as it is.
func (cu *Customer[M]) SyncStripeCustomerDetails(ctx context.Context) (*stripe.Customer, error) {
	details := cu.details()
	// Stripe clears a string field that is sent as an empty value.
	for _, k := range []string{"name", "email", "phone"} {
		if _, ok := details[k]; !ok {
			details[k] = nil
		}
	}
	return cu.UpdateStripeCustomer(ctx, details)
}

// BillingPortalURL creates a Stripe billing portal session for the customer
// and returns its URL. The customer returns to returnURL, or to
// Config.BillingPortalReturnURL when returnURL is empty; with neither, Stripe
// uses the default from your portal settings. Keys in opts replace the
// request's own.
func (cu *Customer[M]) BillingPortalURL(ctx context.Context, returnURL string, opts Options) (string, error) {
	if !cu.HasStripeID() {
		return "", cu.noStripeID()
	}
	if returnURL == "" {
		returnURL = cu.c.cfg.BillingPortalReturnURL
	}
	params := Options{"customer": cu.StripeID()}
	if returnURL != "" {
		params["return_url"] = returnURL
	}

	var session stripe.BillingPortalSession
	if err := cu.c.call(ctx, http.MethodPost, "/v1/billing_portal/sessions", mergeOptions(params, opts), &session); err != nil {
		return "", err
	}
	return session.URL, nil
}

// RedirectToBillingPortal redirects the request to the customer's billing
// portal with status 302. On an error it writes nothing to w, so the caller
// can still answer the request. The arguments are those of
// [Customer.BillingPortalURL].
func (cu *Customer[M]) RedirectToBillingPortal(w http.ResponseWriter, r *http.Request, returnURL string, opts Options) error {
	url, err := cu.BillingPortalURL(r.Context(), returnURL, opts)
	if err != nil {
		return err
	}
	http.Redirect(w, r, url, http.StatusFound)
	return nil
}

// details collects the values that the model's optional methods supply, and
// leaves out every empty one.
func (cu *Customer[M]) details() Options {
	out := Options{}
	m := any(cu.model)
	if v, ok := m.(StripeNamer); ok {
		if name := v.StripeName(); name != "" {
			out["name"] = name
		}
	}
	if v, ok := m.(StripeEmailer); ok {
		if email := v.StripeEmail(); email != "" {
			out["email"] = email
		}
	}
	if v, ok := m.(StripePhoner); ok {
		if phone := v.StripePhone(); phone != "" {
			out["phone"] = phone
		}
	}
	if v, ok := m.(StripeAddresser); ok {
		if addr := v.StripeAddress().options(); addr != nil {
			out["address"] = addr
		}
	}
	if v, ok := m.(StripeLocalesProvider); ok {
		if locales := v.StripePreferredLocales(); len(locales) > 0 {
			out["preferred_locales"] = locales
		}
	}
	if v, ok := m.(StripeMetadataProvider); ok {
		if md := v.StripeMetadata(); len(md) > 0 {
			out["metadata"] = md
		}
	}
	return out
}

func (cu *Customer[M]) noStripeID() error {
	if cu.model.BillableFields() == nil {
		return fmt.Errorf("%w: BillableFields of %T returned nil", ErrInvalidCustomer, cu.model)
	}
	return fmt.Errorf("%w: %T has no Stripe customer ID", ErrInvalidCustomer, cu.model)
}

// customerPath returns the API path of the model's Stripe customer.
func (cu *Customer[M]) customerPath() (string, error) {
	if !cu.HasStripeID() {
		return "", cu.noStripeID()
	}
	segment, ok := pathSegment(cu.StripeID())
	if !ok {
		return "", fmt.Errorf("%w: %T has the Stripe customer ID %q, which is not usable in a request path", ErrInvalidCustomer, cu.model, cu.StripeID())
	}
	return "/v1/customers/" + segment, nil
}

// expandFrom reads opts["expand"], which must be a []string, a []any of
// strings, or absent.
func expandFrom(opts Options) ([]string, error) {
	switch v := opts["expand"].(type) {
	case nil:
		return nil, nil
	case []string:
		return v, nil
	case []any:
		out := make([]string, len(v))
		for i, item := range v {
			s, ok := item.(string)
			if !ok {
				return nil, fmt.Errorf("%w: expand[%d] is %T, want a string", ErrInvalidOptions, i, item)
			}
			out[i] = s
		}
		return out, nil
	default:
		return nil, fmt.Errorf("%w: expand is %T, want []string", ErrInvalidOptions, v)
	}
}

// pathSegment returns id as one URL path segment. It reports false for an ID
// that is empty, only white space, "." or "..", which a server or proxy could
// read as something other than one ID. It escapes every byte except the
// unreserved characters A-Z a-z 0-9 - _ ~, so "/", "?", "#" and "." cannot
// change the path. Callers wrap the false result in their own error.
func pathSegment(id string) (string, bool) {
	switch strings.TrimSpace(id) {
	case "", ".", "..":
		return "", false
	}
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for i := range len(id) {
		c := id[i]
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '-', c == '_', c == '~':
			b.WriteByte(c)
		default:
			b.WriteByte('%')
			b.WriteByte(hex[c>>4])
			b.WriteByte(hex[c&0x0f])
		}
	}
	return b.String(), true
}
