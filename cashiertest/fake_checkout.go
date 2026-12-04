package cashiertest

import (
	"fmt"
	"math"
	"slices"
	"time"
)

// createCheckoutSession creates an open Checkout session. A hosted session
// gets a URL and an embedded one a client secret. Like the current Stripe
// API, it takes the ui_mode values hosted_page, embedded_page and elements
// only.
func (f *FakeStripe) createCheckoutSession(p map[string]any) (any, error) {
	mode := stringParam(p, "mode")
	if !slices.Contains([]string{"payment", "subscription", "setup"}, mode) {
		return nil, missingParam("mode")
	}
	uiMode := defaultString(stringParam(p, "ui_mode"), "hosted_page")
	if !slices.Contains([]string{"hosted_page", "embedded_page", "elements"}, uiMode) {
		return nil, invalidRequest("Invalid ui_mode: must be one of hosted_page, embedded_page or elements")
	}
	customerID := stringParam(p, "customer")
	if customerID != "" {
		if _, err := f.customer(customerID); err != nil {
			return nil, err
		}
	}
	var subtotal int64
	currency := ""
	for _, raw := range indexed(p["line_items"]) {
		unit, cur, err := f.lineUnitAmount(raw)
		if err != nil {
			return nil, err
		}
		subtotal += unit * quantityOf(raw, 1)
		if currency == "" {
			currency = cur
		}
	}
	discount, err := f.checkoutDiscount(p["discounts"], subtotal)
	if err != nil {
		return nil, err
	}

	f.checkoutSeq++
	id := fmt.Sprintf("cs_fake_%d", f.checkoutSeq)
	now := time.Now()
	session := map[string]any{
		"id": id, "object": "checkout.session", "mode": mode, "ui_mode": uiMode, "status": "open",
		"payment_status": "unpaid", "created": now.Unix(), "expires_at": now.Add(24 * time.Hour).Unix(),
		"livemode": false, "amount_subtotal": subtotal, "amount_total": subtotal - discount, "currency": currency,
		"metadata": map[string]any{},
	}
	if uiMode == "hosted_page" {
		session["url"] = "https://checkout.stripe.com/c/pay/" + id
	} else {
		session["client_secret"] = id + "_secret_fake"
	}
	if customerID != "" {
		session["customer"] = customerID
	}
	if stringParam(p, "allow_promotion_codes") == "true" {
		session["allow_promotion_codes"] = true
	}
	if collection := asMap(p["tax_id_collection"]); collection != nil {
		session["tax_id_collection"] = map[string]any{"enabled": collection["enabled"] == "true"}
	}
	for _, k := range []string{"billing_address_collection", "success_url", "cancel_url", "return_url", "redirect_on_completion", "client_reference_id"} {
		if v := stringParam(p, k); v != "" {
			session[k] = v
		}
	}
	if md, ok := p["metadata"].(map[string]any); ok {
		session["metadata"] = md
	}
	f.checkoutSessions[id] = session
	return session, nil
}

// lineUnitAmount returns the unit amount and currency of a Checkout line
// item, from its price or its price_data.
func (f *FakeStripe) lineUnitAmount(item map[string]any) (int64, string, error) {
	if priceID := stringParam(item, "price"); priceID != "" {
		price, err := f.price(priceID)
		if err != nil {
			return 0, "", err
		}
		unit, _ := price["unit_amount"].(int64)
		cur, _ := price["currency"].(string)
		return unit, cur, nil
	}
	data := asMap(item["price_data"])
	if data == nil {
		return 0, "", missingParam("line_items[price]")
	}
	unit, err := amountParam(data, "unit_amount_decimal", "unit_amount")
	return unit, stringParam(data, "currency"), err
}

// checkoutDiscount returns what the session's coupons and promotion codes
// take off subtotal.
func (f *FakeStripe) checkoutDiscount(raw any, subtotal int64) (int64, error) {
	var total int64
	for _, d := range indexed(raw) {
		couponID := stringParam(d, "coupon")
		if promoID := stringParam(d, "promotion_code"); promoID != "" {
			pc, err := f.promotionCode(promoID)
			if err != nil {
				return 0, err
			}
			couponID = stringParam(asMap(pc["promotion"]), "coupon")
		}
		c, err := f.coupon(couponID)
		if err != nil {
			return 0, err
		}
		if pct, ok := c["percent_off"].(float64); ok {
			total += int64(math.Round(float64(subtotal-total) * pct / 100))
		} else if amount, ok := c["amount_off"].(int64); ok {
			total += min(amount, subtotal-total)
		}
	}
	return total, nil
}

func (f *FakeStripe) checkoutSession(id string) (any, error) {
	s, ok := f.checkoutSessions[id]
	if !ok {
		return nil, notFound("checkout.session", id)
	}
	return s, nil
}
