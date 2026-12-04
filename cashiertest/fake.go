package cashiertest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/stripe/stripe-go/v87"
)

// ErrUnsupportedRequest reports a request that [FakeStripe] does not answer:
// an endpoint that it does not implement, or a call that does not go through
// CallRaw. The error text names the HTTP method and the path.
var ErrUnsupportedRequest = errors.New("cashiertest: unsupported request")

// Request is one call that a [FakeStripe] received. Params holds the decoded
// request parameters, with nested keys as Stripe reads them, such as
// "metadata[plan]". It holds plain data and is not safe for concurrent writes;
// [FakeStripe.Requests] returns copies.
type Request struct {
	Method, Path string
	Params       url.Values
}

// FakeStripe is an in-process Stripe API for tests. Pass the result of
// [FakeStripe.Backends] as Config.Backends, or build the client with [New], and
// your tests never call Stripe. It keeps its objects in memory and is safe for
// concurrent use.
//
// The fake answers the endpoints that the library's customer, billing
// portal, tax ID, payment method, charge, subscription, invoice, discount,
// balance, usage and Checkout methods, the payment page and
// [cashier.CreateWebhookEndpoint] use. Any other
// request returns [ErrUnsupportedRequest]. Customer IDs are cus_fake_1,
// cus_fake_2 and so on; tax IDs are txi_fake_<n>, setup intents
// seti_fake_<n>, payment intents pi_fake_<n>, refunds re_fake_<n>,
// subscriptions sub_fake_<n>, items si_fake_<n>, invoices in_fake_<n>,
// invoice items ii_fake_<n>, discounts di_fake_<n>, Checkout sessions
// cs_fake_<n> and webhook endpoints we_fake_<n>.
//
// Add prices with [FakeStripe.AddPrice] or [FakeStripe.AddMeteredPrice]
// before a subscription uses them. Every payment method ID that starts with
// "pm_" exists: pm_card_mastercard and pm_card_amex are cards of that brand,
// and any other is a Visa card ending in 4242. Unlike Stripe, attaching
// keeps the ID. Payment methods list in the reverse order of attaching, and
// detaching the default payment method removes it as the default. A setup
// intent stays "requires_payment_method".
//
// A payment intent that is confirmed succeeds, or waits for capture with
// capture_method "manual". Two test payment methods behave as at Stripe:
// pm_card_chargeDeclined returns a declined-card error and leaves the payment
// needing a new payment method, and pm_card_threeDSecure2Required leaves it
// needing the customer's action. A refund needs a succeeded payment intent.
// Subscriptions never need a payment: one is "trialing" while its trial_end
// is in the future and "active" otherwise.
//
// Invoices start as drafts. Finalising applies the customer's balance and
// marks an invoice with nothing due as paid. Paying charges the
// "payment_method" parameter or the customer's default payment method, with
// the same test cards as payment intents. A new subscription gets a first
// invoice that is paid at once, for zero while on trial. A preview holds the
// subscription's items, changed by subscription_details[items], or else the
// customer's pending invoice items. The fake calculates no tax and no
// prorations.
//
// Add coupons with [FakeStripe.AddPercentCoupon] or
// [FakeStripe.AddAmountCoupon], and promotion codes with
// [FakeStripe.AddPromotionCode]. Discounts on subscriptions and draft
// invoices replace the earlier ones; on an invoice they lower the total, on a
// subscription they change no invoice. Discounts come as IDs unless the
// request expands them.
//
// Balance transactions change the customer's balance, and finalising an
// invoice applies the balance and records the change as an
// "applied_to_invoice" transaction.
//
// Meter events are kept for the meters that [FakeStripe.AddMeteredPrice]
// adds. An event summary is one sum of a customer's events from start_time
// up to end_time; value_grouping_window has no effect.
//
// A Checkout session stays open; nothing completes it. A hosted session has
// a URL and an embedded one a client secret. Its amount_total is the line
// items less the discounts, without tax. Like the current Stripe API, it
// takes the ui_mode values hosted_page, embedded_page and elements only.
//
// A customer read expands invoice_settings.default_payment_method, and a
// payment intent read expands customer and payment_method, when the request
// asks for it. A payment intent accepts the "card" payment method type unless
// the request sets allowed_payment_method_types; then it accepts the allowed
// types that suit its currency (ideal, sepa_debit and bancontact need eur,
// bacs_debit gbp, us_bank_account usd). Like the current Stripe API, a
// payment or setup intent refuses payment_method_types, and refuses
// allowed_payment_method_types together with automatic_payment_methods,
// excluded_payment_method_types or payment_method_configuration.
//
// A webhook endpoint is created enabled, with the signing secret
// whsec_fake_<n> in the create response only; an update with "disabled"
// turns it off or on.
//
// A customer stores these parameters: name, email, phone, description, address,
// metadata, preferred_locales, tax_exempt and invoice_settings. The fake records every other
// parameter in [FakeStripe.Requests] but does not store it. Objects hold only
// the fields that the request set, plus id, object, created and livemode. A
// customer's tax IDs list newest first. A tax ID gets a country only when its
// type is eu_vat.
type FakeStripe struct {
	mu                 sync.Mutex
	customers          map[string]map[string]any
	taxIDs             map[string][]map[string]any
	prices             map[string]map[string]any
	meters             map[string]map[string]any
	paymentMethods     map[string]map[string]any
	subscriptions      map[string]map[string]any
	subItems           map[string][]map[string]any
	setupIntents       map[string]map[string]any
	attachOrder        map[string]int
	paymentIntents     map[string]map[string]any
	invoices           map[string]map[string]any
	invoiceLines       map[string][]map[string]any
	invoiceItems       []map[string]any
	invoicePayments    map[string][]map[string]any
	coupons            map[string]map[string]any
	promotionCodes     map[string]map[string]any
	discounts          map[string]map[string]any
	balanceTxs         map[string][]map[string]any
	meterEvents        []map[string]any
	checkoutSessions   map[string]map[string]any
	webhookEndpoints   map[string]map[string]any
	customerSeq        int
	taxIDSeq           int
	sessionSeq         int
	subscriptionSeq    int
	itemSeq            int
	setupIntentSeq     int
	attachSeq          int
	paymentSeq         int
	refundSeq          int
	inlinePriceSeq     int
	invoiceItemSeq     int
	invoiceSeq         int
	lineSeq            int
	invoicePaymentSeq  int
	discountSeq        int
	balanceTxSeq       int
	meterEventSeq      int
	checkoutSeq        int
	webhookEndpointSeq int
	requests           []Request
}

