package cashier

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/stripe/stripe-go/v87"
)

// builtinWebhooks lists the event types that the library handles, with their
// handlers. [WebhookEvents] and [CreateWebhookEndpoint] read the types from
// it, so the endpoint always asks Stripe for the events the handlers process.
var builtinWebhooks = []struct {
	eventType string
	handle    func(*engine, context.Context, *stripe.Event) error
}{
	{"customer.subscription.created", (*engine).subscriptionCreated},
	{"customer.subscription.updated", (*engine).subscriptionUpdated},
	{"customer.subscription.deleted", (*engine).subscriptionDeleted},
	{"customer.updated", (*engine).customerUpdated},
	{"customer.deleted", (*engine).customerDeleted},
	{"payment_method.automatically_updated", (*engine).paymentMethodAutomaticallyUpdated},
	{"invoice.payment_action_required", (*engine).invoicePaymentActionRequired},
	{"invoice.payment_succeeded", (*engine).invoicePaymentSucceeded},
}

// WebhookEvents returns the event types that [Cashier.HandleWebhook] handles
// itself. Send at least these events to the webhook endpoint. The result is a
// new slice on each call.
func WebhookEvents() []string {
	types := make([]string, len(builtinWebhooks))
	for i, w := range builtinWebhooks {
		types[i] = w.eventType
	}
	return types
}

// builtinWebhookHandler returns the library's handler for an event type, or
// nil when the library does not handle the type.
func builtinWebhookHandler(eventType string) func(*engine, context.Context, *stripe.Event) error {
	for _, w := range builtinWebhooks {
		if w.eventType == eventType {
			return w.handle
		}
	}
	return nil
}

// The types below read event objects from the raw JSON, with only the fields
// the handlers need. Field layouts differ between Stripe API versions, and an
// endpoint on an older version must keep working.

// stripeRef is an ID that Stripe sends as a string, or as an object with an
// id when the field is expanded.
type stripeRef string

func (r *stripeRef) UnmarshalJSON(b []byte) error {
	if string(b) == "null" {
		*r = ""
		return nil
	}
	var id string
	if json.Unmarshal(b, &id) == nil {
		*r = stripeRef(id)
		return nil
	}
	var obj struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(b, &obj); err != nil {
		return err
	}
	*r = stripeRef(obj.ID)
	return nil
}

// optionalTime is a Unix time field that records whether the key was sent.
// A null or zero value is sent but holds no time.
type optionalTime struct {
	sent bool
	t    *time.Time
}

func (o *optionalTime) UnmarshalJSON(b []byte) error {
	o.sent = true
	var sec *int64
	if err := json.Unmarshal(b, &sec); err != nil {
		return err
	}
	o.t = nil
	if sec != nil {
		o.t = unixTime(*sec)
	}
	return nil
}

type webhookSubscription struct {
	ID                string            `json:"id"`
	Customer          stripeRef         `json:"customer"`
	Status            *string           `json:"status"`
	Metadata          map[string]string `json:"metadata"`
	TrialEnd          optionalTime      `json:"trial_end"`
	CancelAtPeriodEnd bool              `json:"cancel_at_period_end"`
	CancelAt          *int64            `json:"cancel_at"`
	CanceledAt        *int64            `json:"canceled_at"`
	// CurrentPeriodEnd is on the subscription in API versions before the
	// period moved to the items.
	CurrentPeriodEnd int64 `json:"current_period_end"`
	Items            *struct {
		Data []webhookItem `json:"data"`
	} `json:"items"`
}

type webhookItem struct {
	ID               string `json:"id"`
	Quantity         *int64 `json:"quantity"`
	CurrentPeriodEnd int64  `json:"current_period_end"`
	Price            *struct {
		ID        string    `json:"id"`
		Product   stripeRef `json:"product"`
		Recurring *struct {
			UsageType string `json:"usage_type"`
			Meter     string `json:"meter"`
		} `json:"recurring"`
	} `json:"price"`
}

// subscriptionType returns the type from the subscription's metadata, which
// the library sets when it creates a subscription, or the default.
func (w *webhookSubscription) subscriptionType() string {
	for _, k := range []string{"type", "name"} {
		if v := w.Metadata[k]; v != "" {
			return v
		}
	}
	return DefaultSubscription
}

type webhookCustomer struct {
	ID string `json:"id"`
}

type webhookPaymentMethod struct {
	Customer stripeRef `json:"customer"`
}

