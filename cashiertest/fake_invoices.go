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

// createInvoiceItem stores an invoice item. Its amount comes from "amount",
// from "unit_amount_decimal" and "quantity", from "price_data", or from
// "pricing[price]" and "quantity". Without "invoice" it waits for the
// customer's next invoice.
func (f *FakeStripe) createInvoiceItem(p map[string]any) (any, error) {
	customerID := stringParam(p, "customer")
	if customerID == "" {
		return nil, missingParam("customer")
	}
	c, err := f.customer(customerID)
	if err != nil {
		return nil, err
	}
	quantity := quantityOf(p, 1)
	currency := strings.ToLower(stringParam(p, "currency"))
	pricing := map[string]any{"type": "price_details"}
	var unit int64
	switch {
	case p["pricing"] != nil:
		priceID := stringParam(asMap(p["pricing"]), "price")
		price, err := f.price(priceID)
		if err != nil {
			return nil, err
		}
		unit, _ = price["unit_amount"].(int64)
		currency = price["currency"].(string)
		pricing["price_details"] = map[string]any{"price": priceID, "product": price["product"]}
	case p["price_data"] != nil:
		data := asMap(p["price_data"])
		if unit, err = amountParam(data, "unit_amount_decimal", "unit_amount"); err != nil {
			return nil, err
		}
		if cur := strings.ToLower(stringParam(data, "currency")); cur != "" {
			currency = cur
		}
		f.inlinePriceSeq++
		priceID := fmt.Sprintf("price_fake_inline_%d", f.inlinePriceSeq)
		price := map[string]any{
			"id": priceID, "object": "price", "product": stringParam(data, "product"), "active": false,
			"currency": currency, "unit_amount": unit, "type": "one_time",
			"tax_behavior": defaultString(stringParam(data, "tax_behavior"), "unspecified"),
		}
		f.prices[priceID] = price
		pricing["price_details"] = map[string]any{"price": priceID, "product": price["product"]}
	case p["unit_amount_decimal"] != nil:
		if unit, err = amountParam(p, "unit_amount_decimal"); err != nil {
			return nil, err
		}
	default:
		if unit, err = amountParam(p, "amount"); err != nil {
			return nil, err
		}
		quantity = 1
	}
	if currency == "" {
		currency = customerCurrency(c)
	}
	pricing["unit_amount_decimal"] = strconv.FormatInt(unit, 10)

	f.invoiceItemSeq++
	now := time.Now().Unix()
	item := map[string]any{
		"id": fmt.Sprintf("ii_fake_%d", f.invoiceItemSeq), "object": "invoiceitem", "customer": customerID,
		"currency": currency, "amount": unit * quantity, "quantity": quantity, "pricing": pricing,
		"description": stringParam(p, "description"), "date": now, "livemode": false, "proration": false,
		"period": map[string]any{"start": now, "end": now}, "invoice": nil, "metadata": map[string]any{},
	}
	if md, ok := p["metadata"].(map[string]any); ok {
		item["metadata"] = md
	}
	if invoiceID := stringParam(p, "invoice"); invoiceID != "" {
		inv, err := f.invoice(invoiceID)
		if err != nil {
			return nil, err
		}
		if inv["status"] != "draft" {
			return nil, invalidRequest("You can only add invoice items to draft invoices.")
		}
		item["invoice"] = invoiceID
		f.invoiceLines[invoiceID] = append(f.invoiceLines[invoiceID], f.itemLine(invoiceID, item))
		f.totals(inv)
	}
	f.invoiceItems = append(f.invoiceItems, item)
	return item, nil
}

// itemLine returns the invoice line for an invoice item.
func (f *FakeStripe) itemLine(invoiceID string, item map[string]any) map[string]any {
	f.lineSeq++
	return map[string]any{
		"id": fmt.Sprintf("il_fake_%d", f.lineSeq), "object": "line_item", "invoice": invoiceID,
		"amount": item["amount"], "subtotal": item["amount"], "currency": item["currency"],
		"description": item["description"], "quantity": item["quantity"], "pricing": item["pricing"],
		"period": item["period"], "taxes": []any{}, "discounts": []any{}, "metadata": map[string]any{},
		"parent": map[string]any{"type": "invoice_item_details", "invoice_item_details": map[string]any{
			"invoice_item": item["id"], "proration": false,
		}},
	}
}

