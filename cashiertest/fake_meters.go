package cashiertest

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// createMeterEvent records usage for a customer. Like Stripe, it needs the
// event name, the customer and a value.
func (f *FakeStripe) createMeterEvent(p map[string]any) (any, error) {
	name := stringParam(p, "event_name")
	if name == "" {
		return nil, missingParam("event_name")
	}
	payload := asMap(p["payload"])
	customerID := stringParam(payload, "stripe_customer_id")
	if customerID == "" {
		return nil, missingParam("payload[stripe_customer_id]")
	}
	if _, err := f.customer(customerID); err != nil {
		return nil, err
	}
	if _, err := strconv.ParseFloat(stringParam(payload, "value"), 64); err != nil {
		return nil, invalidRequest("The value in payload[value] must be a number.")
	}
	timestamp := time.Now().Unix()
	if s := stringParam(p, "timestamp"); s != "" {
		var err error
		if timestamp, err = strconv.ParseInt(s, 10, 64); err != nil {
			return nil, invalidRequest("Invalid integer: " + s)
		}
	}
	f.meterEventSeq++
	identifier := stringParam(p, "identifier")
	if identifier == "" {
		identifier = fmt.Sprintf("fake_event_%d", f.meterEventSeq)
	}
	event := map[string]any{
		"object": "billing.meter_event", "event_name": name, "identifier": identifier, "livemode": false,
		"created": time.Now().Unix(), "timestamp": timestamp, "payload": payload,
	}
	f.meterEvents = append(f.meterEvents, event)
	return event, nil
}

func (f *FakeStripe) listMeters(p map[string]any) (any, error) {
	status := stringParam(p, "status")
	var data []map[string]any
	for _, m := range f.meters {
		if status == "" || m["status"] == status {
			data = append(data, m)
		}
	}
	slices.SortFunc(data, func(a, b map[string]any) int { return strings.Compare(a["id"].(string), b["id"].(string)) })
	return list(limitOf(p, data)), nil
}

// meterEventSummaries sums a customer's usage on a meter from start_time up
// to end_time, as one summary.
func (f *FakeStripe) meterEventSummaries(meterID string, p map[string]any) (any, error) {
	m, err := f.meter(meterID)
	if err != nil {
		return nil, err
	}
	customerID := stringParam(p, "customer")
	if customerID == "" {
		return nil, missingParam("customer")
	}
	start, err := strconv.ParseInt(stringParam(p, "start_time"), 10, 64)
	if err != nil {
		return nil, missingParam("start_time")
	}
	end, err := strconv.ParseInt(stringParam(p, "end_time"), 10, 64)
	if err != nil {
		return nil, missingParam("end_time")
	}
	var sum float64
	for _, e := range f.meterEvents {
		ts := e["timestamp"].(int64)
		payload := asMap(e["payload"])
		if e["event_name"] != m.(map[string]any)["event_name"] || payload["stripe_customer_id"] != customerID || ts < start || ts >= end {
			continue
		}
		v, _ := strconv.ParseFloat(stringParam(payload, "value"), 64)
		sum += v
	}
	return list([]map[string]any{{
		"id": "mtrusg_fake_" + meterID, "object": "billing.meter_event_summary", "meter": meterID, "livemode": false,
		"aggregated_value": sum, "start_time": start, "end_time": end,
	}}), nil
}