type webhookInvoice struct {
	ID       string         `json:"id"`
	Customer stripeRef      `json:"customer"`
	Metadata map[string]any `json:"metadata"`
	Parent   *struct {
		SubscriptionDetails *struct {
			Subscription stripeRef      `json:"subscription"`
			Metadata     map[string]any `json:"metadata"`
		} `json:"subscription_details"`
	} `json:"parent"`
}

// onSessionCheckout reports whether the invoice belongs to a checkout where
// the customer is present: a one-time payment marks the invoice, a
// subscription marks the subscription details.
func (w *webhookInvoice) onSessionCheckout() bool {
	if truthy(w.Metadata["is_on_session_checkout"]) {
		return true
	}
	return w.Parent != nil && w.Parent.SubscriptionDetails != nil &&
		truthy(w.Parent.SubscriptionDetails.Metadata["is_on_session_checkout"])
}

func (w *webhookInvoice) subscriptionID() string {
	if w.Parent == nil || w.Parent.SubscriptionDetails == nil {
		return ""
	}
	return string(w.Parent.SubscriptionDetails.Subscription)
}

// truthy reports whether a metadata value is set: true, or a string other
// than "" and "0".
func truthy(v any) bool {
	switch v := v.(type) {
	case bool:
		return v
	case string:
		return v != "" && v != "0"
	}
	return false
}

// decodeObject reads the event's object into v.
func decodeObject(event *stripe.Event, v any) error {
	if event.Data == nil || len(event.Data.Raw) == 0 {
		return fmt.Errorf("%w: the event has no object", ErrInvalidWebhookPayload)
	}
	if err := json.Unmarshal(event.Data.Raw, v); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidWebhookPayload, err)
	}
	return nil
}

// webhookBillable returns the record for a Stripe customer ID, or nil and no
// error when the ID is empty or the store has no such customer.
func (e *engine) webhookBillable(ctx context.Context, stripeID string) (*BillableRecord, error) {
	if stripeID == "" {
		return nil, nil
	}
	rec, err := e.store.FindBillableByStripeID(ctx, stripeID)
	if errors.Is(err, ErrBillableNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("cashier: find the billable of Stripe customer %s: %w", stripeID, err)
	}
	return rec, nil
}

// subscriptionCreated stores a subscription that was created outside the
// library, for example in the Stripe dashboard, and ends the owner's generic
// trial.
func (e *engine) subscriptionCreated(ctx context.Context, event *stripe.Event) error {
	var obj webhookSubscription
	if err := decodeObject(event, &obj); err != nil {
		return err
	}
	rec, err := e.webhookBillable(ctx, string(obj.Customer))
	if rec == nil {
		return err
	}

	existing, err := e.store.Subscriptions(ctx, SubscriptionQuery{StripeID: obj.ID})
	if err != nil {
		return fmt.Errorf("cashier: look up Stripe subscription %s: %w", obj.ID, err)
	}
	if len(existing) == 0 {
		sub := &Subscription{BillableKey: rec.Key, StripeID: obj.ID, Type: obj.subscriptionType(), TrialEndsAt: obj.TrialEnd.t}
		if obj.Status != nil {
			sub.StripeStatus = *obj.Status
		}
		if obj.Items != nil {
			if sub.Items, err = e.webhookItems(ctx, obj.Items.Data, nil); err != nil {
				return err
			}
		}
		sub.setSinglePrice()
		if err := e.createFromWebhook(ctx, sub); err != nil {
			return err
		}
	}

	if rec.TrialEndsAt != nil {
		if err := e.store.SetBillableTrialEndsAt(ctx, rec.Key, nil); err != nil {
			return fmt.Errorf("cashier: end the generic trial of Stripe customer %s: %w", obj.Customer, err)
		}
	}
	return nil
}

func (e *engine) createFromWebhook(ctx context.Context, sub *Subscription) error {
	now := nowSecond()
	sub.CreatedAt, sub.UpdatedAt = &now, &now
	for _, item := range sub.Items {
		item.CreatedAt, item.UpdatedAt = &now, &now
	}
	if err := e.store.CreateSubscription(ctx, sub); err != nil {
		return fmt.Errorf("cashier: store Stripe subscription %s: %w", sub.StripeID, err)
	}
	return nil
}