// subscriptionLines returns the invoice lines for the items of a
// subscription. While the subscription is on trial every line is free, and
// a metered item bills no usage.
func (f *FakeStripe) subscriptionLines(invoiceID string, sub map[string]any, items []map[string]any) []map[string]any {
	trialing := sub["status"] == "trialing"
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		price := item["price"].(map[string]any)
		unit, _ := price["unit_amount"].(int64)
		quantity, _ := item["quantity"].(int64)
		amount := unit * quantity
		if trialing {
			amount = 0
		}
		f.lineSeq++
		out = append(out, map[string]any{
			"id": fmt.Sprintf("il_fake_%d", f.lineSeq), "object": "line_item", "invoice": invoiceID,
			"amount": amount, "subtotal": amount, "currency": price["currency"], "quantity": quantity,
			"description": fmt.Sprintf("%d × %s", quantity, price["id"]),
			"pricing": map[string]any{
				"type": "price_details", "unit_amount_decimal": strconv.FormatInt(unit, 10),
				"price_details": map[string]any{"price": price["id"], "product": price["product"]},
			},
			"period":    map[string]any{"start": item["current_period_start"], "end": item["current_period_end"]},
			"taxes":     []any{},
			"discounts": []any{},
			"metadata":  map[string]any{},
			"parent": map[string]any{"type": "subscription_item_details", "subscription_item_details": map[string]any{
				"subscription": sub["id"], "subscription_item": item["id"], "proration": false,
			}},
		})
	}
	return out
}

// newInvoice stores a draft invoice for the customer.
func (f *FakeStripe) newInvoice(c map[string]any, currency string) map[string]any {
	f.invoiceSeq++
	id := fmt.Sprintf("in_fake_%d", f.invoiceSeq)
	inv := map[string]any{
		"id": id, "object": "invoice", "customer": c["id"], "currency": currency, "status": "draft",
		"created": time.Now().Unix(), "livemode": false, "collection_method": "charge_automatically",
		"customer_tax_exempt": c["tax_exempt"], "metadata": map[string]any{}, "auto_advance": false,
		"starting_balance": 0, "ending_balance": nil, "amount_paid": 0, "total_taxes": []any{},
		"total_discount_amounts": []any{}, "discounts": []string{}, "account_tax_ids": nil,
	}
	f.invoices[id] = inv
	f.invoiceLines[id] = nil
	return inv
}

// createInvoice creates a draft invoice. With pending_invoice_items_behavior
// "include" it takes the customer's pending invoice items.
func (f *FakeStripe) createInvoice(p map[string]any) (any, error) {
	customerID := stringParam(p, "customer")
	if customerID == "" {
		return nil, missingParam("customer")
	}
	c, err := f.customer(customerID)
	if err != nil {
		return nil, err
	}
	currency := strings.ToLower(defaultString(stringParam(p, "currency"), customerCurrency(c)))
	inv := f.newInvoice(c, currency)
	if subID := stringParam(p, "subscription"); subID != "" {
		if _, err := f.subscription(subID); err != nil {
			delete(f.invoices, inv["id"].(string))
			return nil, err
		}
		inv["parent"] = subscriptionParent(subID, nil)
	}
	f.applyInvoice(inv, p)
	if stringParam(p, "pending_invoice_items_behavior") == "include" {
		for _, item := range f.invoiceItems {
			if item["customer"] == customerID && item["invoice"] == nil {
				item["invoice"] = inv["id"]
				f.invoiceLines[inv["id"].(string)] = append(f.invoiceLines[inv["id"].(string)], f.itemLine(inv["id"].(string), item))
			}
		}
	}
	f.totals(inv)
	return f.invoiceView(inv, nil), nil
}

func subscriptionParent(subID string, metadata map[string]any) map[string]any {
	if metadata == nil {
		metadata = map[string]any{}
	}
	return map[string]any{"type": "subscription_details", "subscription_details": map[string]any{
		"subscription": subID, "metadata": metadata,
	}}
}

