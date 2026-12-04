package cashiertest

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/stripe/stripe-go/v87"
)

// AddPrice adds a monthly recurring price with the given ID to the fake, so
// that subscriptions can use it. unitAmount is in the smallest currency unit.
func (f *FakeStripe) AddPrice(id, product string, unitAmount int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.prices[id] = map[string]any{
		"id": id, "object": "price", "product": product, "active": true, "currency": "usd",
		"unit_amount": unitAmount, "type": "recurring",
		"recurring": map[string]any{"interval": "month", "interval_count": 1, "usage_type": "licensed"},
	}
}

// AddMeteredPrice adds a metered price that bills the usage of a billing
// meter, and the meter itself with eventName.
func (f *FakeStripe) AddMeteredPrice(id, product, meterID, eventName string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.prices[id] = map[string]any{
		"id": id, "object": "price", "product": product, "active": true, "currency": "usd", "type": "recurring",
		"recurring": map[string]any{"interval": "month", "interval_count": 1, "usage_type": "metered", "meter": meterID},
	}
	f.meters[meterID] = map[string]any{"id": meterID, "object": "billing.meter", "event_name": eventName, "status": "active"}
}

// Subscription returns a copy of the subscription with the given ID, and
// false when the fake has no such subscription.
func (f *FakeStripe) Subscription(id string) (*stripe.Subscription, bool) {
	f.mu.Lock()
	obj, ok := f.subscriptions[id]
	var data []byte
	var err error
	if ok {
		data, err = json.Marshal(f.subscriptionView(obj))
	}
	f.mu.Unlock()
	if !ok || err != nil {
		return nil, false
	}
	var s stripe.Subscription
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, false
	}
	return &s, true
}

func (f *FakeStripe) price(id string) (map[string]any, error) {
	p, ok := f.prices[id]
	if !ok {
		return nil, notFound("price", id)
	}
	return p, nil
}

func (f *FakeStripe) meter(id string) (any, error) {
	m, ok := f.meters[id]
	if !ok {
		return nil, notFound("billing meter", id)
	}
	return m, nil
}

