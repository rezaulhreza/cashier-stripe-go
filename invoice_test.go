package cashier_test

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	cashier "github.com/rezaulhreza/cashier-stripe-go"
	"github.com/rezaulhreza/cashier-stripe-go/cashiertest"
	"github.com/stripe/stripe-go/v87"
)

// unitInvoice wraps inv as an invoice of a user whose Stripe customer is
// cus_foo, on a client whose fake Stripe takes any request.
func unitInvoice(t *testing.T, inv *stripe.Invoice) *cashier.Invoice {
	t.Helper()
	c, _ := cashiertest.New[*user](t, storeWithKey1())
	u := &user{ID: 1}
	u.StripeID = ptr("cus_foo")
	inv.Customer = &stripe.Customer{ID: "cus_foo"}
	if inv.Currency == "" {
		inv.Currency = "usd"
	}
	got, err := cashier.NewInvoice(c.For(u), inv)
	if err != nil {
		t.Fatalf("NewInvoice: %v", err)
	}
	return got
}

func TestInvoiceBelongsToItsCustomer(t *testing.T) {
	t.Parallel()
	c, _ := cashiertest.New[*user](t, storeWithKey1())
	u := &user{ID: 1}
	u.StripeID = ptr("cus_foo")
	_, err := cashier.NewInvoice(c.For(u), &stripe.Invoice{ID: "in_1", Customer: &stripe.Customer{ID: "cus_bar"}})
	if !errors.Is(err, cashier.ErrInvalidInvoice) {
		t.Fatalf("NewInvoice = %v, want ErrInvalidInvoice", err)
	}
}

func TestInvoiceDate(t *testing.T) {
	t.Parallel()
	inv := unitInvoice(t, &stripe.Invoice{Created: 1560541724, DueDate: 1560641724})
	if got := inv.Date(); got.Unix() != 1560541724 || got.Location() != time.UTC {
		t.Fatalf("Date = %v", got)
	}
	cet, err := time.LoadLocation("CET")
	if err != nil {
		t.Skip("no time zone data")
	}
	if got := inv.Date().In(cet); got.Location().String() != "CET" {
		t.Fatalf("Date in CET = %v", got)
	}
	if due := inv.DueDate(); due == nil || due.Unix() != 1560641724 {
		t.Fatalf("DueDate = %v", due)
	}
	if unitInvoice(t, &stripe.Invoice{}).DueDate() != nil {
		t.Fatal("DueDate without a due date is not nil")
	}
}

func TestInvoiceTotals(t *testing.T) {
	t.Parallel()
	inv := unitInvoice(t, &stripe.Invoice{Total: 1000, Subtotal: 500, AmountDue: 700, AmountPaid: 300})
	if inv.RealTotal() != "$10.00" || inv.RawRealTotal() != 1000 || inv.Total() != "$10.00" {
		t.Fatalf("real total %s %d, total %s", inv.RealTotal(), inv.RawRealTotal(), inv.Total())
	}
	if inv.Subtotal() != "$5.00" || inv.AmountDue() != "$7.00" || inv.AmountPaid() != "$3.00" {
		t.Fatalf("subtotal %s, due %s, paid %s", inv.Subtotal(), inv.AmountDue(), inv.AmountPaid())
	}

	withCredit := unitInvoice(t, &stripe.Invoice{Total: 1000, StartingBalance: -450})
	if withCredit.Total() != "$5.50" || withCredit.RawTotal() != 550 {
		t.Fatalf("total with a starting balance = %s", withCredit.Total())
	}
}

