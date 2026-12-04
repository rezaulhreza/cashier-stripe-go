package cashiertest

import (
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/stripe/stripe-go/v87"
)

// testCards maps the name in a Stripe test payment method ID, such as
// pm_card_mastercard, to its card brand and last four digits.
var testCards = map[string][2]string{
	"visa":       {"visa", "4242"},
	"mastercard": {"mastercard", "4444"},
	"amex":       {"amex", "8431"},
}

// paymentMethod returns the payment method with id. Every ID that starts with
// "pm_" exists: pm_card_mastercard and pm_card_amex are cards of that brand,
// and every other ID is a Visa card ending in 4242, as Stripe's test payment
// method IDs are.
func (f *FakeStripe) paymentMethod(id string) (map[string]any, error) {
	if pm, ok := f.paymentMethods[id]; ok {
		return pm, nil
	}
	if !strings.HasPrefix(id, "pm_") || len(id) < 4 {
		return nil, notFound("payment method", id)
	}
	card, ok := testCards[strings.TrimPrefix(id, "pm_card_")]
	if !ok {
		card = testCards["visa"]
	}
	pm := map[string]any{
		"id": id, "object": "payment_method", "type": "card", "customer": nil, "livemode": false,
		"created": time.Now().Unix(),
		"card":    map[string]any{"brand": card[0], "last4": card[1], "exp_month": 12, "exp_year": time.Now().Year() + 5},
	}
	f.paymentMethods[id] = pm
	return pm, nil
}

func (f *FakeStripe) attachPaymentMethod(id string, p map[string]any) (any, error) {
	pm, err := f.paymentMethod(id)
	if err != nil {
		return nil, err
	}
	customerID, _ := p["customer"].(string)
	if customerID == "" {
		return nil, missingParam("customer")
	}
	if _, err := f.customer(customerID); err != nil {
		return nil, err
	}
	if pm["customer"] != customerID {
		f.attachSeq++
		f.attachOrder[id] = f.attachSeq
	}
	pm["customer"] = customerID
	return pm, nil
}

// detachPaymentMethod detaches the payment method. Like Stripe, it removes it
// as the customer's default.
func (f *FakeStripe) detachPaymentMethod(id string) (any, error) {
	pm, err := f.paymentMethod(id)
	if err != nil {
		return nil, err
	}
	customerID, _ := pm["customer"].(string)
	if customerID == "" {
		return nil, invalidRequest("The payment method you provided is not attached to a customer so detachment is impossible.")
	}
	if c, ok := f.customers[customerID]; ok {
		if settings, _ := c["invoice_settings"].(map[string]any); settings["default_payment_method"] == id {
			delete(settings, "default_payment_method")
		}
	}
	pm["customer"] = nil
	delete(f.attachOrder, id)
	return pm, nil
}

// listPaymentMethods lists a customer's payment methods, the last attached
// first.
func (f *FakeStripe) listPaymentMethods(p map[string]any) (any, error) {
	customerID, _ := p["customer"].(string)
	if customerID == "" {
		return nil, missingParam("customer")
	}
	if _, err := f.customer(customerID); err != nil {
		return nil, err
	}
	typ, _ := p["type"].(string)
	var data []map[string]any
	for _, pm := range f.paymentMethods {
		if pm["customer"] == customerID && (typ == "" || pm["type"] == typ) {
			data = append(data, pm)
		}
	}
	slices.SortFunc(data, func(a, b map[string]any) int {
		return f.attachOrder[b["id"].(string)] - f.attachOrder[a["id"].(string)]
	})
	return list(limitOf(p, data)), nil
}

func (f *FakeStripe) createSetupIntent(p map[string]any) (any, error) {
	if err := checkPaymentMethodTypes(p); err != nil {
		return nil, err
	}
	f.setupIntentSeq++
	id := fmt.Sprintf("seti_fake_%d", f.setupIntentSeq)
	si := map[string]any{
		"id": id, "object": "setup_intent", "created": time.Now().Unix(), "livemode": false,
		"client_secret": id + "_secret_fake", "status": "requires_payment_method", "usage": "off_session",
		"payment_method_types": []string{"card"},
	}
	if customerID, _ := p["customer"].(string); customerID != "" {
		if _, err := f.customer(customerID); err != nil {
			return nil, err
		}
		si["customer"] = customerID
	}
	if usage, _ := p["usage"].(string); usage != "" {
		si["usage"] = usage
	}
	if md, ok := p["metadata"].(map[string]any); ok {
		si["metadata"] = md
	}
	f.setupIntents[id] = si
	return si, nil
}