var _ stripe.Backend = (*FakeStripe)(nil)

// NewFakeStripe returns a fake with no objects.
func NewFakeStripe() *FakeStripe {
	return &FakeStripe{
		customers:        make(map[string]map[string]any),
		taxIDs:           make(map[string][]map[string]any),
		prices:           make(map[string]map[string]any),
		meters:           make(map[string]map[string]any),
		paymentMethods:   make(map[string]map[string]any),
		subscriptions:    make(map[string]map[string]any),
		subItems:         make(map[string][]map[string]any),
		setupIntents:     make(map[string]map[string]any),
		attachOrder:      make(map[string]int),
		paymentIntents:   make(map[string]map[string]any),
		invoices:         make(map[string]map[string]any),
		invoiceLines:     make(map[string][]map[string]any),
		invoicePayments:  make(map[string][]map[string]any),
		coupons:          make(map[string]map[string]any),
		promotionCodes:   make(map[string]map[string]any),
		discounts:        make(map[string]map[string]any),
		balanceTxs:       make(map[string][]map[string]any),
		checkoutSessions: make(map[string]map[string]any),
		webhookEndpoints: make(map[string]map[string]any),
	}
}

// Backends returns stripe-go backends for Config.Backends. The API backend is
// the fake. The Connect, Uploads and MeterEvents backends return
// [ErrUnsupportedRequest] for every call.
func (f *FakeStripe) Backends() *stripe.Backends {
	other := unsupportedBackend{}
	return &stripe.Backends{API: f, Connect: other, Uploads: other, MeterEvents: other}
}

