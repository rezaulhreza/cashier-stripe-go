package cashier

// Proration and payment behaviours that Stripe accepts.
const (
	// ProrationCreateProrations credits and charges for the time left in the
	// period when a subscription changes. This is the default.
	ProrationCreateProrations = "create_prorations"
	// ProrationNone makes no proration.
	ProrationNone = "none"
	// ProrationAlwaysInvoice prorates and invoices the customer at once.
	ProrationAlwaysInvoice = "always_invoice"

	// PaymentDefaultIncomplete leaves a subscription incomplete when its
	// payment needs the customer's action. This is the default.
	PaymentDefaultIncomplete = "default_incomplete"
	// PaymentAllowIncomplete creates or changes the subscription even when
	// the payment fails.
	PaymentAllowIncomplete = "allow_incomplete"
	// PaymentPendingIfIncomplete applies a change only after its payment
	// succeeds.
	PaymentPendingIfIncomplete = "pending_if_incomplete"
	// PaymentErrorIfIncomplete makes Stripe reject the change when its
	// payment fails.
	PaymentErrorIfIncomplete = "error_if_incomplete"
)

// behaviour holds the proration and payment settings of a builder, a
// subscription or an item. The zero value holds the defaults.
type behaviour struct {
	proration   string
	payment     string
	skipConfirm bool
	confirmOpts Options
}

func (b *behaviour) prorationBehavior() string {
	if b.proration == "" {
		return ProrationCreateProrations
	}
	return b.proration
}

func (b *behaviour) paymentBehavior() string {
	if b.payment == "" {
		return PaymentDefaultIncomplete
	}
	return b.payment
}

// NoProrate creates the new subscription without proration.
func (b *SubscriptionBuilder) NoProrate() *SubscriptionBuilder { b.proration = ProrationNone; return b }

// Prorate creates the new subscription with proration. This is
// the default.
func (b *SubscriptionBuilder) Prorate() *SubscriptionBuilder {
	b.proration = ProrationCreateProrations
	return b
}

// AlwaysInvoice prorates the new subscription and invoices
// the customer at once.
func (b *SubscriptionBuilder) AlwaysInvoice() *SubscriptionBuilder {
	b.proration = ProrationAlwaysInvoice
	return b
}

// SetProrationBehavior sets the proration behaviour by its Stripe name, such
// as [ProrationNone].
func (b *SubscriptionBuilder) SetProrationBehavior(behavior string) *SubscriptionBuilder {
	b.proration = behavior
	return b
}

// ProrationBehavior returns the proration behaviour that the next change uses.
func (b *SubscriptionBuilder) ProrationBehavior() string { return b.prorationBehavior() }

// DefaultIncomplete leaves the subscription incomplete when a payment needs the
// customer's action. This is the default.
func (b *SubscriptionBuilder) DefaultIncomplete() *SubscriptionBuilder {
	b.payment = PaymentDefaultIncomplete
	return b
}

// AllowPaymentFailures creates the new subscription even when
// its payment fails.
func (b *SubscriptionBuilder) AllowPaymentFailures() *SubscriptionBuilder {
	b.payment = PaymentAllowIncomplete
	return b
}

// PendingIfPaymentFails creates the new subscription only
// after its payment succeeds.
func (b *SubscriptionBuilder) PendingIfPaymentFails() *SubscriptionBuilder {
	b.payment = PaymentPendingIfIncomplete
	return b
}

// ErrorIfPaymentFails makes Stripe reject the new subscription
// when its payment fails.
func (b *SubscriptionBuilder) ErrorIfPaymentFails() *SubscriptionBuilder {
	b.payment = PaymentErrorIfIncomplete
	return b
}

// SetPaymentBehavior sets the payment behaviour by its Stripe name, such as
// [PaymentAllowIncomplete].
func (b *SubscriptionBuilder) SetPaymentBehavior(behavior string) *SubscriptionBuilder {
	b.payment = behavior
	return b
}

// PaymentBehavior returns the payment behaviour that the next change uses.
func (b *SubscriptionBuilder) PaymentBehavior() string { return b.paymentBehavior() }

// IgnoreIncompletePayments makes the next change return without an
// [*IncompletePaymentError] when its payment is incomplete.
func (b *SubscriptionBuilder) IgnoreIncompletePayments() *SubscriptionBuilder {
	b.skipConfirm = true
	return b
}

// WithPaymentConfirmationOptions sets the options that the next change sends
// when it confirms an incomplete payment.
func (b *SubscriptionBuilder) WithPaymentConfirmationOptions(opts Options) *SubscriptionBuilder {
	b.confirmOpts = opts
	return b
}

// NoProrate makes the following changes to the subscription without proration.
func (s *Subscription) NoProrate() *Subscription { s.proration = ProrationNone; return s }

// Prorate makes the following changes to the subscription with proration. This is
// the default.
func (s *Subscription) Prorate() *Subscription { s.proration = ProrationCreateProrations; return s }

// AlwaysInvoice prorates the following changes to the subscription and invoices
// the customer at once.
func (s *Subscription) AlwaysInvoice() *Subscription { s.proration = ProrationAlwaysInvoice; return s }

