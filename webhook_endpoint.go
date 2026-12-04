package cashier

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/stripe/stripe-go/v87"
)

// WebhookEndpointOptions changes the endpoint that [CreateWebhookEndpoint]
// creates. The zero value is ready to use.
type WebhookEndpointOptions struct {
	// Description is shown with the endpoint in the Stripe dashboard.
	Description string

	// Disabled creates the endpoint and then turns it off, so that Stripe
	// sends no events until it is turned on in the dashboard.
	Disabled bool

	// Events lists the event types to send. Nil or empty means
	// [WebhookEvents]. Add the types that your [Cashier.OnWebhook] handlers
	// need to that list.
	Events []string
}

// CreateWebhookEndpoint creates a Stripe webhook endpoint that sends events
// to endpointURL, an absolute http or https URL. The endpoint uses the Stripe
// API version of the build, [stripe.APIVersion]. It uses cfg.Secret and
// cfg.Backends; the other fields of cfg have no effect.
//
// The returned endpoint holds the signing secret in Secret. Stripe returns
// the secret only in this response, so store it, usually as
// STRIPE_WEBHOOK_SECRET.
//
// The error wraps [ErrMissingConfig] when cfg.Secret is blank and
// [ErrInvalidArgument] when endpointURL is not an absolute http or https URL;
// then no request is sent. When opts.Disabled is set and the endpoint is
// created but cannot be turned off, it returns the endpoint, which is still
// on, together with the error.
func CreateWebhookEndpoint(ctx context.Context, cfg Config, endpointURL string, opts WebhookEndpointOptions) (*stripe.WebhookEndpoint, error) {
	cfg.Secret = strings.TrimSpace(cfg.Secret)
	if cfg.Secret == "" {
		return nil, fmt.Errorf("%w: Secret is blank", ErrMissingConfig)
	}
	u, err := url.Parse(endpointURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("%w: webhook URL %q is not an absolute http or https URL", ErrInvalidArgument, endpointURL)
	}
	backends, err := configBackends(cfg)
	if err != nil {
		return nil, err
	}
	e := &engine{cfg: cfg, backends: backends}

	events := opts.Events
	if len(events) == 0 {
		events = WebhookEvents()
	}
	params := Options{
		"url":            endpointURL,
		"enabled_events": events,
		"api_version":    stripe.APIVersion,
	}
	if opts.Description != "" {
		params["description"] = opts.Description
	}
	var created stripe.WebhookEndpoint
	if err := e.call(ctx, http.MethodPost, "/v1/webhook_endpoints", params, &created); err != nil {
		return nil, err
	}
	if !opts.Disabled {
		return &created, nil
	}

	segment, ok := pathSegment(created.ID)
	if !ok {
		return &created, fmt.Errorf("%w: webhook endpoint ID %q is not usable in a request path", ErrInvalidArgument, created.ID)
	}
	var updated stripe.WebhookEndpoint
	if err := e.call(ctx, http.MethodPost, "/v1/webhook_endpoints/"+segment, Options{"disabled": true}, &updated); err != nil {
		return &created, fmt.Errorf("cashier: disable webhook endpoint %s: %w", created.ID, err)
	}
	updated.Secret = created.Secret
	return &updated, nil
}