// Requests returns every call that the fake received, in arrival order. The
// result is a copy.
func (f *FakeStripe) Requests() []Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]Request, len(f.requests))
	for i, r := range f.requests {
		out[i] = Request{Method: r.Method, Path: r.Path, Params: cloneValues(r.Params)}
	}
	return out
}

// Customer returns a copy of the customer with the given ID, and false when
// the fake has no such customer.
func (f *FakeStripe) Customer(id string) (*stripe.Customer, bool) {
	f.mu.Lock()
	obj, ok := f.customers[id]
	var data []byte
	var err error
	if ok {
		data, err = json.Marshal(obj)
	}
	f.mu.Unlock()
	if !ok || err != nil {
		return nil, false
	}
	var c stripe.Customer
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, false
	}
	return &c, true
}

// Call returns [ErrUnsupportedRequest]. The fake answers requests that arrive
// through CallRaw, as the library sends them.
func (f *FakeStripe) Call(method, path, _ string, _ stripe.ParamsContainer, _ stripe.LastResponseSetter) error {
	return unsupported(method, path)
}

// CallStreaming returns [ErrUnsupportedRequest].
func (f *FakeStripe) CallStreaming(method, path, _ string, _ stripe.ParamsContainer, _ stripe.StreamingLastResponseSetter) error {
	return unsupported(method, path)
}

// CallMultipart returns [ErrUnsupportedRequest].
func (f *FakeStripe) CallMultipart(method, path, _, _ string, _ *bytes.Buffer, _ *stripe.Params, _ stripe.LastResponseSetter) error {
	return unsupported(method, path)
}

// SetMaxNetworkRetries does nothing, because the fake never retries.
func (f *FakeStripe) SetMaxNetworkRetries(int64) {}

// CallRaw answers one request. body holds the form-encoded parameters for
// every method. It returns the error of a context that is already done, before
// it records or answers the request.
func (f *FakeStripe) CallRaw(method, path, _ string, body []byte, sp *stripe.Params, v stripe.LastResponseSetter) error {
	if sp != nil && sp.Context != nil {
		if err := sp.Context.Err(); err != nil {
			return err
		}
	}
	params, err := url.ParseQuery(string(body))

	f.mu.Lock()
	f.requests = append(f.requests, Request{Method: method, Path: path, Params: cloneValues(params)})
	var data []byte
	if err != nil {
		err = apiError(http.StatusBadRequest, stripe.ErrorTypeInvalidRequest, "", "The request body is not valid form data.")
	} else if out, rerr := f.route(method, path, nested(params)); rerr != nil {
		err = rerr
	} else {
		data, err = json.Marshal(out)
	}
	f.mu.Unlock()

	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, v); err != nil {
		return fmt.Errorf("cashiertest: decode the response to %s %s: %w", method, path, err)
	}
	return nil
}

