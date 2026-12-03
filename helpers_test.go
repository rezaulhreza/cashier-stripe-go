package cashier_test

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"

	cashier "github.com/rezaulhreza/cashier-stripe-go"
)

// recordedRequest is one request that the fake server saw. Form comes from the
// body for POST and from the query for other methods.
type recordedRequest struct {
	Method, Path string
	RequestURI   string
	RawQuery     string
	Body         string
	Form         url.Values
	Header       http.Header
}

type route struct {
	status int
	body   string
}

// fakeStripe is a test double for the Stripe API. It answers only the routes
// that a test registers with on, and it fails the test for any other request.
type fakeStripe struct {
	t      *testing.T
	server *httptest.Server

	mu     sync.Mutex
	routes map[string]route
	seen   []recordedRequest
}

func newFakeStripe(t *testing.T) *fakeStripe {
	t.Helper()
	f := &fakeStripe{t: t, routes: make(map[string]route)}
	f.server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakeStripe) serve(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		f.t.Errorf("read request body: %v", err)
	}
	form, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		f.t.Errorf("parse query %q: %v", r.URL.RawQuery, err)
	}
	if r.Method == http.MethodPost {
		if form, err = url.ParseQuery(string(raw)); err != nil {
			f.t.Errorf("parse body %q: %v", raw, err)
		}
	}

	f.mu.Lock()
	f.seen = append(f.seen, recordedRequest{
		Method:     r.Method,
		Path:       r.URL.EscapedPath(),
		RequestURI: r.RequestURI,
		RawQuery:   r.URL.RawQuery,
		Body:       string(raw),
		Form:       form,
		Header:     r.Header.Clone(),
	})
	rt, ok := f.routes[r.Method+" "+r.URL.EscapedPath()]
	f.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	if !ok {
		f.t.Errorf("unexpected request %s %s", r.Method, r.URL.EscapedPath())
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"error":{"type":"invalid_request_error","message":"No route is registered for this request"}}`)
		return
	}
	w.WriteHeader(rt.status)
	_, _ = io.WriteString(w, rt.body)
}

// on registers the response for a method and an escaped path without a query.
func (f *fakeStripe) on(method, path string, status int, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.routes[method+" "+path] = route{status: status, body: body}
}

// requests returns the requests seen so far, in arrival order.
func (f *fakeStripe) requests() []recordedRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]recordedRequest(nil), f.seen...)
}

func (f *fakeStripe) url() string { return f.server.URL }

func customerJSON(id string) string {
	return fmt.Sprintf(`{"id": %q, "object": "customer"}`, id)
}

type user struct {
	ID    int64
	Name  string
	Email string
	cashier.Billable
}

func (u *user) BillableKey() any    { return u.ID }
func (u *user) StripeName() string  { return u.Name }
func (u *user) StripeEmail() string { return u.Email }