// SetProrationBehavior sets the proration behaviour by its Stripe name, such
// as [ProrationNone].
func (s *Subscription) SetProrationBehavior(behavior string) *Subscription {
	s.proration = behavior
	return s
}

// ProrationBehavior returns the proration behaviour that the next change uses.
func (s *Subscription) ProrationBehavior() string { return s.prorationBehavior() }

// DefaultIncomplete leaves the subscription incomplete when a payment needs the
// customer's action. This is the default.
func (s *Subscription) DefaultIncomplete() *Subscription {
	s.payment = PaymentDefaultIncomplete
	return s
}

// AllowPaymentFailures applies the following changes to the subscription even when
// their payment fails.
func (s *Subscription) AllowPaymentFailures() *Subscription {
	s.payment = PaymentAllowIncomplete
	return s
}

// PendingIfPaymentFails applies the following changes to the subscription only
// after their payment succeeds.
func (s *Subscription) PendingIfPaymentFails() *Subscription {
	s.payment = PaymentPendingIfIncomplete
	return s
}

// ErrorIfPaymentFails makes Stripe reject the following changes to the subscription
// when their payment fails.
func (s *Subscription) ErrorIfPaymentFails() *Subscription {
	s.payment = PaymentErrorIfIncomplete
	return s
}

// SetPaymentBehavior sets the payment behaviour by its Stripe name, such as
// [PaymentAllowIncomplete].
func (s *Subscription) SetPaymentBehavior(behavior string) *Subscription {
	s.payment = behavior
	return s
}

// PaymentBehavior returns the payment behaviour that the next change uses.
func (s *Subscription) PaymentBehavior() string { return s.paymentBehavior() }

// IgnoreIncompletePayments makes the next change return without an
// [*IncompletePaymentError] when its payment is incomplete.
func (s *Subscription) IgnoreIncompletePayments() *Subscription { s.skipConfirm = true; return s }

// WithPaymentConfirmationOptions sets the options that the next change sends
// when it confirms an incomplete payment.
func (s *Subscription) WithPaymentConfirmationOptions(opts Options) *Subscription {
	s.confirmOpts = opts
	return s
}

// NoProrate makes the following changes to the item without proration.
func (i *SubscriptionItem) NoProrate() *SubscriptionItem { i.proration = ProrationNone; return i }

// Prorate makes the following changes to the item with proration. This is
// the default.
func (i *SubscriptionItem) Prorate() *SubscriptionItem {
	i.proration = ProrationCreateProrations
	return i
}

// AlwaysInvoice prorates the following changes to the item and invoices
// the customer at once.
func (i *SubscriptionItem) AlwaysInvoice() *SubscriptionItem {
	i.proration = ProrationAlwaysInvoice
	return i
}

// SetProrationBehavior sets the proration behaviour by its Stripe name, such
// as [ProrationNone].
func (i *SubscriptionItem) SetProrationBehavior(behavior string) *SubscriptionItem {
	i.proration = behavior
	return i
}

// ProrationBehavior returns the proration behaviour that the next change uses.
func (i *SubscriptionItem) ProrationBehavior() string { return i.prorationBehavior() }

// DefaultIncomplete keeps the item's change when its payment needs the
// customer's action, and the subscription waits for the payment. This is the
// default.
func (i *SubscriptionItem) DefaultIncomplete() *SubscriptionItem {
	i.payment = PaymentDefaultIncomplete
	return i
}

// AllowPaymentFailures applies the following changes to the item even when
// their payment fails.
func (i *SubscriptionItem) AllowPaymentFailures() *SubscriptionItem {
	i.payment = PaymentAllowIncomplete
	return i
}

// PendingIfPaymentFails applies the following changes to the item only
// after their payment succeeds.
func (i *SubscriptionItem) PendingIfPaymentFails() *SubscriptionItem {
	i.payment = PaymentPendingIfIncomplete
	return i
}

// ErrorIfPaymentFails makes Stripe reject the following changes to the item
// when their payment fails.
func (i *SubscriptionItem) ErrorIfPaymentFails() *SubscriptionItem {
	i.payment = PaymentErrorIfIncomplete
	return i
}

// SetPaymentBehavior sets the payment behaviour by its Stripe name, such as
// [PaymentAllowIncomplete].
func (i *SubscriptionItem) SetPaymentBehavior(behavior string) *SubscriptionItem {
	i.payment = behavior
	return i
}

// PaymentBehavior returns the payment behaviour that the next change uses.
func (i *SubscriptionItem) PaymentBehavior() string { return i.paymentBehavior() }

// IgnoreIncompletePayments makes the next change return without an
// [*IncompletePaymentError] when its payment is incomplete.
func (i *SubscriptionItem) IgnoreIncompletePayments() *SubscriptionItem {
	i.skipConfirm = true
	return i
}

// WithPaymentConfirmationOptions sets the options that the next change sends
// when it confirms an incomplete payment.
func (i *SubscriptionItem) WithPaymentConfirmationOptions(opts Options) *SubscriptionItem {
	i.confirmOpts = opts
	return i
}
