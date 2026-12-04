package cashiertest

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"time"
)

// AddPercentCoupon adds a coupon that takes percentOff percent off. duration
// is "once", "repeating" (for three months) or "forever".
func (f *FakeStripe) AddPercentCoupon(id string, percentOff float64, duration string) {
	f.addCoupon(id, duration, map[string]any{"percent_off": percentOff})
}

// AddAmountCoupon adds a coupon that takes amountOff, in the smallest unit of
// currency, off. duration is "once", "repeating" (for three months) or
// "forever".
func (f *FakeStripe) AddAmountCoupon(id string, amountOff int64, currency, duration string) {
	f.addCoupon(id, duration, map[string]any{"amount_off": amountOff, "currency": currency})
}

func (f *FakeStripe) addCoupon(id, duration string, off map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := map[string]any{
		"id": id, "object": "coupon", "duration": duration, "valid": true, "livemode": false,
		"created": time.Now().Unix(), "metadata": map[string]any{},
	}
	if duration == "repeating" {
		c["duration_in_months"] = 3
	}
	for k, v := range off {
		c[k] = v
	}
	f.coupons[id] = c
}

// AddPromotionCode adds a promotion code that customers enter as code, for
// the coupon with couponID. An inactive code cannot be applied.
func (f *FakeStripe) AddPromotionCode(id, code, couponID string, active bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.promotionCodes[id] = map[string]any{
		"id": id, "object": "promotion_code", "code": code, "active": active, "livemode": false,
		"created": time.Now().Unix(), "metadata": map[string]any{},
		"promotion": map[string]any{"type": "coupon", "coupon": couponID},
	}
}

func (f *FakeStripe) coupon(id string) (map[string]any, error) {
	c, ok := f.coupons[id]
	if !ok {
		return nil, notFound("coupon", id)
	}
	return c, nil
}

func (f *FakeStripe) promotionCode(id string) (map[string]any, error) {
	pc, ok := f.promotionCodes[id]
	if !ok {
		return nil, notFound("promotion code", id)
	}
	return pc, nil
}

// listPromotionCodes lists promotion codes by code and active state.
func (f *FakeStripe) listPromotionCodes(p map[string]any) (any, error) {
	code, active := stringParam(p, "code"), stringParam(p, "active")
	var data []map[string]any
	for _, pc := range f.promotionCodes {
		if (code == "" || pc["code"] == code) && (active == "" || strconv.FormatBool(pc["active"].(bool)) == active) {
			data = append(data, pc)
		}
	}
	slices.SortFunc(data, func(a, b map[string]any) int { return int(b["created"].(int64) - a["created"].(int64)) })
	return list(limitOf(p, data)), nil
}

// newDiscounts turns discounts[0][coupon] and discounts[0][promotion_code]
// parameters into stored discounts, and returns their IDs.
func (f *FakeStripe) newDiscounts(raw any, owner map[string]any) ([]string, error) {
	var ids []string
	for _, d := range indexed(raw) {
		couponID, promoID := stringParam(d, "coupon"), stringParam(d, "promotion_code")
		if promoID != "" {
			pc, err := f.promotionCode(promoID)
			if err != nil {
				return nil, err
			}
			if pc["active"] != true {
				return nil, invalidRequest("This promotion code is inactive.")
			}
			couponID = stringParam(asMap(pc["promotion"]), "coupon")
		}
		c, err := f.coupon(couponID)
		if err != nil {
			return nil, err
		}
		f.discountSeq++
		start := time.Now()
		discount := map[string]any{
			"id": fmt.Sprintf("di_fake_%d", f.discountSeq), "object": "discount", "start": start.Unix(), "end": nil,
			"source": map[string]any{"type": "coupon", "coupon": couponID}, "promotion_code": nil,
		}
		if promoID != "" {
			discount["promotion_code"] = promoID
		}
		if c["duration"] == "repeating" {
			discount["end"] = start.AddDate(0, 3, 0).Unix()
		}
		for k, v := range owner {
			discount[k] = v
		}
		f.discounts[discount["id"].(string)] = discount
		ids = append(ids, discount["id"].(string))
	}
	return ids, nil
}

// expandDiscounts replaces the discount IDs in obj with the discounts when
// the request expands "discounts", with their promotion codes for
// "discounts.promotion_code".
func (f *FakeStripe) expandDiscounts(obj map[string]any, expand []string) {
	ids, _ := obj["discounts"].([]string)
	if len(ids) == 0 || !slices.ContainsFunc(expand, func(e string) bool { return e == "discounts" || e == "discounts.promotion_code" }) {
		return
	}
	out := make([]any, 0, len(ids))
	for _, id := range ids {
		d := f.discounts[id]
		if slices.Contains(expand, "discounts.promotion_code") {
			if pc, ok := f.promotionCodes[stringParam(d, "promotion_code")]; ok {
				d = cloneWith(d, "promotion_code", pc)
			}
		}
		out = append(out, d)
	}
	obj["discounts"] = out
}

// invoiceDiscount returns what the invoice's discounts take off subtotal,
// and sets total_discount_amounts.
func (f *FakeStripe) invoiceDiscount(inv map[string]any, subtotal int64) int64 {
	ids, _ := inv["discounts"].([]string)
	var amounts []any
	var total int64
	for _, id := range ids {
		c := f.coupons[stringParam(asMap(f.discounts[id]["source"]), "coupon")]
		var off int64
		if pct, ok := c["percent_off"].(float64); ok {
			off = int64(math.Round(float64(subtotal-total) * pct / 100))
		} else if amount, ok := c["amount_off"].(int64); ok {
			off = min(amount, subtotal-total)
		}
		total += off
		amounts = append(amounts, map[string]any{"amount": off, "discount": id})
	}
	if amounts == nil {
		amounts = []any{}
	}
	inv["total_discount_amounts"] = amounts
	return total
}

func cloneWith(m map[string]any, key string, value any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	out[key] = value
	return out
}
