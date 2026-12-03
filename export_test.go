package cashier

import (
	"context"

	"github.com/stripe/stripe-go/v87"
)

// Call exposes the unexported call method to external tests.
func Call[M BillableModel](c *Cashier[M], ctx context.Context, method, path string, params Options, v stripe.LastResponseSetter, opts ...RequestOption) error {
	return c.call(ctx, method, path, params, v, opts...)
}