// route dispatches one request. The caller holds f.mu.
func (f *FakeStripe) route(method, path string, p map[string]any) (any, error) {
	seg, ok := segments(path)
	if !ok || len(seg) < 2 || seg[0] != "v1" {
		return nil, unsupported(method, path)
	}
	switch {
	case method == http.MethodPost && len(seg) == 2 && seg[1] == "customers":
		return f.createCustomer(p), nil
	case seg[1] == "customers" && len(seg) == 3 && method == http.MethodGet:
		return f.customerView(seg[2], p)
	case seg[1] == "customers" && len(seg) == 3 && method == http.MethodPost:
		return f.updateCustomer(seg[2], p)
	case seg[1] == "customers" && len(seg) == 4 && seg[3] == "balance_transactions" && method == http.MethodPost:
		return f.createBalanceTransaction(seg[2], p)
	case seg[1] == "customers" && len(seg) == 4 && seg[3] == "balance_transactions" && method == http.MethodGet:
		return f.listBalanceTransactions(seg[2], p)
	case seg[1] == "customers" && len(seg) == 4 && seg[3] == "tax_ids" && method == http.MethodPost:
		return f.createTaxID(seg[2], p)
	case seg[1] == "customers" && len(seg) == 4 && seg[3] == "tax_ids" && method == http.MethodGet:
		return f.listTaxIDs(seg[2])
	case seg[1] == "customers" && len(seg) == 5 && seg[3] == "tax_ids" && method == http.MethodGet:
		return f.taxID(seg[2], seg[4])
	case seg[1] == "customers" && len(seg) == 5 && seg[3] == "tax_ids" && method == http.MethodDelete:
		return f.deleteTaxID(seg[2], seg[4])
	case seg[1] == "checkout" && len(seg) == 3 && seg[2] == "sessions" && method == http.MethodPost:
		return f.createCheckoutSession(p)
	case seg[1] == "checkout" && len(seg) == 4 && seg[2] == "sessions" && method == http.MethodGet:
		return f.checkoutSession(seg[3])
	case seg[1] == "billing_portal" && len(seg) == 3 && seg[2] == "sessions" && method == http.MethodPost:
		return f.createPortalSession(p)
	case seg[1] == "prices" && len(seg) == 3 && method == http.MethodGet:
		return f.price(seg[2])
	case seg[1] == "billing" && len(seg) == 4 && seg[2] == "meters" && method == http.MethodGet:
		return f.meter(seg[3])
	case seg[1] == "billing" && len(seg) == 3 && seg[2] == "meters" && method == http.MethodGet:
		return f.listMeters(p)
	case seg[1] == "billing" && len(seg) == 5 && seg[2] == "meters" && seg[4] == "event_summaries" && method == http.MethodGet:
		return f.meterEventSummaries(seg[3], p)
	case seg[1] == "billing" && len(seg) == 3 && seg[2] == "meter_events" && method == http.MethodPost:
		return f.createMeterEvent(p)
	case seg[1] == "payment_methods" && len(seg) == 3 && method == http.MethodGet:
		return f.paymentMethod(seg[2])
	case seg[1] == "payment_methods" && len(seg) == 4 && seg[3] == "attach" && method == http.MethodPost:
		return f.attachPaymentMethod(seg[2], p)
	case seg[1] == "payment_methods" && len(seg) == 4 && seg[3] == "detach" && method == http.MethodPost:
		return f.detachPaymentMethod(seg[2])
	case seg[1] == "payment_methods" && len(seg) == 2 && method == http.MethodGet:
		return f.listPaymentMethods(p)
	case seg[1] == "setup_intents" && len(seg) == 2 && method == http.MethodPost:
		return f.createSetupIntent(p)
	case seg[1] == "setup_intents" && len(seg) == 3 && method == http.MethodGet:
		return f.setupIntent(seg[2])
	case seg[1] == "payment_intents" && len(seg) == 2 && method == http.MethodPost:
		return f.createPaymentIntent(p)
	case seg[1] == "payment_intents" && len(seg) == 3 && method == http.MethodGet:
		return f.paymentIntentView(seg[2], p)
	case seg[1] == "payment_intents" && len(seg) == 4 && method == http.MethodPost:
		return f.paymentIntentAction(seg[2], seg[3], p)
	case seg[1] == "webhook_endpoints" && len(seg) == 2 && method == http.MethodPost:
		return f.createWebhookEndpoint(p)
	case seg[1] == "webhook_endpoints" && len(seg) == 3 && method == http.MethodPost:
		return f.updateWebhookEndpoint(seg[2], p)
	case seg[1] == "refunds" && len(seg) == 2 && method == http.MethodPost:
		return f.createRefund(p)
	case seg[1] == "invoiceitems" && len(seg) == 2 && method == http.MethodPost:
		return f.createInvoiceItem(p)
	case seg[1] == "invoice_payments" && len(seg) == 2 && method == http.MethodGet:
		return f.listInvoicePayments(p)
	case seg[1] == "invoices":
		return f.routeInvoices(method, seg[2:], p)
	case seg[1] == "coupons" && len(seg) == 3 && method == http.MethodGet:
		return f.coupon(seg[2])
	case seg[1] == "promotion_codes" && len(seg) == 2 && method == http.MethodGet:
		return f.listPromotionCodes(p)
	case seg[1] == "promotion_codes" && len(seg) == 3 && method == http.MethodGet:
		return f.promotionCode(seg[2])
	case seg[1] == "subscriptions" && len(seg) == 2 && method == http.MethodPost:
		return f.createSubscription(p)
	case seg[1] == "subscriptions" && len(seg) == 3 && method == http.MethodGet:
		return f.getSubscription(seg[2], p)
	case seg[1] == "subscriptions" && len(seg) == 3 && method == http.MethodPost:
		return f.updateSubscription(seg[2], p)
	case seg[1] == "subscriptions" && len(seg) == 3 && method == http.MethodDelete:
		return f.cancelSubscription(seg[2])
	case seg[1] == "subscription_items" && len(seg) == 2 && method == http.MethodPost:
		return f.createSubscriptionItem(p)
	case seg[1] == "subscription_items" && len(seg) == 3:
		return f.subscriptionItem(seg[2], method, p)
	}
	return nil, unsupported(method, path)
}

