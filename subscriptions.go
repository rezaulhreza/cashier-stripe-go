package cashier

import (
	"context"
	"fmt"
	"slices"
	"time"
)

// Subscriptions returns the subscriptions in the store that match q, attached
// to the client so their Stripe methods work. It sets q.Now to the current
// time when it is zero, and the Keep fields from the [Config].
//
// These subscriptions do not know their owner model, so changes to them send
// no tax rates from the model, and [Subscription.SyncTaxRates] returns an
// error. Load a subscription with [Customer.Subscription] when the model has
// tax rates.
func (c *Cashier[M]) Subscriptions(ctx context.Context, q SubscriptionQuery) ([]*Subscription, error) {
	return c.subscriptions(ctx, q, nil)
}

// Billables returns the billable records that match q. It sets q.Now to the
// current time when it is zero.
//
// It returns an error that wraps [ErrInvalidArgument] when q has no scope.
func (c *Cashier[M]) Billables(ctx context.Context, q BillableQuery) ([]*BillableRecord, error) {
	if q.Scope != ScopeOnGenericTrial && q.Scope != ScopeExpiredGenericTrial {
		return nil, fmt.Errorf("%w: billable query scope %d", ErrInvalidArgument, q.Scope)
	}
	if q.Now.IsZero() {
		q.Now = time.Now()
	}
	return c.store.Billables(ctx, q)
}

func (e *engine) subscriptions(ctx context.Context, q SubscriptionQuery, owner BillableModel) ([]*Subscription, error) {
	if q.Now.IsZero() {
		q.Now = time.Now()
	}
	q.KeepPastDueActive = e.cfg.KeepPastDueSubscriptionsActive
	q.KeepIncompleteActive = e.cfg.KeepIncompleteSubscriptionsActive
	subs, err := e.store.Subscriptions(ctx, q)
	if err != nil {
		return nil, err
	}
	for _, s := range subs {
		s.attach(e, owner)
	}
	return subs, nil
}

// Subscriptions returns the model's subscriptions, newest first.
func (cu *Customer[M]) Subscriptions(ctx context.Context) ([]*Subscription, error) {
	return cu.c.subscriptions(ctx, SubscriptionQuery{BillableKey: cu.model.BillableKey()}, cu.model)
}

// Subscription returns the model's newest subscription of the given type, or
// nil and no error when it has none. An empty type means
// [DefaultSubscription].
func (cu *Customer[M]) Subscription(ctx context.Context, typ string) (*Subscription, error) {
	if typ == "" {
		typ = DefaultSubscription
	}
	subs, err := cu.c.subscriptions(ctx, SubscriptionQuery{BillableKey: cu.model.BillableKey(), Type: typ}, cu.model)
	if err != nil || len(subs) == 0 {
		return nil, err
	}
	return subs[0], nil
}

// Subscribed reports whether the model has a valid subscription of the given
// type. With prices, the subscription must also have one of them. An empty
// type means [DefaultSubscription].
func (cu *Customer[M]) Subscribed(ctx context.Context, typ string, prices ...string) (bool, error) {
	sub, err := cu.Subscription(ctx, typ)
	if err != nil || sub == nil || !sub.Valid() {
		return false, err
	}
	return len(prices) == 0 || slices.ContainsFunc(prices, sub.HasPrice), nil
}

// SubscribedToProduct reports whether the model's valid subscription of the
// given type has one of products.
func (cu *Customer[M]) SubscribedToProduct(ctx context.Context, typ string, products ...string) (bool, error) {
	sub, err := cu.Subscription(ctx, typ)
	if err != nil || sub == nil || !sub.Valid() {
		return false, err
	}
	return slices.ContainsFunc(products, sub.HasProduct), nil
}

// SubscribedToPrice reports whether the model's valid subscription of the
// given type has one of prices.
func (cu *Customer[M]) SubscribedToPrice(ctx context.Context, typ string, prices ...string) (bool, error) {
	sub, err := cu.Subscription(ctx, typ)
	if err != nil || sub == nil || !sub.Valid() {
		return false, err
	}
	return slices.ContainsFunc(prices, sub.HasPrice), nil
}

// OnProduct reports whether any valid subscription of the model has product.
func (cu *Customer[M]) OnProduct(ctx context.Context, product string) (bool, error) {
	return cu.anyValid(ctx, func(s *Subscription) bool { return s.HasProduct(product) })
}

