package cashier

import (
	"context"
	"time"

	"github.com/stripe/stripe-go/v87"
)

// Call exposes the unexported call method to external tests.
func Call[M BillableModel](c *Cashier[M], ctx context.Context, method, path string, params Options, v stripe.LastResponseSetter, opts ...RequestOption) error {
	return c.call(ctx, method, path, params, v, opts...)
}

// SetClock makes the webhook age check of c use now instead of time.Now.
func SetClock[M BillableModel](c *Cashier[M], now func() time.Time) {
	c.now = now
}

// NewInvoice wraps inv as an invoice of cu's customer.
func NewInvoice[M BillableModel](cu *Customer[M], inv *stripe.Invoice) (*Invoice, error) {
	return cu.account().newInvoice(inv, nil)
}

// NewInvoiceLineItem wraps li as a line of inv.
func NewInvoiceLineItem(inv *Invoice, li *stripe.InvoiceLineItem) *InvoiceLineItem {
	return &InvoiceLineItem{LineItem: li, inv: inv}
}

// NewBalanceTransaction wraps tx as a balance transaction of cu's customer.
func NewBalanceTransaction[M BillableModel](cu *Customer[M], tx *stripe.CustomerBalanceTransaction) (*CustomerBalanceTransaction, error) {
	return cu.account().newBalanceTransaction(tx)
}

// CheckRedirect exposes the payment page's redirect check to external tests.
var CheckRedirect = checkRedirect