// subscriptionUpdated makes the local subscription match Stripe's: price,
// quantity, items, trial, cancellation and status. It creates the row when
// it is missing and deletes it when the first payment expired.
func (e *engine) subscriptionUpdated(ctx context.Context, event *stripe.Event) error {
	var obj webhookSubscription
	if err := decodeObject(event, &obj); err != nil {
		return err
	}
	rec, err := e.webhookBillable(ctx, string(obj.Customer))
	if rec == nil {
		return err
	}
	subs, err := e.store.Subscriptions(ctx, SubscriptionQuery{BillableKey: rec.Key, StripeID: obj.ID})
	if err != nil {
		return fmt.Errorf("cashier: look up Stripe subscription %s: %w", obj.ID, err)
	}
	var sub *Subscription
	if len(subs) > 0 {
		sub = subs[0].attach(e, nil)
	}

	if obj.Status != nil && *obj.Status == string(stripe.SubscriptionStatusIncompleteExpired) {
		if sub == nil {
			return nil
		}
		if err := e.store.DeleteSubscription(ctx, sub.ID); err != nil {
			return fmt.Errorf("cashier: delete subscription %s: %w", sub.StripeID, err)
		}
		return nil
	}

	isNew := sub == nil
	if isNew {
		sub = &Subscription{BillableKey: rec.Key, StripeID: obj.ID, Type: obj.subscriptionType()}
	}
	fields := []SubscriptionField{FieldEndsAt}

	// A payload without items leaves the price, quantity and items as
	// they are.
	if obj.Items != nil {
		if sub.Items, err = e.webhookItems(ctx, obj.Items.Data, sub.Items); err != nil {
			return err
		}
		sub.setSinglePrice()
		fields = append(fields, FieldStripePrice, FieldQuantity)
	}
	if obj.TrialEnd.sent {
		sub.TrialEndsAt = obj.TrialEnd.t
		fields = append(fields, FieldTrialEndsAt)
	}

	switch {
	case obj.CancelAtPeriodEnd:
		if sub.OnTrial() {
			sub.EndsAt = cloneTimePtr(sub.TrialEndsAt)
		} else if sub.EndsAt, err = e.webhookPeriodEnd(ctx, &obj); err != nil {
			return err
		}
	case obj.CancelAt != nil && *obj.CancelAt != 0:
		sub.EndsAt = unixTime(*obj.CancelAt)
	case obj.CanceledAt != nil && *obj.CanceledAt != 0:
		sub.EndsAt = unixTime(*obj.CanceledAt)
	default:
		sub.EndsAt = nil
	}

	if obj.Status != nil {
		sub.StripeStatus = *obj.Status
		fields = append(fields, FieldStripeStatus)
	}

	if isNew {
		return e.createFromWebhook(ctx, sub)
	}
	return sub.save(ctx, obj.Items != nil, fields...)
}

// webhookItems turns the items of a subscription event into local items.
// An item that exists already keeps its ID, creation time and, for the same
// price, its meter. A new metered item gets its meter's event name from
// Stripe.
func (e *engine) webhookItems(ctx context.Context, data []webhookItem, old []*SubscriptionItem) ([]*SubscriptionItem, error) {
	out := make([]*SubscriptionItem, 0, len(data))
	for _, wi := range data {
		item := &SubscriptionItem{StripeID: wi.ID, Quantity: cloneInt64(wi.Quantity)}
		var meter string
		if wi.Price != nil {
			item.StripePrice = wi.Price.ID
			item.StripeProduct = string(wi.Price.Product)
			if r := wi.Price.Recurring; r != nil {
				meter = r.Meter
				if r.UsageType == string(stripe.PriceRecurringUsageTypeMetered) {
					item.Quantity = nil
				}
			}
		}

		var prev *SubscriptionItem
		for _, o := range old {
			if o.StripeID == wi.ID {
				prev = o
			}
		}
		if prev != nil {
			item.ID, item.CreatedAt = prev.ID, prev.CreatedAt
		}

		switch {
		case meter != "" && prev != nil && prev.MeterID != nil && *prev.MeterID == meter:
			item.MeterID, item.MeterEventName = cloneString(prev.MeterID), cloneString(prev.MeterEventName)
		case meter != "":
			name, err := e.meterEventName(ctx, meter)
			if err != nil {
				return nil, fmt.Errorf("cashier: read meter %s: %w", meter, err)
			}
			item.MeterID, item.MeterEventName = &meter, &name
		case prev != nil && prev.StripePrice == item.StripePrice:
			// Payloads from API versions before billing meters carry no
			// meter; keep what the item had.
			item.MeterID, item.MeterEventName = cloneString(prev.MeterID), cloneString(prev.MeterEventName)
		}
		out = append(out, item)
	}
	return out, nil
}

