package cashier_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	cashier "github.com/rezaulhreza/cashier-stripe-go"
	"github.com/stripe/stripe-go/v87"
)

// These tests call the real Stripe API in test mode and skip without
// STRIPE_SECRET. They sign their own events with a test webhook secret.

func withWebhooks(rec *recorder) func(*cashier.Config) {
	return func(cfg *cashier.Config) {
		cfg.WebhookSecret = testWebhookSecret
		if rec != nil {
			cfg.Dispatch = rec.dispatch
		}
	}
}

func postStripeEvent[M cashier.BillableModel](t *testing.T, c *cashier.Cashier[M], typ string, object any) {
	t.Helper()
	body := eventPayload(t, typ, object)
	if err := c.HandleWebhook(t.Context(), body, sign(body)); err != nil {
		t.Fatalf("HandleWebhook(%s): %v", typ, err)
	}
}

func TestStripeWebhookSubscriptionChanges(t *testing.T) {
	ctx := t.Context()
	u := &stripeUser{Name: "Ada Lovelace", Email: "ada@example.com"}
	c := newStripeClient(t, u, withWebhooks(nil))
	prices := newStripePrices(t, c)
	cu := c.For(u)

	sub, err := cu.NewSubscription("main", prices.basic).Create(ctx, "pm_card_visa", nil, nil)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := sub.Cancel(ctx, nil); err != nil || !sub.Canceled() {
		t.Fatalf("Cancel: %v, cancelled %v", err, sub.Canceled())
	}

	// Stripe reports that the cancellation was undone.
	postStripeEvent(t, c, "customer.subscription.updated", subscriptionObject(sub.StripeID, cu.StripeID(), "",
		item(sub.Items[0].StripeID, prices.basic, sub.Items[0].StripeProduct, 1)))
	if got, err := cu.Subscription(ctx, "main"); err != nil || got.Canceled() {
		t.Fatalf("after reactivation: %v, cancelled %v", err, got != nil && got.Canceled())
	}

	postStripeEvent(t, c, "customer.subscription.deleted", map[string]any{"id": sub.StripeID, "customer": cu.StripeID()})
	if got, err := cu.Subscription(ctx, "main"); err != nil || !got.Canceled() {
		t.Fatalf("after deletion: %v, cancelled %v", err, got != nil && got.Canceled())
	}

	postStripeEvent(t, c, "customer.subscription.updated", subscriptionObject(sub.StripeID, cu.StripeID(), "incomplete_expired"))
	if subs, err := cu.Subscriptions(ctx); err != nil || len(subs) != 0 {
		t.Fatalf("after incomplete_expired: %d subscriptions, %v", len(subs), err)
	}
}

func TestStripeWebhookPaymentActionRequired(t *testing.T) {
	ctx := t.Context()
	u := &stripeUser{Name: "Ada Lovelace", Email: "ada@example.com"}
	rec := &recorder{}
	c := newStripeClient(t, u, withWebhooks(rec))
	prices := newStripePrices(t, c)
	cu := c.For(u)

	_, err := cu.NewSubscription("main", prices.basic).Create(ctx, "pm_card_threeDSecure2Required", nil, nil)
	var ipe *cashier.IncompletePaymentError
	if !errors.As(err, &ipe) {
		t.Fatalf("Create error = %v, want an IncompletePaymentError", err)
	}
	invoices := c.Stripe().V1Invoices.List(ctx, &stripe.InvoiceListParams{Customer: stripe.String(cu.StripeID())})
	var invoiceID string
	for inv, err := range invoices.All(ctx) {
		if err != nil {
			t.Fatalf("list invoices: %v", err)
		}
		invoiceID = inv.ID
		break
	}

	postStripeEvent(t, c, "invoice.payment_action_required", map[string]any{"id": invoiceID, "customer": cu.StripeID()})

	var got *cashier.PaymentActionRequired
	for _, e := range rec.all() {
		if p, ok := e.(cashier.PaymentActionRequired); ok {
			got = &p
		}
	}
	if got == nil {
		t.Fatalf("no PaymentActionRequired dispatched")
	}
	if got.Payment.PaymentIntent.ID != ipe.Payment.PaymentIntent.ID || got.Payment.Amount() != ipe.Payment.Amount() || !got.Payment.RequiresAction() {
		t.Fatalf("payment %s %s, want %s %s", got.Payment.PaymentIntent.ID, got.Payment.Amount(), ipe.Payment.PaymentIntent.ID, ipe.Payment.Amount())
	}
}

func TestStripeWebhookClearsOnSessionCheckoutMark(t *testing.T) {
	ctx := t.Context()
	u := &stripeUser{Name: "Ada Lovelace", Email: "ada@example.com"}
	c := newStripeClient(t, u, withWebhooks(nil))
	prices := newStripePrices(t, c)
	cu := c.For(u)

	sub, err := cu.NewSubscription("main", prices.basic).Create(ctx, "pm_card_visa", nil, nil)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	md := map[string]string{"name": "main", "type": "main", "is_on_session_checkout": "true"}
	if _, err := sub.UpdateStripeSubscription(ctx, cashier.Options{"metadata": md}); err != nil {
		t.Fatalf("mark subscription: %v", err)
	}

	postStripeEvent(t, c, "invoice.payment_succeeded", map[string]any{
		"id": "in_test", "customer": cu.StripeID(),
		"parent": map[string]any{"type": "subscription_details", "subscription_details": map[string]any{
			"subscription": sub.StripeID, "metadata": md,
		}},
	})

	got, err := sub.AsStripeSubscription(ctx)
	if err != nil {
		t.Fatalf("AsStripeSubscription: %v", err)
	}
	if _, ok := got.Metadata["is_on_session_checkout"]; ok || got.Metadata["name"] != "main" || got.Metadata["type"] != "main" {
		t.Fatalf("metadata = %v", got.Metadata)
	}
}

func TestStripeWebhookEndpointCanBeCreated(t *testing.T) {
	c := newStripeClient(t, &stripeUser{})
	ctx := t.Context()
	endpoint, err := cashier.CreateWebhookEndpoint(ctx, c.Config(), "https://example.com/stripe/webhook", cashier.WebhookEndpointOptions{
		Description: "Library test endpoint", Disabled: true,
	})
	if endpoint != nil {
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if _, err := c.Stripe().V1WebhookEndpoints.Delete(ctx, endpoint.ID, nil); err != nil {
				t.Errorf("delete webhook endpoint %s: %v", endpoint.ID, err)
			}
		})
	}
	if err != nil {
		t.Fatalf("CreateWebhookEndpoint: %v", err)
	}
	// Stripe adds the older name of payment_method.automatically_updated to
	// the list, so check that each type is there rather than the whole list.
	for _, typ := range cashier.WebhookEvents() {
		if !slices.Contains(endpoint.EnabledEvents, typ) {
			t.Errorf("enabled events %v do not hold %s", endpoint.EnabledEvents, typ)
		}
	}
	if endpoint.Status != "disabled" || endpoint.Secret == "" || endpoint.APIVersion != stripe.APIVersion ||
		endpoint.Description != "Library test endpoint" {
		t.Fatalf("endpoint %s: status %s, API version %s, description %q, has secret %v",
			endpoint.ID, endpoint.Status, endpoint.APIVersion, endpoint.Description, endpoint.Secret != "")
	}
}
