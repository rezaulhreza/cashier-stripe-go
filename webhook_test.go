package cashier_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	cashier "github.com/rezaulhreza/cashier-stripe-go"
	"github.com/rezaulhreza/cashier-stripe-go/cashiertest"
	"github.com/stripe/stripe-go/v87"
	"github.com/stripe/stripe-go/v87/webhook"
)

const testWebhookSecret = "whsec_test_secret" //nolint:gosec // a fixed test secret, not a credential

// eventPayload returns the JSON body of a Stripe event of typ with object as
// data.object. The API version is an old one, which the handler accepts.
func eventPayload(t *testing.T, typ string, object any) []byte {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"id": "evt_test", "object": "event", "type": typ, "api_version": "2020-08-27",
		"data": map[string]any{"object": object},
	})
	if err != nil {
		t.Fatalf("marshal event: %v", err)
	}
	return body
}

// signAt returns a Stripe-Signature header for payload signed with secret at ts.
func signAt(payload []byte, secret string, ts time.Time) string {
	return webhook.GenerateTestSignedPayload(&webhook.UnsignedPayload{Payload: payload, Secret: secret, Timestamp: ts}).Header
}

func sign(payload []byte) string { return signAt(payload, testWebhookSecret, time.Now()) }

// recorder collects the events that Config.Dispatch receives.
type recorder struct {
	mu     sync.Mutex
	events []any
	err    error
}

func (r *recorder) dispatch(_ context.Context, event any) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, event)
	return r.err
}

func (r *recorder) all() []any {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]any(nil), r.events...)
}

// webhookClient returns a client with the test webhook secret, a recorder as
// Dispatch, a FakeStripe and a store with a row for key 1.
func webhookClient(t *testing.T, edit func(*cashier.Config)) (*cashier.Cashier[*user], *recorder) {
	t.Helper()
	rec := &recorder{}
	cfg := cashier.Config{
		Secret: "sk_test_fake", WebhookSecret: testWebhookSecret,
		Backends: cashiertest.NewFakeStripe().Backends(), Dispatch: rec.dispatch,
	}
	if edit != nil {
		edit(&cfg)
	}
	c, err := cashier.New[*user](cfg, storeWithKey1())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return c, rec
}

func TestWebhookSignature(t *testing.T) {
	t.Parallel()
	body := eventPayload(t, "charge.succeeded", map[string]any{"id": "ch_1"})
	// The client's clock is fixed at signedAt plus age, so the checks do not
	// depend on the real time or on how long the test runs.
	signedAt := time.Unix(1_800_000_000, 0)
	signed := signAt(body, testWebhookSecret, signedAt)

	tests := []struct {
		name      string
		tolerance time.Duration
		age       time.Duration
		header    string
		wantErr   error
	}{
		{name: "secret matches", header: signed},
		{name: "at the default tolerance", age: 300 * time.Second, header: signed},
		{name: "just past the default tolerance", age: 300*time.Second + time.Nanosecond, header: signed, wantErr: webhook.ErrTooOld},
		{name: "older than the default tolerance", age: 301 * time.Second, header: signed, wantErr: webhook.ErrTooOld},
		{name: "at a custom tolerance", tolerance: time.Hour, age: time.Hour, header: signed},
		{name: "past a custom tolerance", tolerance: 10 * time.Second, age: 11 * time.Second, header: signed, wantErr: webhook.ErrTooOld},
		{name: "signed in the future", age: -time.Hour, header: signed},
		{name: "invalid timestamp", header: "t=invalid,v1=" + strings.Repeat("a", 64), wantErr: cashier.ErrInvalidSignature},
		{name: "other secret", header: signAt(body, "whsec_other", signedAt), wantErr: cashier.ErrInvalidSignature},
		{name: "missing header", header: "", wantErr: cashier.ErrInvalidSignature},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c, rec := webhookClient(t, func(cfg *cashier.Config) { cfg.WebhookTolerance = tt.tolerance })
			cashier.SetClock(c, func() time.Time { return signedAt.Add(tt.age) })
			err := c.HandleWebhook(t.Context(), body, tt.header)
			if tt.wantErr == nil {
				if err != nil {
					t.Fatalf("HandleWebhook = %v, want nil", err)
				}
				return
			}
			if !errors.Is(err, tt.wantErr) || !errors.Is(err, cashier.ErrInvalidSignature) {
				t.Fatalf("HandleWebhook = %v, want %v and ErrInvalidSignature", err, tt.wantErr)
			}
			if len(rec.all()) != 0 {
				t.Fatalf("a rejected webhook dispatched %v", rec.all())
			}
		})
	}
}