// webhookPeriodEnd returns the end of the subscription's current period:
// from the items, then from the subscription in older API versions, and
// otherwise from Stripe.
func (e *engine) webhookPeriodEnd(ctx context.Context, obj *webhookSubscription) (*time.Time, error) {
	var latest int64
	if obj.Items != nil {
		for _, item := range obj.Items.Data {
			latest = max(latest, item.CurrentPeriodEnd)
		}
	}
	if latest == 0 {
		latest = obj.CurrentPeriodEnd
	}
	if latest != 0 {
		return unixTime(latest), nil
	}
	segment, ok := pathSegment(obj.ID)
	if !ok {
		return nil, fmt.Errorf("%w: subscription ID %q is not usable in a request path", ErrInvalidWebhookPayload, obj.ID)
	}
	var got stripe.Subscription
	if err := e.call(ctx, http.MethodGet, "/v1/subscriptions/"+segment, nil, &got); err != nil {
		return nil, err
	}
	return periodEnd(&got), nil
}

// subscriptionDeleted marks the local subscription as cancelled now.
func (e *engine) subscriptionDeleted(ctx context.Context, event *stripe.Event) error {
	var obj webhookSubscription
	if err := decodeObject(event, &obj); err != nil {
		return err
	}
	rec, err := e.webhookBillable(ctx, string(obj.Customer))
	if rec == nil {
		return err
	}
	return e.cancelLocal(ctx, SubscriptionQuery{BillableKey: rec.Key, StripeID: obj.ID})
}

// cancelLocal ends the trial of each subscription that matches q and marks it
// as cancelled now.
func (e *engine) cancelLocal(ctx context.Context, q SubscriptionQuery) error {
	subs, err := e.store.Subscriptions(ctx, q)
	if err != nil {
		return fmt.Errorf("cashier: look up subscriptions: %w", err)
	}
	now := nowSecond()
	for _, sub := range subs {
		sub.attach(e, nil)
		sub.TrialEndsAt = nil
		sub.StripeStatus = string(stripe.SubscriptionStatusCanceled)
		sub.EndsAt = &now
		if err := sub.save(ctx, false, FieldStripeStatus, FieldEndsAt, FieldTrialEndsAt); err != nil {
			return err
		}
	}
	return nil
}

// customerUpdated copies the customer's default payment method to the
// pm_type and pm_last_four columns.
func (e *engine) customerUpdated(ctx context.Context, event *stripe.Event) error {
	var obj webhookCustomer
	if err := decodeObject(event, &obj); err != nil {
		return err
	}
	rec, err := e.webhookBillable(ctx, obj.ID)
	if rec == nil {
		return err
	}
	_, _, err = e.syncDefaultPaymentMethod(ctx, rec.Key, obj.ID)
	return err
}

// customerDeleted cancels the customer's subscriptions and clears the
// billing columns, so the model can become a new Stripe customer.
func (e *engine) customerDeleted(ctx context.Context, event *stripe.Event) error {
	var obj webhookCustomer
	if err := decodeObject(event, &obj); err != nil {
		return err
	}
	rec, err := e.webhookBillable(ctx, obj.ID)
	if rec == nil {
		return err
	}
	if err := e.cancelLocal(ctx, SubscriptionQuery{BillableKey: rec.Key}); err != nil {
		return err
	}
	if err := e.store.SetBillableStripeID(ctx, rec.Key, nil); err != nil {
		return fmt.Errorf("cashier: clear Stripe customer %s: %w", obj.ID, err)
	}
	if err := e.store.SetBillablePaymentMethod(ctx, rec.Key, nil, nil); err != nil {
		return fmt.Errorf("cashier: clear the payment method of Stripe customer %s: %w", obj.ID, err)
	}
	if err := e.store.SetBillableTrialEndsAt(ctx, rec.Key, nil); err != nil {
		return fmt.Errorf("cashier: clear the generic trial of Stripe customer %s: %w", obj.ID, err)
	}
	return nil
}

// paymentMethodAutomaticallyUpdated copies the default payment method again,
// because the card network sent new card details.
func (e *engine) paymentMethodAutomaticallyUpdated(ctx context.Context, event *stripe.Event) error {
	var obj webhookPaymentMethod
	if err := decodeObject(event, &obj); err != nil {
		return err
	}
	rec, err := e.webhookBillable(ctx, string(obj.Customer))
	if rec == nil {
		return err
	}
	_, _, err = e.syncDefaultPaymentMethod(ctx, rec.Key, string(obj.Customer))
	return err
}

