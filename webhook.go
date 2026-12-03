package cashier

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/stripe/stripe-go/v87"
	"github.com/stripe/stripe-go/v87/webhook"
)

// maxWebhookBody is the largest webhook body that [Cashier.WebhookHandler]
// reads. Stripe events are far smaller.
const maxWebhookBody = 5 << 20

// WebhookHandlerFunc handles one Stripe event. Register one with
// [Cashier.OnWebhook]. The event's Data.Raw holds the object as Stripe sent
// it.
type WebhookHandlerFunc func(ctx context.Context, event *stripe.Event) error

// OnWebhook adds h for events of eventType, such as "invoice.paid". For a type
// that the library handles itself, h runs after the library's own handler.
// Handlers for one type run in the order they were added, and the first error
// stops the rest. Call it at start-up; it is safe for concurrent use.
func (c *Cashier[M]) OnWebhook(eventType string, h WebhookHandlerFunc) {
	if h == nil {
		return
	}
	c.webhookMu.Lock()
	defer c.webhookMu.Unlock()
	if c.webhookHandlers == nil {
		c.webhookHandlers = make(map[string][]WebhookHandlerFunc)
	}
	c.webhookHandlers[eventType] = append(c.webhookHandlers[eventType], h)
}

// HandleWebhook checks and applies one Stripe webhook. payload is the raw
// request body, unchanged, and signature is the value of the Stripe-Signature
// header.
//
// It checks the signature with Config.WebhookSecret and rejects a timestamp
// more than Config.WebhookTolerance in the past. Events from an endpoint on an older
// Stripe API version are accepted. It then dispatches [WebhookReceived],
// runs the library's handler and the handlers added with
// [Cashier.OnWebhook] for the event's type, and dispatches [WebhookHandled].
// An event type that has no handler returns nil after [WebhookReceived].
// An event for a Stripe customer that the store does not know changes nothing
// and returns nil.
//
// The library handles these types: customer.subscription.created,
// customer.subscription.updated, customer.subscription.deleted,
// customer.updated, customer.deleted, payment_method.automatically_updated,
// invoice.payment_action_required and invoice.payment_succeeded.
//
// The error wraps [ErrMissingConfig] when no webhook secret is set,
// [ErrInvalidSignature] when the signature check fails, and
// [ErrInvalidWebhookPayload] when the body is not a Stripe event. In those
// cases nothing changes. Any other error comes from the store, from Stripe,
// from Config.Dispatch or from a handler; Stripe sends the event again later,
// and the handlers are written so that a second delivery is safe.
func (c *Cashier[M]) HandleWebhook(ctx context.Context, payload []byte, signature string) error {
	event, err := c.verifyWebhook(payload, signature)
	if err != nil {
		return err
	}
	if err := c.dispatch(ctx, WebhookReceived{Event: event}); err != nil {
		return err
	}

	builtin := builtinWebhookHandler(string(event.Type))
	c.webhookMu.RLock()
	custom := append([]WebhookHandlerFunc(nil), c.webhookHandlers[string(event.Type)]...)
	c.webhookMu.RUnlock()
	if builtin == nil && len(custom) == 0 {
		return nil
	}

	if builtin != nil {
		if err := builtin(c.engine, ctx, event); err != nil {
			return fmt.Errorf("cashier: handle %s event %s: %w", event.Type, event.ID, err)
		}
	}
	for _, h := range custom {
		if err := h(ctx, event); err != nil {
			return fmt.Errorf("cashier: handle %s event %s: %w", event.Type, event.ID, err)
		}
	}
	return c.dispatch(ctx, WebhookHandled{Event: event})
}