// applyInvoice copies the invoice parameters that the fake keeps.
func (f *FakeStripe) applyInvoice(inv, p map[string]any) {
	for _, k := range []string{"collection_method", "description"} {
		if v := stringParam(p, k); v != "" {
			inv[k] = v
		}
	}
	if md, ok := p["metadata"].(map[string]any); ok {
		inv["metadata"] = mergeMetadata(asMap(inv["metadata"]), md)
	}
	if days, err := strconv.ParseInt(stringParam(p, "days_until_due"), 10, 64); err == nil {
		inv["due_date"] = inv["created"].(int64) + days*24*60*60
	}
}

// totals sets the amounts of a draft invoice from its lines and discounts.
func (f *FakeStripe) totals(inv map[string]any) {
	var subtotal int64
	for _, line := range f.invoiceLines[inv["id"].(string)] {
		subtotal += line["amount"].(int64)
	}
	total := subtotal - f.invoiceDiscount(inv, subtotal)
	inv["subtotal"], inv["subtotal_excluding_tax"] = subtotal, subtotal
	inv["total"], inv["total_excluding_tax"] = total, total
	inv["amount_due"], inv["amount_remaining"] = total, total
}

func (f *FakeStripe) invoice(id string) (map[string]any, error) {
	inv, ok := f.invoices[id]
	if !ok {
		return nil, notFound("invoice", id)
	}
	return inv, nil
}

func (f *FakeStripe) getInvoice(id string, p map[string]any) (any, error) {
	inv, err := f.invoice(id)
	if err != nil {
		return nil, err
	}
	return f.invoiceView(inv, p), nil
}

// invoiceView returns the invoice with its lines, and with its payments when
// the request expands them.
func (f *FakeStripe) invoiceView(inv, p map[string]any) map[string]any {
	out := maps.Clone(inv)
	out["lines"] = list(f.invoiceLines[inv["id"].(string)])
	expand := expandList(p)
	if slices.Contains(expand, "payments") {
		out["payments"] = list(f.invoicePayments[inv["id"].(string)])
	}
	f.expandDiscounts(out, expand)
	return out
}

func (f *FakeStripe) updateInvoice(id string, p map[string]any) (any, error) {
	inv, err := f.invoice(id)
	if err != nil {
		return nil, err
	}
	if _, ok := p["discounts"]; ok {
		if inv["status"] != "draft" {
			return nil, invalidRequest("You can only change the discounts of a draft invoice.")
		}
		ids, err := f.newDiscounts(p["discounts"], map[string]any{"invoice": id, "customer": inv["customer"]})
		if err != nil {
			return nil, err
		}
		inv["discounts"] = append([]string{}, ids...)
	}
	f.applyInvoice(inv, p)
	if inv["status"] == "draft" {
		f.totals(inv)
	}
	return f.invoiceView(inv, p), nil
}

func (f *FakeStripe) deleteInvoice(id string) (any, error) {
	inv, err := f.invoice(id)
	if err != nil {
		return nil, err
	}
	if inv["status"] != "draft" {
		return nil, invalidRequest("You can only delete draft invoices.")
	}
	delete(f.invoices, id)
	delete(f.invoiceLines, id)
	return map[string]any{"id": id, "object": "invoice", "deleted": true}, nil
}

func (f *FakeStripe) invoiceAction(id, action string, p map[string]any) (any, error) {
	inv, err := f.invoice(id)
	if err != nil {
		return nil, err
	}
	switch action {
	case "finalize":
		if inv["status"] != "draft" {
			return nil, invalidRequest("This invoice is already finalized.")
		}
		f.finalize(inv)
	case "pay":
		if err := f.payInvoice(inv, p); err != nil {
			return nil, err
		}
	case "send":
		if inv["collection_method"] != "send_invoice" {
			return nil, invalidRequest("You can only send invoices that have a collection method of send_invoice.")
		}
		if inv["status"] == "draft" {
			f.finalize(inv)
		}
	case "void":
		if inv["status"] != "open" && inv["status"] != "uncollectible" {
			return nil, invalidRequest("You can only void open or uncollectible invoices.")
		}
		inv["status"] = "void"
	case "mark_uncollectible":
		if inv["status"] != "open" {
			return nil, invalidRequest("You can only mark open invoices as uncollectible.")
		}
		inv["status"] = "uncollectible"
	default:
		return nil, unsupported(http.MethodPost, "/v1/invoices/"+id+"/"+action)
	}
	return f.invoiceView(inv, p), nil
}