// OnPrice reports whether any valid subscription of the model has price.
func (cu *Customer[M]) OnPrice(ctx context.Context, price string) (bool, error) {
	return cu.anyValid(ctx, func(s *Subscription) bool { return s.HasPrice(price) })
}

func (cu *Customer[M]) anyValid(ctx context.Context, has func(*Subscription) bool) (bool, error) {
	subs, err := cu.Subscriptions(ctx)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(subs, func(s *Subscription) bool { return s.Valid() && has(s) }), nil
}

// OnTrial reports whether the subscription of the given type is on trial.
// With prices, the subscription must also have one of them. An empty type
// first checks the generic trial on the model, and then the
// [DefaultSubscription].
func (cu *Customer[M]) OnTrial(ctx context.Context, typ string, prices ...string) (bool, error) {
	if typ == "" && cu.OnGenericTrial() {
		return true, nil
	}
	sub, err := cu.Subscription(ctx, typ)
	if err != nil || sub == nil || !sub.OnTrial() {
		return false, err
	}
	return len(prices) == 0 || slices.ContainsFunc(prices, sub.HasPrice), nil
}

// HasExpiredTrial reports whether the trial of the subscription of the given
// type has ended. With prices, the subscription must also have one of them.
// An empty type first checks the generic trial on the model, and then the
// [DefaultSubscription].
func (cu *Customer[M]) HasExpiredTrial(ctx context.Context, typ string, prices ...string) (bool, error) {
	if typ == "" && cu.HasExpiredGenericTrial() {
		return true, nil
	}
	sub, err := cu.Subscription(ctx, typ)
	if err != nil || sub == nil || !sub.HasExpiredTrial() {
		return false, err
	}
	return len(prices) == 0 || slices.ContainsFunc(prices, sub.HasPrice), nil
}

// OnGenericTrial reports whether the model's own trial_ends_at is in the
// future. This trial needs no subscription; set it when the model signs up.
func (cu *Customer[M]) OnGenericTrial() bool {
	f := cu.model.BillableFields()
	return f != nil && f.TrialEndsAt != nil && f.TrialEndsAt.After(time.Now())
}

// HasExpiredGenericTrial reports whether the model's own trial_ends_at is in
// the past.
func (cu *Customer[M]) HasExpiredGenericTrial() bool {
	f := cu.model.BillableFields()
	return f != nil && f.TrialEndsAt != nil && f.TrialEndsAt.Before(time.Now())
}

// TrialEndsAt returns the end of the trial of the subscription of the given
// type. An empty type returns the generic trial end while that trial runs,
// and otherwise the end for the [DefaultSubscription]. Without a
// subscription, it returns the generic trial end, which may be nil.
func (cu *Customer[M]) TrialEndsAt(ctx context.Context, typ string) (*time.Time, error) {
	f := cu.model.BillableFields()
	var generic *time.Time
	if f != nil {
		generic = cloneTimePtr(f.TrialEndsAt)
	}
	if typ == "" && cu.OnGenericTrial() {
		return generic, nil
	}
	sub, err := cu.Subscription(ctx, typ)
	if err != nil {
		return nil, err
	}
	if sub != nil {
		return cloneTimePtr(sub.TrialEndsAt), nil
	}
	return generic, nil
}

// SetGenericTrial stores the end of the model's generic trial, the trial that
// needs no subscription, and sets it on the model. Nil clears it.
func (cu *Customer[M]) SetGenericTrial(ctx context.Context, endsAt *time.Time) error {
	if f := cu.model.BillableFields(); f == nil {
		return cu.noStripeID()
	}
	var t *time.Time
	if endsAt != nil {
		v := endsAt.Truncate(time.Second)
		t = &v
	}
	if err := cu.c.store.SetBillableTrialEndsAt(ctx, cu.model.BillableKey(), t); err != nil {
		return err
	}
	cu.model.BillableFields().TrialEndsAt = t
	return nil
}

// HasIncompletePayment reports whether the subscription of the given type
// has a payment that needs the customer. An empty type means
// [DefaultSubscription].
func (cu *Customer[M]) HasIncompletePayment(ctx context.Context, typ string) (bool, error) {
	sub, err := cu.Subscription(ctx, typ)
	if err != nil || sub == nil {
		return false, err
	}
	return sub.HasIncompletePayment(), nil
}