func (f *FakeStripe) setupIntent(id string) (any, error) {
	si, ok := f.setupIntents[id]
	if !ok {
		return nil, notFound("setupintent", id)
	}
	return si, nil
}

// list wraps data as a Stripe list object.
func list[T any](data []T) map[string]any {
	if data == nil {
		data = []T{}
	}
	return map[string]any{"object": "list", "data": data, "has_more": false}
}

// limitOf keeps the first "limit" members of data, when the request sets a
// limit.
func limitOf[T any](p map[string]any, data []T) []T {
	if s, ok := p["limit"].(string); ok {
		if n, err := strconv.Atoi(s); err == nil && n >= 0 && n < len(data) {
			return data[:n]
		}
	}
	return data
}

// checkPaymentMethodTypes refuses the parameters that the pinned API
// version refuses: payment_method_types, and allowed_payment_method_types
// together with automatic_payment_methods, excluded_payment_method_types or
// payment_method_configuration.
func checkPaymentMethodTypes(p map[string]any) error {
	if _, ok := p["payment_method_types"]; ok {
		return invalidRequest("The `payment_method_types` parameter is no longer supported. Payment methods are now managed from your Dashboard settings.")
	}
	if _, ok := p["allowed_payment_method_types"]; !ok {
		return nil
	}
	for _, k := range []string{"automatic_payment_methods", "excluded_payment_method_types", "payment_method_configuration"} {
		if _, ok := p[k]; ok {
			e := invalidRequest("You may only specify one of these parameters: allowed_payment_method_types, " + k + ".")
			e.Param = "allowed_payment_method_types"
			return e
		}
	}
	return nil
}

// suitsCurrency reports whether the fake accepts the payment method type
// typ for currency. Types that it does not name suit every currency.
func suitsCurrency(typ, currency string) bool {
	switch typ {
	case "bancontact", "ideal", "sepa_debit":
		return currency == "eur"
	case "bacs_debit":
		return currency == "gbp"
	case "us_bank_account":
		return currency == "usd"
	}
	return true
}

// compatibleTypes keeps the types that suit currency, in their order, as
// Stripe does with allowed_payment_method_types.
func compatibleTypes(types []string, currency string) []string {
	out := []string{}
	for _, t := range types {
		if suitsCurrency(t, currency) {
			out = append(out, t)
		}
	}
	return out
}

// Test payment method IDs that make a confirmation fail, as at Stripe.
const (
	declinedPaymentMethod = "pm_card_chargeDeclined"
	threeDSPaymentMethod  = "pm_card_threeDSecure2Required"
)

// newPaymentIntent stores a payment intent for amount without confirming it.
func (f *FakeStripe) newPaymentIntent(amount int64, currency, customerID string) map[string]any {
	f.paymentSeq++
	id := fmt.Sprintf("pi_fake_%d", f.paymentSeq)
	pi := map[string]any{
		"id": id, "object": "payment_intent", "amount": amount, "currency": currency, "created": time.Now().Unix(),
		"livemode": false, "client_secret": id + "_secret_fake", "status": "requires_payment_method",
		"capture_method": "automatic", "metadata": map[string]any{}, "payment_method_types": []string{"card"},
	}
	if customerID != "" {
		pi["customer"] = customerID
	}
	f.paymentIntents[id] = pi
	return pi
}

func (f *FakeStripe) createPaymentIntent(p map[string]any) (any, error) {
	if err := checkPaymentMethodTypes(p); err != nil {
		return nil, err
	}
	amount, err := strconv.ParseInt(stringParam(p, "amount"), 10, 64)
	if err != nil {
		return nil, missingParam("amount")
	}
	currency := stringParam(p, "currency")
	if currency == "" {
		return nil, missingParam("currency")
	}
	customerID := stringParam(p, "customer")
	if customerID != "" {
		if _, err := f.customer(customerID); err != nil {
			return nil, err
		}
	}
	pi := f.newPaymentIntent(amount, strings.ToLower(currency), customerID)
	for _, k := range []string{"automatic_payment_methods", "metadata", "description", "capture_method"} {
		if v, ok := p[k]; ok {
			pi[k] = v
		}
	}
	if enabled, _ := pi["automatic_payment_methods"].(map[string]any); enabled != nil {
		pi["automatic_payment_methods"] = map[string]any{"enabled": enabled["enabled"] == "true"}
	}
	if allowed, ok := p["allowed_payment_method_types"]; ok {
		types := localeList(allowed)
		pi["allowed_payment_method_types"] = types
		pi["payment_method_types"] = compatibleTypes(types, pi["currency"].(string))
	}
	if pm := stringParam(p, "payment_method"); pm != "" {
		pi["payment_method"] = pm
		pi["status"] = "requires_confirmation"
	}
	if stringParam(p, "confirm") == "true" {
		return pi, f.confirmPaymentIntent(pi, p)
	}
	return pi, nil
}

