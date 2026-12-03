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