// finalize opens a draft invoice. It applies the customer's balance, and an
// invoice with nothing left to pay is paid at once.
func (f *FakeStripe) finalize(inv map[string]any) {
	c := f.customers[inv["customer"].(string)]
	balance, _ := c["balance"].(int64)
	total := inv["total"].(int64)
	due, ending := total+balance, int64(0)
	if due < 0 {
		due, ending = 0, total+balance
	}
	inv["starting_balance"], inv["ending_balance"] = balance, ending
	inv["amount_due"], inv["amount_remaining"] = due, due
	if c != nil && balance != ending {
		f.addBalanceTransaction(c, ending-balance, inv["currency"].(string), "applied_to_invoice", "", inv["id"].(string))
	}
	inv["status"] = "open"
	inv["number"] = fmt.Sprintf("FAKE-%04d", f.invoiceSeq)
	inv["status_transitions"] = map[string]any{"finalized_at": time.Now().Unix()}
	if due == 0 {
		f.markPaid(inv, 0)
	}
}

func (f *FakeStripe) markPaid(inv map[string]any, paid int64) {
	inv["status"], inv["amount_paid"], inv["amount_remaining"] = "paid", paid, 0
	transitions, _ := inv["status_transitions"].(map[string]any)
	transitions = maps.Clone(transitions)
	if transitions == nil {
		transitions = map[string]any{}
	}
	transitions["paid_at"] = time.Now().Unix()
	inv["status_transitions"] = transitions
}

// payInvoice finalises a draft and pays an open invoice with the
// "payment_method" parameter or the customer's default payment method. A
// declined or 3D Secure test card returns a card error and leaves the invoice
// open with a payment that needs the customer.
func (f *FakeStripe) payInvoice(inv, p map[string]any) error {
	switch inv["status"] {
	case "draft":
		f.finalize(inv)
	case "open":
	default:
		return invalidRequest("Invoice is already " + inv["status"].(string) + ".")
	}
	if inv["status"] == "paid" {
		return nil
	}
	pm := stringParam(p, "payment_method")
	if pm == "" {
		settings, _ := f.customers[inv["customer"].(string)]["invoice_settings"].(map[string]any)
		pm, _ = settings["default_payment_method"].(string)
	}
	if pm == "" {
		return invalidRequest("This customer has no attached payment source or default payment method.")
	}
	due := inv["amount_due"].(int64)
	pi := f.newPaymentIntent(due, inv["currency"].(string), inv["customer"].(string))
	payment := f.addInvoicePayment(inv, pi["id"].(string), due)
	err := f.confirmPaymentIntent(pi, map[string]any{"payment_method": pm})
	if pi["status"] == "requires_action" {
		e := apiError(http.StatusPaymentRequired, stripe.ErrorTypeCard, "invoice_payment_intent_requires_action",
			"This payment requires additional user action before it can be completed successfully.")
		e.PaymentIntent = &stripe.PaymentIntent{ID: pi["id"].(string)}
		err = e
	}
	if err != nil {
		return err
	}
	payment["status"], payment["amount_paid"] = "paid", due
	f.markPaid(inv, due)
	return nil
}

func (f *FakeStripe) addInvoicePayment(inv map[string]any, paymentIntent string, amount int64) map[string]any {
	f.invoicePaymentSeq++
	id := inv["id"].(string)
	payment := map[string]any{
		"id": fmt.Sprintf("inpay_fake_%d", f.invoicePaymentSeq), "object": "invoice_payment", "invoice": id,
		"amount_requested": amount, "amount_paid": nil, "currency": inv["currency"], "is_default": true,
		"status": "open", "created": time.Now().Unix(), "livemode": false,
		"payment": map[string]any{"type": "payment_intent", "payment_intent": paymentIntent},
	}
	for _, old := range f.invoicePayments[id] {
		old["is_default"] = false
	}
	f.invoicePayments[id] = append(f.invoicePayments[id], payment)
	return payment
}