func (f *FakeStripe) routeInvoices(method string, seg []string, p map[string]any) (any, error) {
	switch {
	case len(seg) == 0 && method == http.MethodPost:
		return f.createInvoice(p)
	case len(seg) == 0 && method == http.MethodGet:
		return f.listInvoices(p)
	case len(seg) == 1 && seg[0] == "create_preview" && method == http.MethodPost:
		return f.previewInvoice(p)
	case len(seg) == 1 && method == http.MethodGet:
		return f.getInvoice(seg[0], p)
	case len(seg) == 1 && method == http.MethodPost:
		return f.updateInvoice(seg[0], p)
	case len(seg) == 1 && method == http.MethodDelete:
		return f.deleteInvoice(seg[0])
	case len(seg) == 2 && seg[1] == "lines" && method == http.MethodGet:
		return f.invoiceLineList(seg[0], p)
	case len(seg) == 2 && method == http.MethodPost:
		return f.invoiceAction(seg[0], seg[1], p)
	}
	return nil, unsupported(method, "/v1/invoices/"+strings.Join(seg, "/"))
}

func (f *FakeStripe) createCustomer(p map[string]any) any {
	f.customerSeq++
	c := map[string]any{
		"id":         fmt.Sprintf("cus_fake_%d", f.customerSeq),
		"object":     "customer",
		"created":    time.Now().Unix(),
		"livemode":   false,
		"tax_exempt": "none",
		"balance":    int64(0),
	}
	applyCustomer(c, p)
	f.customers[c["id"].(string)] = c
	return c
}

func (f *FakeStripe) customer(id string) (map[string]any, error) {
	c, ok := f.customers[id]
	if !ok {
		return nil, notFound("customer", id)
	}
	return c, nil
}

// customerView returns the customer with invoice_settings.default_payment_method
// expanded when the request asks for it.
func (f *FakeStripe) customerView(id string, p map[string]any) (any, error) {
	c, err := f.customer(id)
	if err != nil {
		return nil, err
	}
	expand, _ := p["expand"].(map[string]any)
	for _, v := range expand {
		if v != "invoice_settings.default_payment_method" {
			continue
		}
		settings, _ := c["invoice_settings"].(map[string]any)
		pmID, _ := settings["default_payment_method"].(string)
		if pmID == "" {
			continue
		}
		pm, err := f.paymentMethod(pmID)
		if err != nil {
			return nil, err
		}
		out := maps.Clone(c)
		expanded := maps.Clone(settings)
		expanded["default_payment_method"] = pm
		out["invoice_settings"] = expanded
		return out, nil
	}
	return c, nil
}

func (f *FakeStripe) updateCustomer(id string, p map[string]any) (any, error) {
	c, err := f.customer(id)
	if err != nil {
		return nil, err
	}
	applyCustomer(c, p)
	return c, nil
}