// createSubscription creates an active subscription, or a trialing one when
// trial_end is in the future.
func (f *FakeStripe) createSubscription(p map[string]any) (any, error) {
	customerID, _ := p["customer"].(string)
	if customerID == "" {
		return nil, missingParam("customer")
	}
	if _, err := f.customer(customerID); err != nil {
		return nil, err
	}
	f.subscriptionSeq++
	now := time.Now()
	s := map[string]any{
		"id": fmt.Sprintf("sub_fake_%d", f.subscriptionSeq), "object": "subscription", "customer": customerID,
		"created": now.Unix(), "livemode": false, "cancel_at_period_end": false, "status": "active",
		"billing_mode": map[string]any{"type": "classic"}, "metadata": map[string]any{},
		"collection_method": "charge_automatically", "discounts": []string{},
	}
	var items []map[string]any
	for _, raw := range indexed(p["items"]) {
		item, err := f.newItem(s["id"].(string), raw)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	if len(items) == 0 {
		return nil, missingParam("items")
	}
	if err := f.setSubscriptionDiscounts(s, p); err != nil {
		return nil, err
	}
	f.subItems[s["id"].(string)] = items
	f.applySubscription(s, p)
	f.subscriptions[s["id"].(string)] = s
	f.subscriptionInvoice(s)
	return f.expandSubscription(f.subscriptionView(s), p), nil
}

func (f *FakeStripe) newItem(subscriptionID string, raw map[string]any) (map[string]any, error) {
	priceID, _ := raw["price"].(string)
	if priceID == "" {
		return nil, missingParam("price")
	}
	price, err := f.price(priceID)
	if err != nil {
		return nil, err
	}
	f.itemSeq++
	now := time.Now()
	item := map[string]any{
		"id": fmt.Sprintf("si_fake_%d", f.itemSeq), "object": "subscription_item", "subscription": subscriptionID,
		"price": price, "created": now.Unix(), "metadata": map[string]any{},
		"current_period_start": now.Unix(), "current_period_end": now.AddDate(0, 1, 0).Unix(),
	}
	if !isMeteredPrice(price) {
		item["quantity"] = quantityOf(raw, 1)
	}
	return item, nil
}

// applySubscription copies the parameters that the fake keeps onto s.
func (f *FakeStripe) applySubscription(s, p map[string]any) {
	now := time.Now().Unix()
	if v, ok := p["trial_end"].(string); ok {
		if v == "now" {
			delete(s, "trial_end")
		} else if end, err := strconv.ParseInt(v, 10, 64); err == nil && end > now {
			s["trial_end"] = end
		}
	}
	if v, ok := p["cancel_at_period_end"].(string); ok {
		s["cancel_at_period_end"] = v == "true"
		if v == "true" {
			s["cancel_at"] = f.periodEnd(s["id"].(string))
		} else {
			delete(s, "cancel_at")
		}
	}
	if v, ok := p["cancel_at"].(string); ok {
		if at, err := strconv.ParseInt(v, 10, 64); err == nil {
			s["cancel_at"] = at
		}
	}
	if md, ok := p["metadata"].(map[string]any); ok {
		s["metadata"] = mergeMetadata(asMap(s["metadata"]), md)
	}
	for _, k := range []string{"collection_method", "description"} {
		if v, ok := p[k].(string); ok {
			s[k] = v
		}
	}
	if end, ok := s["trial_end"].(int64); ok && end > now {
		s["status"] = "trialing"
	} else if s["status"] == "trialing" {
		s["status"] = "active"
	}
}

func (f *FakeStripe) periodEnd(subscriptionID string) int64 {
	var end int64
	for _, item := range f.subItems[subscriptionID] {
		end = max(end, item["current_period_end"].(int64))
	}
	return end
}

func (f *FakeStripe) subscription(id string) (map[string]any, error) {
	s, ok := f.subscriptions[id]
	if !ok {
		return nil, notFound("subscription", id)
	}
	return s, nil
}

func (f *FakeStripe) getSubscription(id string, p map[string]any) (any, error) {
	s, err := f.subscription(id)
	if err != nil {
		return nil, err
	}
	return f.expandSubscription(f.subscriptionView(s), p), nil
}

// setSubscriptionDiscounts replaces the subscription's discounts when the
// request sends "discounts".
func (f *FakeStripe) setSubscriptionDiscounts(s, p map[string]any) error {
	if _, ok := p["discounts"]; !ok {
		return nil
	}
	ids, err := f.newDiscounts(p["discounts"], map[string]any{"subscription": s["id"], "customer": s["customer"]})
	if err != nil {
		return err
	}
	s["discounts"] = append([]string{}, ids...)
	return nil
}

// expandSubscription expands latest_invoice, with its payments when the
// request asks for latest_invoice.payments, and the discounts.
func (f *FakeStripe) expandSubscription(view, p map[string]any) map[string]any {
	expand := expandList(p)
	f.expandDiscounts(view, expand)
	if !slices.ContainsFunc(expand, func(e string) bool { return e == "latest_invoice" || strings.HasPrefix(e, "latest_invoice.") }) {
		return view
	}
	if inv, ok := f.invoices[stringParam(view, "latest_invoice")]; ok {
		var invoiceExpand map[string]any
		if slices.Contains(expand, "latest_invoice.payments") {
			invoiceExpand = map[string]any{"expand": map[string]any{"0": "payments"}}
		}
		view["latest_invoice"] = f.invoiceView(inv, invoiceExpand)
	}
	return view
}

// updateSubscription applies items (new, changed and deleted) and the other
// kept parameters.
func (f *FakeStripe) updateSubscription(id string, p map[string]any) (any, error) {
	s, err := f.subscription(id)
	if err != nil {
		return nil, err
	}
	if s["status"] == "canceled" {
		return nil, apiError(http.StatusBadRequest, stripe.ErrorTypeInvalidRequest, "", "A canceled subscription can only update its cancellation_details and metadata.")
	}
	items := slices.Clone(f.subItems[id])
	for _, raw := range indexed(p["items"]) {
		itemID, _ := raw["id"].(string)
		if itemID == "" {
			item, err := f.newItem(id, raw)
			if err != nil {
				return nil, err
			}
			items = append(items, item)
			continue
		}
		i := slices.IndexFunc(items, func(it map[string]any) bool { return it["id"] == itemID })
		if i < 0 {
			return nil, notFound("subscription item", itemID)
		}
		if raw["deleted"] == "true" {
			items = slices.Delete(items, i, i+1)
			continue
		}
		if err := f.changeItem(items[i], raw); err != nil {
			return nil, err
		}
	}
	if len(items) == 0 {
		return nil, apiError(http.StatusBadRequest, stripe.ErrorTypeInvalidRequest, "", "A subscription needs at least one item.")
	}
	if err := f.setSubscriptionDiscounts(s, p); err != nil {
		return nil, err
	}
	f.subItems[id] = items
	f.applySubscription(s, p)
	return f.expandSubscription(f.subscriptionView(s), p), nil
}

func (f *FakeStripe) changeItem(item, raw map[string]any) error {
	if priceID, _ := raw["price"].(string); priceID != "" {
		price, err := f.price(priceID)
		if err != nil {
			return err
		}
		item["price"] = price
	}
	if isMeteredPrice(item["price"].(map[string]any)) {
		delete(item, "quantity")
	} else if _, ok := raw["quantity"]; ok {
		item["quantity"] = quantityOf(raw, 1)
	} else if _, ok := item["quantity"]; !ok {
		item["quantity"] = int64(1)
	}
	return nil
}

func (f *FakeStripe) cancelSubscription(id string) (any, error) {
	s, err := f.subscription(id)
	if err != nil {
		return nil, err
	}
	s["status"] = "canceled"
	s["canceled_at"] = time.Now().Unix()
	s["ended_at"] = time.Now().Unix()
	return f.subscriptionView(s), nil
}

func (f *FakeStripe) createSubscriptionItem(p map[string]any) (any, error) {
	subID, _ := p["subscription"].(string)
	if subID == "" {
		return nil, missingParam("subscription")
	}
	if _, err := f.subscription(subID); err != nil {
		return nil, err
	}
	item, err := f.newItem(subID, p)
	if err != nil {
		return nil, err
	}
	f.subItems[subID] = append(f.subItems[subID], item)
	return item, nil
}

func (f *FakeStripe) findItem(id string) (string, int, error) {
	for subID, items := range f.subItems {
		if i := slices.IndexFunc(items, func(it map[string]any) bool { return it["id"] == id }); i >= 0 {
			return subID, i, nil
		}
	}
	return "", 0, notFound("subscription item", id)
}

func (f *FakeStripe) subscriptionItem(id string, method string, p map[string]any) (any, error) {
	subID, i, err := f.findItem(id)
	if err != nil {
		return nil, err
	}
	item := f.subItems[subID][i]
	switch method {
	case http.MethodPost:
		if err := f.changeItem(item, p); err != nil {
			return nil, err
		}
	case http.MethodDelete:
		if len(f.subItems[subID]) == 1 {
			return nil, apiError(http.StatusBadRequest, stripe.ErrorTypeInvalidRequest, "", "A subscription needs at least one item.")
		}
		f.subItems[subID] = slices.Delete(f.subItems[subID], i, i+1)
		return map[string]any{"id": id, "object": "subscription_item", "deleted": true}, nil
	}
	return item, nil
}

// subscriptionView returns s with its items, as Stripe sends it.
func (f *FakeStripe) subscriptionView(s map[string]any) map[string]any {
	out := maps.Clone(s)
	id := s["id"].(string)
	data := make([]any, len(f.subItems[id]))
	for i, item := range f.subItems[id] {
		data[i] = item
	}
	out["items"] = map[string]any{"object": "list", "data": data, "has_more": false}
	return out
}

func isMeteredPrice(price map[string]any) bool {
	r, _ := price["recurring"].(map[string]any)
	return r != nil && r["usage_type"] == "metered"
}

// indexed returns the members of a parameter sent as a[0], a[1] and so on,
// in index order. Members that are not maps are skipped.
func indexed(v any) []map[string]any {
	m, _ := v.(map[string]any)
	keys := make([]int, 0, len(m))
	for k := range m {
		if i, err := strconv.Atoi(k); err == nil {
			keys = append(keys, i)
		}
	}
	slices.Sort(keys)
	out := make([]map[string]any, 0, len(keys))
	for _, i := range keys {
		if item, ok := m[strconv.Itoa(i)].(map[string]any); ok {
			out = append(out, item)
		}
	}
	return out
}

func quantityOf(p map[string]any, fallback int64) int64 {
	if s, ok := p["quantity"].(string); ok {
		if q, err := strconv.ParseInt(s, 10, 64); err == nil {
			return q
		}
	}
	return fallback
}