func TestInvoiceBalances(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name                     string
		starting, ending         int64
		hasStarting, hasApplied  bool
		startingText, appliedTxt string
		applied                  int64
	}{
		{"credit partly used", -500, -350, true, true, "-$5.00", "-$1.50", -150},
		{"credit used up", -500, 0, true, true, "-$5.00", "-$5.00", -500},
		{"no credit", 0, 0, false, false, "$0.00", "$0.00", 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			inv := unitInvoice(t, &stripe.Invoice{StartingBalance: tt.starting, EndingBalance: tt.ending, Status: stripe.InvoiceStatusPaid})
			if inv.HasStartingBalance() != tt.hasStarting || inv.StartingBalance() != tt.startingText || inv.RawStartingBalance() != tt.starting {
				t.Errorf("starting balance = %v %s %d", inv.HasStartingBalance(), inv.StartingBalance(), inv.RawStartingBalance())
			}
			if inv.HasAppliedBalance() != tt.hasApplied || inv.AppliedBalance() != tt.appliedTxt || inv.RawAppliedBalance() != tt.applied {
				t.Errorf("applied balance = %v %s %d", inv.HasAppliedBalance(), inv.AppliedBalance(), inv.RawAppliedBalance())
			}
			if !inv.HasEndingBalance() || inv.RawEndingBalance() != tt.ending {
				t.Errorf("ending balance = %v %d", inv.HasEndingBalance(), inv.RawEndingBalance())
			}
		})
	}
	ending := unitInvoice(t, &stripe.Invoice{EndingBalance: -450, Status: stripe.InvoiceStatusOpen})
	if ending.EndingBalance() != "-$4.50" {
		t.Fatalf("EndingBalance = %s", ending.EndingBalance())
	}
	if unitInvoice(t, &stripe.Invoice{Status: stripe.InvoiceStatusDraft}).HasEndingBalance() {
		t.Fatal("a draft has an ending balance")
	}
}

func TestInvoiceTax(t *testing.T) {
	t.Parallel()
	inv := unitInvoice(t, &stripe.Invoice{TotalTaxes: []*stripe.InvoiceTotalTax{{Amount: 30}, {Amount: 20}}})
	if inv.Tax() != "$0.50" {
		t.Fatalf("Tax = %s", inv.Tax())
	}
	if none := unitInvoice(t, &stripe.Invoice{}); none.Tax() != "$0.00" {
		t.Fatalf("Tax without taxes = %s", none.Tax())
	}

	rate := &stripe.TaxRate{ID: "txr_1", Object: "tax_rate", Percentage: 21, Inclusive: true, DisplayName: "VAT"}
	inv = unitInvoice(t, &stripe.Invoice{Currency: "eur", TotalTaxes: []*stripe.InvoiceTotalTax{
		{Amount: 210, Type: stripe.InvoiceTotalTaxTypeTaxRateDetails, TaxRateDetails: &stripe.InvoiceTotalTaxTaxRateDetails{TaxRate: rate}},
		{Amount: 50},
	}})
	taxes, err := inv.Taxes(t.Context())
	if err != nil || len(taxes) != 2 {
		t.Fatalf("Taxes = %v, %v", taxes, err)
	}
	if taxes[0].Amount() != "€2.10" || taxes[0].RawAmount() != 210 || taxes[0].Currency() != "eur" || !taxes[0].IsInclusive() || taxes[0].TaxRate().DisplayName != "VAT" {
		t.Errorf("first tax = %s %v %+v", taxes[0].Amount(), taxes[0].IsInclusive(), taxes[0].TaxRate())
	}
	if taxes[1].TaxRate() != nil || taxes[1].IsInclusive() {
		t.Errorf("second tax has a rate: %+v", taxes[1].TaxRate())
	}
}

func TestInvoiceTaxStatus(t *testing.T) {
	t.Parallel()
	status := func(s stripe.CustomerTaxExempt) *cashier.Invoice {
		return unitInvoice(t, &stripe.Invoice{CustomerTaxExempt: &s})
	}
	if inv := status(stripe.CustomerTaxExemptExempt); !inv.IsTaxExempt() || inv.IsNotTaxExempt() || inv.ReverseChargeApplies() {
		t.Error("exempt invoice")
	}
	if inv := status(stripe.CustomerTaxExemptReverse); !inv.ReverseChargeApplies() || inv.IsTaxExempt() {
		t.Error("reverse charge invoice")
	}
	if inv := status(stripe.CustomerTaxExemptNone); !inv.IsNotTaxExempt() {
		t.Error("taxable invoice")
	}
}

func TestInvoiceParent(t *testing.T) {
	t.Parallel()
	inv := unitInvoice(t, &stripe.Invoice{Parent: &stripe.InvoiceParent{
		Type: stripe.InvoiceParentTypeSubscriptionDetails,
		SubscriptionDetails: &stripe.InvoiceParentSubscriptionDetails{
			Subscription: &stripe.Subscription{ID: "sub_1"}, SubscriptionProrationDate: 1560541724,
		},
	}})
	if inv.SubscriptionID() != "sub_1" || inv.SubscriptionProrationDate().Unix() != 1560541724 || inv.QuoteID() != "" {
		t.Fatalf("subscription %q, proration %v, quote %q", inv.SubscriptionID(), inv.SubscriptionProrationDate(), inv.QuoteID())
	}
	quote := unitInvoice(t, &stripe.Invoice{Parent: &stripe.InvoiceParent{
		Type: stripe.InvoiceParentTypeQuoteDetails, QuoteDetails: &stripe.InvoiceParentQuoteDetails{Quote: "qt_1"},
	}})
	if quote.QuoteID() != "qt_1" || quote.SubscriptionID() != "" || quote.SubscriptionDetails() != nil {
		t.Fatalf("quote %q, subscription %q", quote.QuoteID(), quote.SubscriptionID())
	}
}