// createTaxID stores a tax ID at the front of the customer's list. Like Stripe,
// it requires type and value, and it derives the country only for eu_vat.
func (f *FakeStripe) createTaxID(customerID string, p map[string]any) (any, error) {
	if _, err := f.customer(customerID); err != nil {
		return nil, err
	}
	typ, _ := p["type"].(string)
	value, _ := p["value"].(string)
	switch {
	case typ == "":
		return nil, missingParam("type")
	case value == "":
		return nil, missingParam("value")
	}
	f.taxIDSeq++
	t := map[string]any{
		"id":       fmt.Sprintf("txi_fake_%d", f.taxIDSeq),
		"object":   "tax_id",
		"created":  time.Now().Unix(),
		"customer": customerID,
		"livemode": false,
		"type":     typ,
		"value":    value,
	}
	if typ == "eu_vat" && len(value) >= 2 {
		t["country"] = value[:2]
	}
	f.taxIDs[customerID] = slices.Insert(f.taxIDs[customerID], 0, t)
	return t, nil
}

func (f *FakeStripe) listTaxIDs(customerID string) (any, error) {
	if _, err := f.customer(customerID); err != nil {
		return nil, err
	}
	data := f.taxIDs[customerID]
	if data == nil {
		data = []map[string]any{}
	}
	return map[string]any{"object": "list", "data": data, "has_more": false}, nil
}

func (f *FakeStripe) taxID(customerID, id string) (any, error) {
	if _, err := f.customer(customerID); err != nil {
		return nil, err
	}
	for _, t := range f.taxIDs[customerID] {
		if t["id"] == id {
			return t, nil
		}
	}
	return nil, notFound("tax ID", id)
}

func (f *FakeStripe) deleteTaxID(customerID, id string) (any, error) {
	if _, err := f.customer(customerID); err != nil {
		return nil, err
	}
	ids := f.taxIDs[customerID]
	for i, t := range ids {
		if t["id"] == id {
			f.taxIDs[customerID] = slices.Delete(ids, i, i+1)
			return map[string]any{"id": id, "object": "tax_id", "deleted": true}, nil
		}
	}
	return nil, notFound("tax ID", id)
}

func (f *FakeStripe) createPortalSession(p map[string]any) (any, error) {
	customerID, _ := p["customer"].(string)
	if customerID == "" {
		return nil, missingParam("customer")
	}
	if _, err := f.customer(customerID); err != nil {
		return nil, err
	}
	f.sessionSeq++
	s := map[string]any{
		"id":       fmt.Sprintf("bps_fake_%d", f.sessionSeq),
		"object":   "billing_portal.session",
		"created":  time.Now().Unix(),
		"customer": customerID,
		"livemode": false,
		"url":      fmt.Sprintf("https://billing.stripe.com/p/session/fake_%d", f.sessionSeq),
	}
	if returnURL, _ := p["return_url"].(string); returnURL != "" {
		s["return_url"] = returnURL
	}
	return s, nil
}

// isCustomerField reports whether the fake stores the customer parameter k.
func isCustomerField(k string) bool {
	switch k {
	case "name", "email", "phone", "description", "address", "metadata", "preferred_locales", "tax_exempt", "invoice_settings":
		return true
	}
	return false
}

// applyCustomer copies the sent customer fields into c. A field sent with an
// empty value is removed, except that an empty tax_exempt resets to "none".
// Metadata and address merge key by key, and an empty key is removed;
// preferred_locales is replaced.
func applyCustomer(c, p map[string]any) {
	for k, sent := range p {
		if !isCustomerField(k) {
			continue
		}
		switch {
		case k == "tax_exempt" && sent == "":
			c[k] = "none"
		case k == "preferred_locales":
			if locales := localeList(sent); len(locales) > 0 {
				c[k] = locales
			} else {
				delete(c, k)
			}
		case sent == "":
			delete(c, k)
		default:
			sub, isMap := sent.(map[string]any)
			if !isMap {
				c[k] = sent
				continue
			}
			merged, _ := c[k].(map[string]any)
			if merged == nil {
				merged = make(map[string]any)
			}
			for name, val := range sub {
				if val == "" {
					delete(merged, name)
				} else {
					merged[name] = val
				}
			}
			if len(merged) == 0 {
				delete(c, k)
			} else {
				c[k] = merged
			}
		}
	}
}

