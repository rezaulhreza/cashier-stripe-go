package cashier_test

import (
	"testing"
	"time"

	cashier "github.com/rezaulhreza/cashier-stripe-go"
)

func TestSubscriptionStatus(t *testing.T) {
	t.Parallel()
	tests := []struct {
		status                          string
		incomplete, pastDue, active     bool
		valid, hasIncompletePaymentWant bool
	}{
		{status: "incomplete", incomplete: true, hasIncompletePaymentWant: true},
		{status: "past_due", pastDue: true, hasIncompletePaymentWant: true},
		{status: "active", active: true, valid: true},
		{status: "trialing", active: true, valid: true},
		{status: "incomplete_expired"},
		{status: "unpaid"},
	}
	for _, tt := range tests {
		t.Run(tt.status, func(t *testing.T) {
			t.Parallel()
			s := &cashier.Subscription{StripeStatus: tt.status}
			if got := s.Incomplete(); got != tt.incomplete {
				t.Errorf("Incomplete = %v, want %v", got, tt.incomplete)
			}
			if got := s.PastDue(); got != tt.pastDue {
				t.Errorf("PastDue = %v, want %v", got, tt.pastDue)
			}
			if got := s.Active(); got != tt.active {
				t.Errorf("Active = %v, want %v", got, tt.active)
			}
			if got := s.Valid(); got != tt.valid {
				t.Errorf("Valid = %v, want %v", got, tt.valid)
			}
			if got := s.HasIncompletePayment(); got != tt.hasIncompletePaymentWant {
				t.Errorf("HasIncompletePayment = %v, want %v", got, tt.hasIncompletePaymentWant)
			}
		})
	}
}

func TestSubscriptionTrialAndGracePeriod(t *testing.T) {
	t.Parallel()
	future, past := time.Now().Add(24*time.Hour), time.Now().Add(-24*time.Hour)

	onTrial := &cashier.Subscription{StripeStatus: "trialing", TrialEndsAt: &future}
	if !onTrial.OnTrial() || onTrial.HasExpiredTrial() || onTrial.Recurring() {
		t.Errorf("future trial: OnTrial %v, HasExpiredTrial %v, Recurring %v; want true, false, false",
			onTrial.OnTrial(), onTrial.HasExpiredTrial(), onTrial.Recurring())
	}
	expired := &cashier.Subscription{StripeStatus: "active", TrialEndsAt: &past}
	if expired.OnTrial() || !expired.HasExpiredTrial() || !expired.Recurring() {
		t.Errorf("past trial: OnTrial %v, HasExpiredTrial %v, Recurring %v; want false, true, true",
			expired.OnTrial(), expired.HasExpiredTrial(), expired.Recurring())
	}

	grace := &cashier.Subscription{StripeStatus: "active", EndsAt: &future}
	if !grace.Canceled() || !grace.OnGracePeriod() || grace.Ended() || !grace.Valid() || !grace.Active() {
		t.Errorf("grace period: Canceled %v, OnGracePeriod %v, Ended %v, Valid %v, Active %v",
			grace.Canceled(), grace.OnGracePeriod(), grace.Ended(), grace.Valid(), grace.Active())
	}
	ended := &cashier.Subscription{StripeStatus: "canceled", EndsAt: &past}
	if !ended.Canceled() || ended.OnGracePeriod() || !ended.Ended() || ended.Valid() || ended.Active() {
		t.Errorf("ended: Canceled %v, OnGracePeriod %v, Ended %v, Valid %v, Active %v",
			ended.Canceled(), ended.OnGracePeriod(), ended.Ended(), ended.Valid(), ended.Active())
	}
	// A past-due subscription on its trial still gives access.
	pastDueOnTrial := &cashier.Subscription{StripeStatus: "past_due", TrialEndsAt: &future}
	if !pastDueOnTrial.Valid() {
		t.Error("past due on trial: Valid = false, want true")
	}
}

func TestSubscriptionPrices(t *testing.T) {
	t.Parallel()
	single := &cashier.Subscription{StripePrice: ptr("price_a"), Items: []*cashier.SubscriptionItem{{StripePrice: "price_a", StripeProduct: "prod_1"}}}
	if !single.HasSinglePrice() || single.HasMultiplePrices() {
		t.Error("one price: HasSinglePrice false or HasMultiplePrices true")
	}
	if !single.HasPrice("price_a") || single.HasPrice("price_b") || !single.HasProduct("prod_1") {
		t.Error("one price: HasPrice or HasProduct is wrong")
	}
	multiple := &cashier.Subscription{Items: []*cashier.SubscriptionItem{
		{StripePrice: "price_a", StripeProduct: "prod_1"}, {StripePrice: "price_b", StripeProduct: "prod_2"},
	}}
	if multiple.HasSinglePrice() || !multiple.HasMultiplePrices() {
		t.Error("two prices: HasSinglePrice true or HasMultiplePrices false")
	}
	if !multiple.HasPrice("price_b") || multiple.HasPrice("price_c") || !multiple.HasProduct("prod_2") {
		t.Error("two prices: HasPrice or HasProduct is wrong")
	}
	item, err := multiple.FindItem("price_b")
	if err != nil || item.StripeProduct != "prod_2" || item.Subscription() != multiple {
		t.Errorf("FindItem(price_b) = %+v, %v", item, err)
	}
	if _, err := multiple.FindItem("price_c"); err == nil {
		t.Error("FindItem(price_c): no error")
	}
}

func TestSameKey(t *testing.T) {
	t.Parallel()
	tests := []struct {
		a, b any
		want bool
	}{
		{int(1), int64(1), true},
		{uint8(7), int32(7), true},
		{int64(1), int64(2), false},
		{"a", "a", true},
		{"1", int64(1), false},
		{[]int{1}, []int{1}, false},
		{nil, nil, false},
	}
	for _, tt := range tests {
		if got := cashier.SameKey(tt.a, tt.b); got != tt.want {
			t.Errorf("SameKey(%#v, %#v) = %v, want %v", tt.a, tt.b, got, tt.want)
		}
	}
}