func (e *engine) verifyWebhook(payload []byte, signature string) (*stripe.Event, error) {
	if e.cfg.WebhookSecret == "" {
		return nil, fmt.Errorf("%w: WebhookSecret is blank", ErrMissingConfig)
	}
	if err := webhook.ValidatePayloadIgnoringTolerance(payload, signature, e.cfg.WebhookSecret); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidSignature, err)
	}
	// The signature is valid, so the header has a whole-second timestamp.
	// The age check is done here, against the engine's clock, so that tests
	// can fix the time.
	signedAt, ok := signatureTimestamp(signature)
	if !ok {
		return nil, fmt.Errorf("%w: %w", ErrInvalidSignature, webhook.ErrInvalidHeader)
	}
	if e.clock().Sub(signedAt) > e.cfg.WebhookTolerance {
		return nil, fmt.Errorf("%w: %w", ErrInvalidSignature, webhook.ErrTooOld)
	}
	var event stripe.Event
	if err := json.Unmarshal(payload, &event); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidWebhookPayload, err)
	}
	if event.Type == "" {
		return nil, fmt.Errorf("%w: the event has no type", ErrInvalidWebhookPayload)
	}
	return &event, nil
}

// signatureTimestamp returns the time in the t= part of a Stripe-Signature
// header.
func signatureTimestamp(header string) (time.Time, bool) {
	for part := range strings.SplitSeq(header, ",") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(part), "t="); ok {
			sec, err := strconv.ParseInt(v, 10, 64)
			if err != nil {
				return time.Time{}, false
			}
			return time.Unix(sec, 0), true
		}
	}
	return time.Time{}, false
}

// clock returns the current time, from the test clock when one is set.
func (e *engine) clock() time.Time {
	if e.now != nil {
		return e.now()
	}
	return time.Now()
}

// dispatch passes event to Config.Dispatch, when it is set.
func (e *engine) dispatch(ctx context.Context, event any) error {
	if e.cfg.Dispatch == nil {
		return nil
	}
	if err := e.cfg.Dispatch(ctx, event); err != nil {
		return fmt.Errorf("cashier: dispatch %T: %w", event, err)
	}
	return nil
}

// WebhookHandler returns an [http.Handler] for the Stripe webhook endpoint,
// built on [Cashier.HandleWebhook]. Mount it on a POST route with no session,
// CSRF check or body parsing in front of it, because the signature covers
// the raw body.
//
// It answers 200 with an empty body when the webhook is applied or its type
// has no handler, 403 for a failed signature check, 400 for a body that is
// not a Stripe event, 405 for a method other than POST, 413 for a body over
// 5 MiB, and 500 for any other error, so that Stripe sends the event again.
// Errors go to Config.Logger when it is set, with the event's details only
// as far as the error text holds them.
func (c *Cashier[M]) WebhookHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			c.webhookError(w, r, http.StatusMethodNotAllowed, nil)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxWebhookBody))
		if err != nil {
			status := http.StatusBadRequest
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				status = http.StatusRequestEntityTooLarge
			}
			c.webhookError(w, r, status, fmt.Errorf("cashier: read webhook body: %w", err))
			return
		}

		err = c.HandleWebhook(r.Context(), body, r.Header.Get("Stripe-Signature"))
		switch {
		case err == nil:
			w.WriteHeader(http.StatusOK)
		case errors.Is(err, ErrInvalidSignature):
			c.webhookError(w, r, http.StatusForbidden, err)
		case errors.Is(err, ErrInvalidWebhookPayload):
			c.webhookError(w, r, http.StatusBadRequest, err)
		default:
			c.webhookError(w, r, http.StatusInternalServerError, err)
		}
	})
}

// webhookError writes status with its standard text and logs err, when set,
// to Config.Logger.
func (c *Cashier[M]) webhookError(w http.ResponseWriter, r *http.Request, status int, err error) {
	if err != nil && c.cfg.Logger != nil {
		level := slog.LevelWarn
		if status >= http.StatusInternalServerError {
			level = slog.LevelError
		}
		c.cfg.Logger.LogAttrs(r.Context(), level, "cashier: webhook failed",
			slog.Int("status", status), slog.String("error", err.Error()))
	}
	http.Error(w, strings.ToLower(http.StatusText(status)), status)
}