func TestWebhookRejectsChangedBody(t *testing.T) {
	t.Parallel()
	c, _ := webhookClient(t, nil)
	body := eventPayload(t, "customer.deleted", map[string]any{"id": "cus_1"})
	header := sign(body)
	changed := bytes.Replace(body, []byte("cus_1"), []byte("cus_2"), 1)
	if err := c.HandleWebhook(t.Context(), changed, header); !errors.Is(err, cashier.ErrInvalidSignature) {
		t.Fatalf("HandleWebhook = %v, want ErrInvalidSignature", err)
	}
}

func TestWebhookNeedsSecret(t *testing.T) {
	t.Parallel()
	c, _ := webhookClient(t, func(cfg *cashier.Config) { cfg.WebhookSecret = "  " })
	body := eventPayload(t, "charge.succeeded", map[string]any{})
	if err := c.HandleWebhook(t.Context(), body, signAt(body, "  ", time.Now())); !errors.Is(err, cashier.ErrMissingConfig) {
		t.Fatalf("HandleWebhook = %v, want ErrMissingConfig", err)
	}
}

func TestNewRejectsNegativeWebhookTolerance(t *testing.T) {
	t.Parallel()
	_, err := cashier.New[*user](cashier.Config{Secret: "sk_test", WebhookTolerance: -time.Second}, storeWithKey1())
	if !errors.Is(err, cashier.ErrMissingConfig) {
		t.Fatalf("New = %v, want ErrMissingConfig", err)
	}
}

func TestWebhookInvalidPayload(t *testing.T) {
	t.Parallel()
	for name, body := range map[string][]byte{
		"not JSON":   []byte("Signed Body"),
		"no type":    []byte(`{"id":"evt_1","object":"event"}`),
		"bad object": []byte(`{"id":"evt_1","type":"customer.deleted","data":{"object":{"id":7}}}`),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c, _ := webhookClient(t, nil)
			if err := c.HandleWebhook(t.Context(), body, sign(body)); !errors.Is(err, cashier.ErrInvalidWebhookPayload) {
				t.Fatalf("HandleWebhook = %v, want ErrInvalidWebhookPayload", err)
			}
		})
	}
}

func TestWebhookUnknownTypeIsReceivedButNotHandled(t *testing.T) {
	t.Parallel()
	c, rec := webhookClient(t, nil)
	body := eventPayload(t, "foo.bar", map[string]any{"id": "x"})
	if err := c.HandleWebhook(t.Context(), body, sign(body)); err != nil {
		t.Fatalf("HandleWebhook: %v", err)
	}
	events := rec.all()
	if len(events) != 1 {
		t.Fatalf("events = %#v, want one WebhookReceived", events)
	}
	got, ok := events[0].(cashier.WebhookReceived)
	if !ok || got.Event.Type != "foo.bar" || got.Event.ID != "evt_test" {
		t.Fatalf("event = %#v", events[0])
	}
}

func TestWebhookCustomHandler(t *testing.T) {
	t.Parallel()
	c, rec := webhookClient(t, nil)
	var calls []string
	c.OnWebhook("charge.succeeded", func(_ context.Context, e *stripe.Event) error {
		var obj struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(e.Data.Raw, &obj); err != nil {
			return err
		}
		calls = append(calls, "first "+obj.ID)
		return nil
	})
	c.OnWebhook("charge.succeeded", func(context.Context, *stripe.Event) error {
		calls = append(calls, "second")
		return nil
	})
	c.OnWebhook("charge.succeeded", nil)

	body := eventPayload(t, "charge.succeeded", map[string]any{"id": "ch_1"})
	if err := c.HandleWebhook(t.Context(), body, sign(body)); err != nil {
		t.Fatalf("HandleWebhook: %v", err)
	}
	if strings.Join(calls, ",") != "first ch_1,second" {
		t.Fatalf("calls = %v", calls)
	}
	events := rec.all()
	if len(events) != 2 {
		t.Fatalf("events = %#v", events)
	}
	if _, ok := events[0].(cashier.WebhookReceived); !ok {
		t.Fatalf("first event = %T, want WebhookReceived", events[0])
	}
	if got, ok := events[1].(cashier.WebhookHandled); !ok || got.Event.Type != "charge.succeeded" {
		t.Fatalf("second event = %#v, want WebhookHandled", events[1])
	}
}