// confirmPaymentIntent confirms pi with its payment method. A declined test
// card returns a card error and leaves the payment needing a new payment
// method; a 3D Secure test card leaves it needing the customer's action.
func (f *FakeStripe) confirmPaymentIntent(pi, p map[string]any) error {
	if pm := stringParam(p, "payment_method"); pm != "" {
		pi["payment_method"] = pm
	}
	pm, _ := pi["payment_method"].(string)
	if pm == "" {
		return missingParam("payment_method")
	}
	if _, err := f.paymentMethod(pm); err != nil {
		return err
	}
	switch pm {
	case declinedPaymentMethod:
		pi["status"] = "requires_payment_method"
		e := apiError(http.StatusPaymentRequired, stripe.ErrorTypeCard, stripe.ErrorCodeCardDeclined, "Your card was declined.")
		e.PaymentIntent = &stripe.PaymentIntent{ID: pi["id"].(string)}
		return e
	case threeDSPaymentMethod:
		pi["status"] = "requires_action"
		pi["next_action"] = map[string]any{"type": "use_stripe_sdk"}
	default:
		if pi["capture_method"] == "manual" {
			pi["status"] = "requires_capture"
		} else {
			pi["status"] = "succeeded"
			pi["amount_received"] = pi["amount"]
		}
	}
	return nil
}

func (f *FakeStripe) paymentIntent(id string) (map[string]any, error) {
	pi, ok := f.paymentIntents[id]
	if !ok {
		return nil, notFound("payment_intent", id)
	}
	return pi, nil
}

// paymentIntentView returns the payment intent with its customer and payment
// method expanded when the request asks for them.
func (f *FakeStripe) paymentIntentView(id string, p map[string]any) (any, error) {
	pi, err := f.paymentIntent(id)
	if err != nil {
		return nil, err
	}
	out := maps.Clone(pi)
	for _, field := range expandList(p) {
		ref, _ := pi[field].(string)
		if ref == "" {
			continue
		}
		switch field {
		case "customer":
			if out[field], err = f.customer(ref); err != nil {
				return nil, err
			}
		case "payment_method":
			if out[field], err = f.paymentMethod(ref); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

func (f *FakeStripe) paymentIntentAction(id, action string, p map[string]any) (any, error) {
	pi, err := f.paymentIntent(id)
	if err != nil {
		return nil, err
	}
	switch action {
	case "confirm":
		if err := checkPaymentMethodTypes(p); err != nil {
			return nil, err
		}
		return pi, f.confirmPaymentIntent(pi, p)
	case "capture":
		if pi["status"] != "requires_capture" {
			return nil, invalidRequest("This PaymentIntent could not be captured because it has a status of " + pi["status"].(string) + ".")
		}
		pi["status"], pi["amount_received"] = "succeeded", pi["amount"]
	case "cancel":
		if pi["status"] == "succeeded" || pi["status"] == "canceled" {
			return nil, invalidRequest("You cannot cancel this PaymentIntent because it has a status of " + pi["status"].(string) + ".")
		}
		pi["status"] = "canceled"
	default:
		return nil, unsupported(http.MethodPost, "/v1/payment_intents/"+id+"/"+action)
	}
	return pi, nil
}

// createRefund refunds a succeeded payment intent, in full unless the
// request sets an amount.
func (f *FakeStripe) createRefund(p map[string]any) (any, error) {
	id := stringParam(p, "payment_intent")
	if id == "" {
		return nil, missingParam("payment_intent")
	}
	pi, err := f.paymentIntent(id)
	if err != nil {
		return nil, err
	}
	if pi["status"] != "succeeded" {
		return nil, invalidRequest("This PaymentIntent does not have a successful charge to refund.")
	}
	amount := pi["amount"].(int64)
	if s := stringParam(p, "amount"); s != "" {
		if amount, err = strconv.ParseInt(s, 10, 64); err != nil {
			return nil, invalidRequest("Invalid integer: " + s)
		}
	}
	f.refundSeq++
	return map[string]any{
		"id": fmt.Sprintf("re_fake_%d", f.refundSeq), "object": "refund", "amount": amount,
		"currency": pi["currency"], "payment_intent": id, "status": "succeeded", "created": time.Now().Unix(),
	}, nil
}

func stringParam(p map[string]any, key string) string {
	s, _ := p[key].(string)
	return s
}
