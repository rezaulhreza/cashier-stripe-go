package cashier_test

import (
	"errors"
	"net/http"
	"slices"
	"testing"

	cashier "github.com/rezaulhreza/cashier-stripe-go"
	"github.com/rezaulhreza/cashier-stripe-go/cashiertest"
	"github.com/stripe/stripe-go/v87"
)

func TestWebhookEventsAreTheHandledTypes(t *testing.T) {
	t.Parallel()
	want := []string{
		"customer.subscription.created", "customer.subscription.updated", "customer.subscription.deleted",
		"customer.updated", "customer.deleted", "payment_method.automatically_updated",
		"invoice.payment_action_required", "invoice.payment_succeeded",
	}
	got := cashier.WebhookEvents()
	if !slices.Equal(got, want) {
		t.Fatalf("WebhookEvents() = %v, want %v", got, want)
	}
	got[0] = "changed"
	if cashier.WebhookEvents()[0] != want[0] {
		t.Fatal("changing the result changed the list")
	}
}

func TestCreateWebhookEndpoint(t *testing.T) {
	t.Parallel()
	fake := cashiertest.NewFakeStripe()
	cfg := cashier.Config{Secret: "sk_test_fake", Backends: fake.Backends()}

	endpoint, err := cashier.CreateWebhookEndpoint(t.Context(), cfg, "https://example.com/stripe/webhook", cashier.WebhookEndpointOptions{})
	if err != nil {
		t.Fatalf("CreateWebhookEndpoint: %v", err)
	}
	if endpoint.ID == "" || endpoint.Secret == "" || endpoint.Status != "enabled" ||
		endpoint.URL != "https://example.com/stripe/webhook" || endpoint.APIVersion != stripe.APIVersion ||
		!slices.Equal(endpoint.EnabledEvents, cashier.WebhookEvents()) {
		t.Fatalf("endpoint = %+v", endpoint)
	}
	reqs := fake.Requests()
	if len(reqs) != 1 || reqs[0].Path != "/v1/webhook_endpoints" || reqs[0].Params.Has("description") {
		t.Fatalf("requests = %+v", reqs)
	}
}

func TestCreateWebhookEndpointDisabledWithOptions(t *testing.T) {
	t.Parallel()
	fake := cashiertest.NewFakeStripe()
	cfg := cashier.Config{Secret: "sk_test_fake", Backends: fake.Backends()}
	events := []string{"invoice.paid"}

	endpoint, err := cashier.CreateWebhookEndpoint(t.Context(), cfg, "https://example.com/hook", cashier.WebhookEndpointOptions{
		Description: "Billing", Disabled: true, Events: events,
	})
	if err != nil {
		t.Fatalf("CreateWebhookEndpoint: %v", err)
	}
	if endpoint.Status != "disabled" || endpoint.Secret == "" || endpoint.Description != "Billing" ||
		!slices.Equal(endpoint.EnabledEvents, events) {
		t.Fatalf("endpoint = %+v", endpoint)
	}
	reqs := fake.Requests()
	if len(reqs) != 2 || reqs[1].Path != "/v1/webhook_endpoints/"+endpoint.ID || reqs[1].Params.Get("disabled") != "true" {
		t.Fatalf("requests = %+v", reqs)
	}
}

func TestCreateWebhookEndpointChecksItsInput(t *testing.T) {
	t.Parallel()
	fake := cashiertest.NewFakeStripe()
	cfg := cashier.Config{Secret: "sk_test_fake", Backends: fake.Backends()}
	for _, u := range []string{"", "/stripe/webhook", "example.com/hook", "ftp://example.com/hook", "https://"} {
		_, err := cashier.CreateWebhookEndpoint(t.Context(), cfg, u, cashier.WebhookEndpointOptions{})
		if !errors.Is(err, cashier.ErrInvalidArgument) {
			t.Errorf("URL %q: error = %v, want ErrInvalidArgument", u, err)
		}
	}
	_, err := cashier.CreateWebhookEndpoint(t.Context(), cashier.Config{Secret: " ", Backends: fake.Backends()}, "https://example.com/hook", cashier.WebhookEndpointOptions{})
	if !errors.Is(err, cashier.ErrMissingConfig) {
		t.Errorf("blank secret: error = %v, want ErrMissingConfig", err)
	}
	_, err = cashier.CreateWebhookEndpoint(t.Context(), cashier.Config{Secret: "sk_test_fake", Backends: &stripe.Backends{}}, "https://example.com/hook", cashier.WebhookEndpointOptions{})
	if !errors.Is(err, cashier.ErrMissingConfig) {
		t.Errorf("no API backend: error = %v, want ErrMissingConfig", err)
	}
	if n := len(fake.Requests()); n != 0 {
		t.Fatalf("%d requests sent, want none", n)
	}
}

func TestCreateWebhookEndpointReturnsTheEndpointWhenDisablingFails(t *testing.T) {
	t.Parallel()
	f := newFakeStripe(t)
	f.on(http.MethodPost, "/v1/webhook_endpoints", 200, `{"id":"we_1","object":"webhook_endpoint","secret":"whsec_1","status":"enabled"}`)
	f.on(http.MethodPost, "/v1/webhook_endpoints/we_1", 500, `{"error":{"type":"api_error","message":"boom"}}`)
	cfg := cashier.Config{Secret: "sk_test_123", Backends: stripe.NewBackendsWithConfig(&stripe.BackendConfig{
		URL:               stripe.String(f.url()),
		MaxNetworkRetries: stripe.Int64(0),
		LeveledLogger:     &stripe.LeveledLogger{Level: stripe.LevelNull},
	})}

	endpoint, err := cashier.CreateWebhookEndpoint(t.Context(), cfg, "https://example.com/hook", cashier.WebhookEndpointOptions{Disabled: true})
	if err == nil || endpoint == nil || endpoint.ID != "we_1" || endpoint.Secret != "whsec_1" || endpoint.Status != "enabled" {
		t.Fatalf("CreateWebhookEndpoint = %+v, %v", endpoint, err)
	}
}