func TestWebhookCustomHandlerRunsAfterBuiltIn(t *testing.T) {
	t.Parallel()
	c, _ := webhookClient(t, nil)
	var subsSeen int
	c.OnWebhook("customer.subscription.created", func(ctx context.Context, _ *stripe.Event) error {
		subs, err := c.Store().Subscriptions(ctx, cashier.SubscriptionQuery{StripeID: "sub_custom"})
		subsSeen = len(subs)
		return err
	})
	cus := "cus_custom"
	if err := c.Store().SetBillableStripeID(t.Context(), int64(1), &cus); err != nil {
		t.Fatal(err)
	}
	body := eventPayload(t, "customer.subscription.created", subscriptionObject("sub_custom", cus, "active", item("si_1", "price_1", "prod_1", 1)))
	if err := c.HandleWebhook(t.Context(), body, sign(body)); err != nil {
		t.Fatalf("HandleWebhook: %v", err)
	}
	if subsSeen != 1 {
		t.Fatalf("custom handler saw %d subscriptions, want the one the library stored", subsSeen)
	}
}

func TestWebhookErrors(t *testing.T) {
	t.Parallel()
	boom := errors.New("boom")

	t.Run("custom handler", func(t *testing.T) {
		t.Parallel()
		c, rec := webhookClient(t, nil)
		c.OnWebhook("charge.succeeded", func(context.Context, *stripe.Event) error { return boom })
		body := eventPayload(t, "charge.succeeded", map[string]any{})
		if err := c.HandleWebhook(t.Context(), body, sign(body)); !errors.Is(err, boom) {
			t.Fatalf("HandleWebhook = %v, want boom", err)
		}
		if n := len(rec.all()); n != 1 {
			t.Fatalf("dispatched %d events, want only WebhookReceived", n)
		}
	})
	t.Run("dispatch", func(t *testing.T) {
		t.Parallel()
		c, rec := webhookClient(t, nil)
		rec.err = boom
		body := eventPayload(t, "foo.bar", map[string]any{})
		if err := c.HandleWebhook(t.Context(), body, sign(body)); !errors.Is(err, boom) {
			t.Fatalf("HandleWebhook = %v, want boom", err)
		}
	})
}

func TestWebhookHandler(t *testing.T) {
	t.Parallel()
	valid := eventPayload(t, "foo.bar", map[string]any{})
	invalid := []byte("not json")
	tests := []struct {
		name   string
		method string
		body   []byte
		header string
		edit   func(*cashier.Config)
		want   int
	}{
		{name: "handled", method: http.MethodPost, body: valid, header: sign(valid), want: http.StatusOK},
		{name: "bad signature", method: http.MethodPost, body: valid, header: signAt(valid, "whsec_other", time.Now()), want: http.StatusForbidden},
		{name: "bad payload", method: http.MethodPost, body: invalid, header: sign(invalid), want: http.StatusBadRequest},
		{name: "wrong method", method: http.MethodGet, want: http.StatusMethodNotAllowed},
		{name: "too large", method: http.MethodPost, body: bytes.Repeat([]byte("a"), 5<<20+1), want: http.StatusRequestEntityTooLarge},
		{name: "no secret", method: http.MethodPost, body: valid, header: sign(valid), edit: func(cfg *cashier.Config) { cfg.WebhookSecret = "" }, want: http.StatusInternalServerError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var logs bytes.Buffer
			c, _ := webhookClient(t, func(cfg *cashier.Config) {
				cfg.Logger = slog.New(slog.NewTextHandler(&logs, nil))
				if tt.edit != nil {
					tt.edit(cfg)
				}
			})
			req := httptest.NewRequest(tt.method, "/stripe/webhook", bytes.NewReader(tt.body))
			req.Header.Set("Stripe-Signature", tt.header)
			rr := httptest.NewRecorder()
			c.WebhookHandler().ServeHTTP(rr, req)
			if rr.Code != tt.want {
				t.Fatalf("status = %d, want %d (body %q)", rr.Code, tt.want, rr.Body.String())
			}
			if tt.want == http.StatusOK && rr.Body.Len() != 0 {
				t.Fatalf("body = %q, want empty", rr.Body.String())
			}
			if tt.want == http.StatusMethodNotAllowed && rr.Header().Get("Allow") != http.MethodPost {
				t.Fatalf("Allow = %q", rr.Header().Get("Allow"))
			}
			if logged := logs.Len() > 0; logged != (tt.want != http.StatusOK && tt.want != http.StatusMethodNotAllowed) {
				t.Fatalf("logged = %v: %q", logged, logs.String())
			}
			if strings.Contains(logs.String(), testWebhookSecret) {
				t.Fatalf("the log holds the webhook secret: %q", logs.String())
			}
		})
	}
}