// invoicePaymentActionRequired dispatches [PaymentActionRequired] with the
// latest payment of the invoice. Without Config.Dispatch it does nothing.
func (e *engine) invoicePaymentActionRequired(ctx context.Context, event *stripe.Event) error {
	if e.cfg.Dispatch == nil {
		return nil
	}
	var obj webhookInvoice
	if err := decodeObject(event, &obj); err != nil {
		return err
	}
	if obj.onSessionCheckout() {
		return nil
	}
	rec, err := e.webhookBillable(ctx, string(obj.Customer))
	if rec == nil {
		return err
	}
	segment, ok := pathSegment(obj.ID)
	if !ok {
		return fmt.Errorf("%w: invoice ID %q is not usable in a request path", ErrInvalidWebhookPayload, obj.ID)
	}
	var inv stripe.Invoice
	if err := e.call(ctx, http.MethodGet, "/v1/invoices/"+segment, expandOptions([]string{"payments"}), &inv); err != nil {
		return err
	}
	payment, err := e.latestInvoicePayment(ctx, &inv)
	if payment == nil {
		return err
	}
	return e.dispatch(ctx, PaymentActionRequired{Billable: rec, Payment: payment, Event: event})
}

// invoicePaymentSucceeded removes the on-session checkout mark from the
// subscription once its first invoice is paid, so later renewals count as
// off-session.
func (e *engine) invoicePaymentSucceeded(ctx context.Context, event *stripe.Event) error {
	var obj webhookInvoice
	if err := decodeObject(event, &obj); err != nil {
		return err
	}
	subID := obj.subscriptionID()
	if !obj.onSessionCheckout() || subID == "" {
		return nil
	}
	rec, err := e.webhookBillable(ctx, string(obj.Customer))
	if rec == nil {
		return err
	}
	segment, ok := pathSegment(subID)
	if !ok {
		return fmt.Errorf("%w: subscription ID %q is not usable in a request path", ErrInvalidWebhookPayload, subID)
	}
	var got stripe.Subscription
	return e.call(ctx, http.MethodPost, "/v1/subscriptions/"+segment,
		Options{"metadata": Options{"is_on_session_checkout": nil}}, &got)
}

// syncDefaultPaymentMethod reads the customer's default payment method, or
// the legacy default source, from Stripe and stores its type and last four
// digits for key. Without either, it clears both columns.
func (e *engine) syncDefaultPaymentMethod(ctx context.Context, key any, stripeID string) (pmType, last4 *string, err error) {
	segment, ok := pathSegment(stripeID)
	if !ok {
		return nil, nil, fmt.Errorf("%w: Stripe customer ID %q is not usable in a request path", ErrInvalidCustomer, stripeID)
	}
	var customer stripe.Customer
	if err := e.call(ctx, http.MethodGet, "/v1/customers/"+segment,
		expandOptions([]string{"default_source", "invoice_settings.default_payment_method"}), &customer); err != nil {
		return nil, nil, err
	}

	switch {
	case customer.InvoiceSettings != nil && customer.InvoiceSettings.DefaultPaymentMethod != nil &&
		customer.InvoiceSettings.DefaultPaymentMethod.ID != "":
		pmType, last4 = paymentMethodDetails(customer.InvoiceSettings.DefaultPaymentMethod)
	case customer.DefaultSource != nil && customer.DefaultSource.ID != "":
		pmType, last4 = sourceDetails(customer.DefaultSource)
	}
	if err := e.store.SetBillablePaymentMethod(ctx, key, pmType, last4); err != nil {
		return nil, nil, fmt.Errorf("cashier: store the payment method of Stripe customer %s: %w", stripeID, err)
	}
	return pmType, last4, nil
}

// sourceDetails returns the columns for a legacy payment source.
func sourceDetails(src *stripe.PaymentSource) (pmType, last4 *string) {
	switch {
	case src.Card != nil:
		return nonEmpty(string(src.Card.Brand)), nonEmpty(src.Card.Last4)
	case src.BankAccount != nil:
		return nonEmpty("Bank Account"), nonEmpty(src.BankAccount.Last4)
	case src.Source != nil:
		if src.Source.Card != nil {
			return nonEmpty(src.Source.Card.Brand), nonEmpty(src.Source.Card.Last4)
		}
		return nonEmpty(string(src.Source.Type)), nil
	}
	return nil, nil
}

func cloneString(v *string) *string {
	if v == nil {
		return nil
	}
	c := *v
	return &c
}