func taxRate(percentage float64, inclusive bool) *stripe.InvoiceLineItemTax {
	return &stripe.InvoiceLineItemTax{
		Type: stripe.InvoiceLineItemTaxTypeTaxRateDetails, Amount: 100,
		TaxRateDetails: &stripe.InvoiceLineItemTaxTaxRateDetails{TaxRate: &stripe.TaxRate{
			ID: "txr_test", Object: "tax_rate", Percentage: percentage, Inclusive: inclusive, DisplayName: "Test Tax",
		}},
	}
}

func TestLineItemTaxPercentages(t *testing.T) {
	t.Parallel()
	none := stripe.CustomerTaxExemptNone
	inv := unitInvoice(t, &stripe.Invoice{CustomerTaxExempt: &none})

	line := cashier.NewInvoiceLineItem(inv, &stripe.InvoiceLineItem{Taxes: []*stripe.InvoiceLineItemTax{
		taxRate(5.24, true), taxRate(15.92, true), taxRate(21.12, false),
	}})
	if got, err := line.InclusiveTaxPercentage(t.Context()); got != 21.16 || err != nil {
		t.Errorf("InclusiveTaxPercentage = %v, %v", got, err)
	}
	line = cashier.NewInvoiceLineItem(inv, &stripe.InvoiceLineItem{Taxes: []*stripe.InvoiceLineItemTax{
		taxRate(5.54, true), taxRate(15.28, false), taxRate(21.85, false),
	}})
	if got, err := line.ExclusiveTaxPercentage(t.Context()); got != 37.13 || err != nil {
		t.Errorf("ExclusiveTaxPercentage = %v, %v", got, err)
	}
	if both, err := line.HasBothInclusiveAndExclusiveTax(t.Context()); !both || err != nil {
		t.Errorf("HasBothInclusiveAndExclusiveTax = %v, %v", both, err)
	}
	if rates, err := line.TaxRateDetails(t.Context()); len(rates) != 3 || err != nil {
		t.Errorf("TaxRateDetails = %d, %v", len(rates), err)
	}
	if !line.HasTaxRates() || line.TotalTaxAmount() != 300 {
		t.Errorf("HasTaxRates %v, TotalTaxAmount %d", line.HasTaxRates(), line.TotalTaxAmount())
	}
}

func TestLineItemUnitAmountExcludingTax(t *testing.T) {
	t.Parallel()
	inv := unitInvoice(t, &stripe.Invoice{})
	decode := func(raw string) *cashier.InvoiceLineItem {
		var li stripe.InvoiceLineItem
		if err := json.Unmarshal([]byte(raw), &li); err != nil {
			t.Fatalf("decode line: %v", err)
		}
		return cashier.NewInvoiceLineItem(inv, &li)
	}
	tests := map[string]struct {
		raw  string
		want string
	}{
		"no taxes": {`{"currency":"usd","quantity":1,"taxes":[],"pricing":{"type":"price_details","unit_amount_decimal":"1000"}}`, "$10.00"},
		"inclusive tax": {`{"currency":"usd","quantity":1,"taxes":[{"type":"tax_rate_details","amount":9,"tax_behavior":"inclusive",
			"taxable_amount":91,"tax_rate_details":{"tax_rate":"txr_test"}}]}`, "$0.91"},
		"exclusive tax": {`{"currency":"usd","quantity":1,"taxes":[{"type":"tax_rate_details","amount":200,"tax_behavior":"exclusive",
			"taxable_amount":1000,"tax_rate_details":{"tax_rate":"txr_test"}}],"pricing":{"type":"price_details","unit_amount_decimal":"1000"}}`, "$10.00"},
		"inclusive tax over a quantity": {`{"currency":"usd","quantity":2,"taxes":[{"type":"tax_rate_details","amount":18,"tax_behavior":"inclusive",
			"taxable_amount":182,"tax_rate_details":{"tax_rate":"txr_test"}}]}`, "$0.91"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := decode(tt.raw).UnitAmountExcludingTax(); got != tt.want {
				t.Errorf("UnitAmountExcludingTax = %s, want %s", got, tt.want)
			}
		})
	}
	if got := decode(`{"currency":"usd","pricing":{"type":"price_details","unit_amount_decimal":"1250.4"}}`); got.UnitAmount() != 1250 || got.FormattedUnitAmount() != "$12.50" {
		t.Errorf("UnitAmount = %d, %s", got.UnitAmount(), got.FormattedUnitAmount())
	}
}

