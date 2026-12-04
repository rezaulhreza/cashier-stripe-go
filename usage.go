package cashier

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/stripe/stripe-go/v87"
)

// Meters returns the first page of your Stripe account's billing meters.
// Keys in opts go to Stripe, for example "status" or "limit".
func (cu *Customer[M]) Meters(ctx context.Context, opts Options) ([]*stripe.BillingMeter, error) {
	var list stripe.BillingMeterList
	if err := cu.c.call(ctx, http.MethodGet, "/v1/billing/meters", opts, &list); err != nil {
		return nil, err
	}
	return list.Data, nil
}

// ReportMeterEvent reports quantity of usage for the customer to the billing
// meters that listen for eventName. Keys in opts go to Stripe, for example
// "timestamp" for usage in the past, or "identifier", which makes Stripe
// count a repeated event once. It returns an error that wraps
// [ErrInvalidCustomer] when the model has no Stripe ID.
func (cu *Customer[M]) ReportMeterEvent(ctx context.Context, eventName string, quantity int64, opts Options, reqOpts ...RequestOption) (*stripe.BillingMeterEvent, error) {
	if _, err := cu.customerPath(); err != nil {
		return nil, err
	}
	return cu.c.reportMeterEvent(ctx, cu.StripeID(), eventName, quantity, opts, reqOpts...)
}

func (e *engine) reportMeterEvent(ctx context.Context, customerID, eventName string, quantity int64, opts Options, reqOpts ...RequestOption) (*stripe.BillingMeterEvent, error) {
	params := mergeOptions(Options{
		"event_name": eventName,
		"payload":    Options{"stripe_customer_id": customerID, "value": strconv.FormatInt(quantity, 10)},
	}, opts)
	var event stripe.BillingMeterEvent
	if err := e.call(ctx, http.MethodPost, "/v1/billing/meter_events", params, &event, reqOpts...); err != nil {
		return nil, err
	}
	return &event, nil
}

// MeterEventSummaries returns the customer's usage on the billing meter with
// meterID between start and end. A zero start means the earliest usage; a
// zero end means the end of the current minute, because Stripe counts in
// whole minutes. Keys in opts go to Stripe, for example
// "value_grouping_window" for one summary a day. It returns an error that
// wraps [ErrInvalidCustomer] when the model has no Stripe ID.
func (cu *Customer[M]) MeterEventSummaries(ctx context.Context, meterID string, start, end time.Time, opts Options, reqOpts ...RequestOption) ([]*stripe.BillingMeterEventSummary, error) {
	if _, err := cu.customerPath(); err != nil {
		return nil, err
	}
	return cu.c.meterEventSummaries(ctx, cu.StripeID(), meterID, start, end, opts, reqOpts...)
}

func (e *engine) meterEventSummaries(ctx context.Context, customerID, meterID string, start, end time.Time, opts Options, reqOpts ...RequestOption) ([]*stripe.BillingMeterEventSummary, error) {
	segment, ok := pathSegment(meterID)
	if !ok {
		return nil, fmt.Errorf("%w: meter ID %q is not usable in a request path", ErrInvalidArgument, meterID)
	}
	startTime := int64(1)
	if !start.IsZero() {
		startTime = start.Truncate(time.Minute).Unix()
	}
	if end.IsZero() {
		end = time.Now().Truncate(time.Minute).Add(time.Minute)
	}
	params := mergeOptions(Options{"customer": customerID, "start_time": startTime, "end_time": end.Unix()}, opts)
	var list stripe.BillingMeterEventSummaryList
	if err := e.call(ctx, http.MethodGet, "/v1/billing/meters/"+segment+"/event_summaries", params, &list, reqOpts...); err != nil {
		return nil, err
	}
	return list.Data, nil
}

// ReportUsage reports quantity of usage on the metered price of a
// subscription with one price, as [SubscriptionItem.ReportUsage] does. A
// zero at means now. It returns an error that wraps [ErrInvalidArgument],
// without a request, when the subscription has several prices; use
// [Subscription.ReportUsageFor] then.
func (s *Subscription) ReportUsage(ctx context.Context, quantity int64, at time.Time) (*stripe.BillingMeterEvent, error) {
	item, err := s.singleItem()
	if err != nil {
		return nil, err
	}
	return item.ReportUsage(ctx, quantity, at)
}

// ReportUsageFor reports quantity of usage on the subscription's metered
// price, as [SubscriptionItem.ReportUsage] does. A zero at means now.
func (s *Subscription) ReportUsageFor(ctx context.Context, price string, quantity int64, at time.Time) (*stripe.BillingMeterEvent, error) {
	item, err := s.FindItem(price)
	if err != nil {
		return nil, err
	}
	return item.ReportUsage(ctx, quantity, at)
}