// localeList reads the values of preferred_locales[0], [1] and so on, in
// index order.
func localeList(v any) []string {
	m, _ := v.(map[string]any)
	byIndex := make(map[int]string, len(m))
	for k, val := range m {
		if i, err := strconv.Atoi(k); err == nil {
			s, _ := val.(string)
			byIndex[i] = s
		}
	}
	indexes := make([]int, 0, len(byIndex))
	for i := range byIndex {
		indexes = append(indexes, i)
	}
	slices.Sort(indexes)
	out := make([]string, 0, len(indexes))
	for _, i := range indexes {
		out = append(out, byIndex[i])
	}
	return out
}

// nested turns bracket keys such as address[line1] into nested maps. Every
// leaf is the first value of its key.
func nested(values url.Values) map[string]any {
	out := make(map[string]any, len(values))
	for key, vals := range values {
		if len(vals) == 0 {
			continue
		}
		path := []string{key}
		if i := strings.IndexByte(key, '['); i > 0 && strings.HasSuffix(key, "]") {
			path = append([]string{key[:i]}, strings.Split(key[i+1:len(key)-1], "][")...)
		}
		m := out
		for _, name := range path[:len(path)-1] {
			next, ok := m[name].(map[string]any)
			if !ok {
				next = make(map[string]any)
				m[name] = next
			}
			m = next
		}
		m[path[len(path)-1]] = vals[0]
	}
	return out
}

// segments splits a request path into its decoded segments. It reports false
// when a segment has an invalid percent escape.
func segments(path string) ([]string, bool) {
	parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
	for i, p := range parts {
		s, err := url.PathUnescape(p)
		if err != nil {
			return nil, false
		}
		parts[i] = s
	}
	return parts, true
}

func cloneValues(v url.Values) url.Values {
	out := make(url.Values, len(v))
	for k, vals := range v {
		out[k] = slices.Clone(vals)
	}
	return out
}

func unsupported(method, path string) error {
	return fmt.Errorf("%w: %s %s", ErrUnsupportedRequest, method, path)
}

func notFound(kind, id string) *stripe.Error {
	e := apiError(http.StatusNotFound, stripe.ErrorTypeInvalidRequest, stripe.ErrorCodeResourceMissing, fmt.Sprintf("No such %s: '%s'", kind, id))
	e.Param = "id"
	return e
}

func missingParam(name string) *stripe.Error {
	e := apiError(http.StatusBadRequest, stripe.ErrorTypeInvalidRequest, stripe.ErrorCodeParameterMissing, fmt.Sprintf("Missing required param: %s.", name))
	e.Param = name
	return e
}

func apiError(status int, typ stripe.ErrorType, code stripe.ErrorCode, msg string) *stripe.Error {
	return &stripe.Error{HTTPStatusCode: status, Type: typ, Code: code, Msg: msg}
}

// unsupportedBackend stands in for the Connect, Uploads and MeterEvents
// backends. The fake answers none of their calls.
type unsupportedBackend struct{}

var _ stripe.Backend = unsupportedBackend{}

func (unsupportedBackend) Call(method, path, _ string, _ stripe.ParamsContainer, _ stripe.LastResponseSetter) error {
	return unsupported(method, path)
}

func (unsupportedBackend) CallStreaming(method, path, _ string, _ stripe.ParamsContainer, _ stripe.StreamingLastResponseSetter) error {
	return unsupported(method, path)
}

func (unsupportedBackend) CallRaw(method, path, _ string, _ []byte, _ *stripe.Params, _ stripe.LastResponseSetter) error {
	return unsupported(method, path)
}

func (unsupportedBackend) CallMultipart(method, path, _, _ string, _ *bytes.Buffer, _ *stripe.Params, _ stripe.LastResponseSetter) error {
	return unsupported(method, path)
}

func (unsupportedBackend) SetMaxNetworkRetries(int64) {}

func invalidRequest(msg string) *stripe.Error {
	return apiError(http.StatusBadRequest, stripe.ErrorTypeInvalidRequest, "", msg)
}