func TestLineItemPriceUsesTheExpandedPrice(t *testing.T) {
	t.Parallel()
	inv := unitInvoice(t, &stripe.Invoice{})
	expanded := &stripe.Price{ID: "price_test", Object: "price", TaxBehavior: stripe.PriceTaxBehaviorInclusive}
	line := cashier.NewInvoiceLineItem(inv, &stripe.InvoiceLineItem{Pricing: &stripe.InvoiceLineItemPricing{
		Type: "price_details", PriceDetails: &stripe.InvoiceLineItemPricingPriceDetails{Price: expanded},
	}})
	got, err := line.Price(t.Context())
	if err != nil || got != expanded || line.PriceID() != "price_test" {
		t.Fatalf("Price = %v, %v", got, err)
	}
	if behaviour, err := line.TaxBehavior(t.Context()); behaviour != "inclusive" || err != nil {
		t.Fatalf("TaxBehavior = %q, %v", behaviour, err)
	}
	if got, err := cashier.NewInvoiceLineItem(inv, &stripe.InvoiceLineItem{}).Price(t.Context()); got != nil || err != nil {
		t.Fatalf("Price without pricing = %v, %v", got, err)
	}
}

func TestLineItemParentAndPeriod(t *testing.T) {
	t.Parallel()
	inv := unitInvoice(t, &stripe.Invoice{})
	sub := cashier.NewInvoiceLineItem(inv, &stripe.InvoiceLineItem{
		Period: &stripe.Period{Start: 1560541724, End: 1563133724},
		Parent: &stripe.InvoiceLineItemParent{
			Type: stripe.InvoiceLineItemParentTypeSubscriptionItemDetails,
			SubscriptionItemDetails: &stripe.InvoiceLineItemParentSubscriptionItemDetails{
				Subscription: "sub_1", SubscriptionItem: "si_1", Proration: true,
			},
		},
	})
	if !sub.IsSubscription() || sub.IsInvoiceItem() || sub.SubscriptionID() != "sub_1" || sub.SubscriptionItemID() != "si_1" || !sub.IsProration() {
		t.Errorf("subscription line: %v %v %q %q %v", sub.IsSubscription(), sub.IsInvoiceItem(), sub.SubscriptionID(), sub.SubscriptionItemID(), sub.IsProration())
	}
	if sub.StartDate() != "Jun 14, 2019" || sub.EndDate() != "Jul 14, 2019" || sub.PeriodStartAndEndAreEqual() {
		t.Errorf("period %s to %s", sub.StartDate(), sub.EndDate())
	}

	item := cashier.NewInvoiceLineItem(inv, &stripe.InvoiceLineItem{
		Period: &stripe.Period{Start: 1560541724, End: 1560541724},
		Parent: &stripe.InvoiceLineItemParent{
			Type:               stripe.InvoiceLineItemParentTypeInvoiceItemDetails,
			InvoiceItemDetails: &stripe.InvoiceLineItemParentInvoiceItemDetails{InvoiceItem: "ii_1"},
		},
	})
	if !item.IsInvoiceItem() || item.IsSubscription() || item.InvoiceItemID() != "ii_1" || item.IsProration() || !item.PeriodStartAndEndAreEqual() {
		t.Errorf("invoice item line: %v %v %q", item.IsInvoiceItem(), item.IsSubscription(), item.InvoiceItemID())
	}
	bare := cashier.NewInvoiceLineItem(inv, &stripe.InvoiceLineItem{})
	if bare.HasPeriod() || bare.StartDate() != "" || bare.PeriodStart() != nil || bare.SubscriptionID() != "" {
		t.Errorf("line without a period or parent: %v %q", bare.HasPeriod(), bare.StartDate())
	}
}
