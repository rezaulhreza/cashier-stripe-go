package cashiertest

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// createBalanceTransaction adds amount to the customer's balance. A negative
// amount is a credit.
func (f *FakeStripe) createBalanceTransaction(customerID string, p map[string]any) (any, error) {
	c, err := f.customer(customerID)
	if err != nil {
		return nil, err
	}
	amount, err := strconv.ParseInt(stringParam(p, "amount"), 10, 64)
	if err != nil {
		return nil, missingParam("amount")
	}
	currency := strings.ToLower(stringParam(p, "currency"))
	if currency == "" {
		return nil, missingParam("currency")
	}
	tx := f.addBalanceTransaction(c, amount, currency, "adjustment", stringParam(p, "description"), "")
	if md, ok := p["metadata"].(map[string]any); ok {
		tx["metadata"] = md
	}
	return tx, nil
}

// addBalanceTransaction changes the customer's balance by amount and records
// the change.
func (f *FakeStripe) addBalanceTransaction(c map[string]any, amount int64, currency, typ, description, invoiceID string) map[string]any {
	balance, _ := c["balance"].(int64)
	balance += amount
	c["balance"] = balance
	if _, ok := c["currency"]; !ok {
		c["currency"] = currency
	}
	f.balanceTxSeq++
	tx := map[string]any{
		"id": fmt.Sprintf("cbtxn_fake_%d", f.balanceTxSeq), "object": "customer_balance_transaction",
		"amount": amount, "currency": currency, "customer": c["id"], "ending_balance": balance, "type": typ,
		"created": time.Now().Unix(), "livemode": false, "metadata": map[string]any{}, "invoice": nil,
	}
	if description != "" {
		tx["description"] = description
	}
	if invoiceID != "" {
		tx["invoice"] = invoiceID
	}
	id := c["id"].(string)
	f.balanceTxs[id] = append([]map[string]any{tx}, f.balanceTxs[id]...)
	return tx
}

func (f *FakeStripe) listBalanceTransactions(customerID string, p map[string]any) (any, error) {
	if _, err := f.customer(customerID); err != nil {
		return nil, err
	}
	return list(limitOf(p, f.balanceTxs[customerID])), nil
}
