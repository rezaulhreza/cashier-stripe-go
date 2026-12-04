package cashiertest

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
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