// listInvoices lists invoices newest first, filtered by customer,
// subscription and status.
func (f *FakeStripe) listInvoices(p map[string]any) (any, error) {
	customerID, subID, status := stringParam(p, "customer"), stringParam(p, "subscription"), stringParam(p, "status")
	var data []map[string]any
	for _, inv := range f.invoices {
		if (customerID == "" || inv["customer"] == customerID) && (status == "" || inv["status"] == status) &&
			(subID == "" || invoiceSubscription(inv) == subID) {
			data = append(data, f.invoiceView(inv, nil))
		}
	}
	slices.SortFunc(data, func(a, b map[string]any) int { return invoiceNumber(b) - invoiceNumber(a) })
	if after := stringParam(p, "starting_after"); after != "" {
		if i := slices.IndexFunc(data, func(inv map[string]any) bool { return inv["id"] == after }); i >= 0 {
			data = data[i+1:]
		}
	}
	return list(limitOf(p, data)), nil
}

func invoiceNumber(inv map[string]any) int {
	n, _ := strconv.Atoi(strings.TrimPrefix(inv["id"].(string), "in_fake_"))
	return n
}

func invoiceSubscription(inv map[string]any) string {
	details, _ := asMap(inv["parent"])["subscription_details"].(map[string]any)
	return stringParam(details, "subscription")
}

func (f *FakeStripe) invoiceLineList(id string, p map[string]any) (any, error) {
	if _, err := f.invoice(id); err != nil {
		return nil, err
	}
	return list(limitOf(p, f.invoiceLines[id])), nil
}

// previewInvoice builds an invoice that is not stored: the subscription's
// items, changed by subscription_details[items], or else the customer's
// pending invoice items. With neither, it answers as Stripe does when there
// is nothing to invoice.
func (f *FakeStripe) previewInvoice(p map[string]any) (any, error) {
	customerID := stringParam(p, "customer")
	subID := stringParam(p, "subscription")
	var sub map[string]any
	if subID != "" {
		s, err := f.subscription(subID)
		if err != nil {
			return nil, err
		}
		sub = s
		if customerID == "" {
			customerID = s["customer"].(string)
		}
		if s["status"] == "canceled" {
			return nil, invalidRequest("No upcoming invoices for customer: " + customerID)
		}
	}
	if customerID == "" {
		return nil, missingParam("customer")
	}
	c, err := f.customer(customerID)
	if err != nil {
		return nil, err
	}

	const previewID = "upcoming_fake"
	var lines []map[string]any
	if sub != nil {
		items, err := f.previewItems(subID, asMap(asMap(p["subscription_details"])["items"]))
		if err != nil {
			return nil, err
		}
		lines = f.subscriptionLines(previewID, sub, items)
	} else {
		for _, item := range f.invoiceItems {
			if item["customer"] == customerID && item["invoice"] == nil {
				lines = append(lines, f.itemLine(previewID, item))
			}
		}
	}
	if len(lines) == 0 {
		return nil, invalidRequest("Nothing to invoice for customer")
	}
	var total int64
	for _, line := range lines {
		total += line["amount"].(int64)
		delete(line, "invoice")
	}
	inv := map[string]any{
		"object": "invoice", "customer": customerID, "currency": lines[0]["currency"], "status": "draft",
		"created": time.Now().Unix(), "livemode": false, "collection_method": "charge_automatically",
		"customer_tax_exempt": c["tax_exempt"], "subtotal": total, "total": total, "amount_due": total,
		"amount_paid": 0, "starting_balance": 0, "lines": list(lines), "total_taxes": []any{},
		"total_discount_amounts": []any{}, "discounts": []any{},
	}
	if sub != nil {
		inv["parent"] = subscriptionParent(subID, asMap(sub["metadata"]))
	}
	return inv, nil
}