// UsageRecords returns the usage on the metered price of a subscription with
// one price, as [SubscriptionItem.UsageRecords] does.
func (s *Subscription) UsageRecords(ctx context.Context, opts Options) ([]*stripe.BillingMeterEventSummary, error) {
	item, err := s.singleItem()
	if err != nil {
		return nil, err
	}
	return item.UsageRecords(ctx, opts)
}

// UsageRecordsFor returns the usage on the subscription's metered price, as
// [SubscriptionItem.UsageRecords] does.
func (s *Subscription) UsageRecordsFor(ctx context.Context, price string, opts Options) ([]*stripe.BillingMeterEventSummary, error) {
	item, err := s.FindItem(price)
	if err != nil {
		return nil, err
	}
	return item.UsageRecords(ctx, opts)
}

func (s *Subscription) singleItem() (*SubscriptionItem, error) {
	if s.HasMultiplePrices() {
		return nil, fmt.Errorf("%w: subscription %s has several prices; name the price", ErrInvalidArgument, s.StripeID)
	}
	return s.FindItem(*s.StripePrice)
}

// ReportUsage reports quantity of usage on the item's metered price, as a
// billing meter event for the subscription's customer. A zero at means now.
//
// The item's MeterEventName names the event. An item without one, such as an
// item stored before its price had a meter, gets the meter from the price
// and saves the meter ID and event name first. It returns an error that
// wraps [ErrInvalidArgument] when the price has no meter, and one that wraps
// [ErrDetached], without a request, when the subscription was loaded
// without its owner.
func (i *SubscriptionItem) ReportUsage(ctx context.Context, quantity int64, at time.Time) (*stripe.BillingMeterEvent, error) {
	sub, err := i.subscription()
	if err != nil {
		return nil, err
	}
	a, err := sub.account()
	if err != nil {
		return nil, err
	}
	if _, err := a.customerPath(); err != nil {
		return nil, err
	}
	if i.MeterEventName == nil || *i.MeterEventName == "" {
		if err := i.loadMeter(ctx, true); err != nil {
			return nil, err
		}
	}
	var opts Options
	if !at.IsZero() {
		opts = Options{"timestamp": at.Unix()}
	}
	return sub.e.reportMeterEvent(ctx, a.stripeID(), *i.MeterEventName, quantity, opts)
}

// UsageRecords returns the customer's usage on the item's billing meter,
// from the start of the item's current period to now, as summaries. Keys in
// opts go to Stripe and replace these defaults, for example "start_time".
// An item without a meter ID gets it from its price and saves it first. It
// returns an error that wraps [ErrInvalidArgument] when the price has no
// meter, and one that wraps [ErrDetached], without a request, when the
// subscription was loaded without its owner.
func (i *SubscriptionItem) UsageRecords(ctx context.Context, opts Options) ([]*stripe.BillingMeterEventSummary, error) {
	sub, err := i.subscription()
	if err != nil {
		return nil, err
	}
	a, err := sub.account()
	if err != nil {
		return nil, err
	}
	if _, err := a.customerPath(); err != nil {
		return nil, err
	}
	if i.MeterID == nil || *i.MeterID == "" {
		if err := i.loadMeter(ctx, false); err != nil {
			return nil, err
		}
	}
	var start time.Time
	if _, set := opts["start_time"]; !set {
		periodStart, err := i.CurrentPeriodStart(ctx)
		if err != nil {
			return nil, err
		}
		if periodStart != nil {
			start = *periodStart
		}
	}
	return sub.e.meterEventSummaries(ctx, a.stripeID(), *i.MeterID, start, time.Time{}, opts)
}

// loadMeter reads the item's meter from its price, and with eventName also
// the meter's event name, and saves them.
func (i *SubscriptionItem) loadMeter(ctx context.Context, eventName bool) error {
	sub := i.sub
	if i.MeterID == nil || *i.MeterID == "" {
		segment, ok := pathSegment(i.StripePrice)
		if !ok {
			return fmt.Errorf("%w: price ID %q is not usable in a request path", ErrInvalidArgument, i.StripePrice)
		}
		var price stripe.Price
		if err := sub.e.call(ctx, http.MethodGet, "/v1/prices/"+segment, nil, &price); err != nil {
			return err
		}
		if price.Recurring == nil || price.Recurring.Meter == "" {
			return fmt.Errorf("%w: price %s has no billing meter, so it takes no usage", ErrInvalidArgument, i.StripePrice)
		}
		meterID := price.Recurring.Meter
		i.MeterID = &meterID
	}
	if eventName {
		name, err := sub.e.meterEventName(ctx, *i.MeterID)
		if err != nil {
			return err
		}
		i.MeterEventName = &name
	}
	return sub.save(ctx, true)
}