// previewItems applies the item changes of a preview to a copy of the
// subscription's items.
func (f *FakeStripe) previewItems(subID string, changes map[string]any) ([]map[string]any, error) {
	items := make([]map[string]any, 0, len(f.subItems[subID]))
	for _, item := range f.subItems[subID] {
		items = append(items, maps.Clone(item))
	}
	for _, raw := range indexed(changes) {
		id := stringParam(raw, "id")
		i := slices.IndexFunc(items, func(it map[string]any) bool { return id != "" && it["id"] == id })
		switch {
		case i >= 0 && raw["deleted"] == "true":
			items = slices.Delete(items, i, i+1)
		case i >= 0:
			if err := f.changeItem(items[i], raw); err != nil {
				return nil, err
			}
		default:
			item, err := f.newItem(subID, raw)
			if err != nil {
				return nil, err
			}
			items = append(items, item)
		}
	}
	return items, nil
}

// listInvoicePayments lists the payments of one invoice, or of one payment
// intent.
func (f *FakeStripe) listInvoicePayments(p map[string]any) (any, error) {
	if id := stringParam(p, "invoice"); id != "" {
		if _, err := f.invoice(id); err != nil {
			return nil, err
		}
		return list(f.invoicePayments[id]), nil
	}
	pi := stringParam(asMap(p["payment"]), "payment_intent")
	if pi == "" {
		return nil, missingParam("invoice")
	}
	var data []map[string]any
	for _, payments := range f.invoicePayments {
		for _, payment := range payments {
			if asMap(payment["payment"])["payment_intent"] == pi {
				data = append(data, payment)
			}
		}
	}
	return list(data), nil
}

// subscriptionInvoice creates the first invoice of a new subscription and
// pays it. A subscription on trial gets an invoice of zero.
func (f *FakeStripe) subscriptionInvoice(sub map[string]any) {
	c := f.customers[sub["customer"].(string)]
	items := f.subItems[sub["id"].(string)]
	currency := "usd"
	if len(items) > 0 {
		currency, _ = items[0]["price"].(map[string]any)["currency"].(string)
	}
	inv := f.newInvoice(c, currency)
	id := inv["id"].(string)
	inv["parent"] = subscriptionParent(sub["id"].(string), asMap(sub["metadata"]))
	inv["billing_reason"] = "subscription_create"
	f.invoiceLines[id] = f.subscriptionLines(id, sub, items)
	f.totals(inv)
	f.finalize(inv)
	if inv["status"] == "open" {
		due := inv["amount_due"].(int64)
		pi := f.newPaymentIntent(due, currency, c["id"].(string))
		pi["status"], pi["amount_received"] = "succeeded", due
		payment := f.addInvoicePayment(inv, pi["id"].(string), due)
		payment["status"], payment["amount_paid"] = "paid", due
		f.markPaid(inv, due)
	}
	sub["latest_invoice"] = id
}

func customerCurrency(c map[string]any) string {
	if cur, _ := c["currency"].(string); cur != "" {
		return cur
	}
	return "usd"
}

func amountParam(p map[string]any, keys ...string) (int64, error) {
	for _, k := range keys {
		s := stringParam(p, k)
		if s == "" {
			continue
		}
		if i := strings.IndexByte(s, '.'); i >= 0 {
			s = s[:i]
		}
		v, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return 0, invalidRequest("Invalid integer: " + s)
		}
		return v, nil
	}
	return 0, missingParam(keys[0])
}

func asMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func defaultString(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}

// expandList returns the values of expand[0], expand[1] and so on.
func expandList(p map[string]any) []string {
	return localeList(p["expand"])
}

// mergeMetadata returns old with the sent keys set, as Stripe merges
// metadata. A key sent with an empty value is removed.
func mergeMetadata(old, sent map[string]any) map[string]any {
	merged := maps.Clone(old)
	if merged == nil {
		merged = map[string]any{}
	}
	for k, v := range sent {
		if v == "" {
			delete(merged, k)
		} else {
			merged[k] = v
		}
	}
	return merged
}
