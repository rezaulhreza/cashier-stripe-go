package cashier

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"time"

	"github.com/stripe/stripe-go/v87"
)

// InvoiceLineItem is one line of an [Invoice]. Read any other field through
// LineItem. It is not safe for concurrent use.
type InvoiceLineItem struct {
	LineItem *stripe.InvoiceLineItem

	inv *Invoice
}

// Invoice returns the invoice that the line belongs to.
func (l *InvoiceLineItem) Invoice() *Invoice { return l.inv }

// Total returns the line's amount, formatted.
func (l *InvoiceLineItem) Total() string { return l.format(l.LineItem.Amount) }

// UnitAmount returns the price of one unit in the smallest unit of the
// currency, or 0 when the line has no unit price.
func (l *InvoiceLineItem) UnitAmount() int64 {
	if l.LineItem.Pricing == nil {
		return 0
	}
	return l.LineItem.Pricing.UnitAmountDecimal.Round(0).IntPart()
}

// FormattedUnitAmount returns [InvoiceLineItem.UnitAmount] formatted.
func (l *InvoiceLineItem) FormattedUnitAmount() string { return l.format(l.UnitAmount()) }

// UnitAmountExcludingTax returns the price of one unit without tax,
// formatted. With a tax that is included in the price, it is the taxable
// amount divided by the quantity; otherwise it is the unit price.
func (l *InvoiceLineItem) UnitAmountExcludingTax() string {
	for _, tax := range l.LineItem.Taxes {
		if tax.TaxBehavior == stripe.InvoiceLineItemTaxTaxBehaviorInclusive {
			quantity := max(l.LineItem.Quantity, 1)
			return l.format(int64(math.Round(float64(tax.TaxableAmount) / float64(quantity))))
		}
	}
	return l.format(l.UnitAmount())
}

// HasTaxRates reports whether the line has a tax.
func (l *InvoiceLineItem) HasTaxRates() bool { return len(l.LineItem.Taxes) > 0 }

// Taxes returns the line's taxes.
func (l *InvoiceLineItem) Taxes() []*stripe.InvoiceLineItemTax { return l.LineItem.Taxes }

// TotalTaxAmount returns the sum of the line's taxes.
func (l *InvoiceLineItem) TotalTaxAmount() int64 {
	var sum int64
	for _, tax := range l.LineItem.Taxes {
		sum += tax.Amount
	}
	return sum
}

// TaxRateDetails returns the Stripe tax rates of the line's taxes. Rates
// that are not expanded are fetched.
func (l *InvoiceLineItem) TaxRateDetails(ctx context.Context) ([]*stripe.TaxRate, error) {
	var out []*stripe.TaxRate
	for _, tax := range l.LineItem.Taxes {
		rate, err := l.taxRate(ctx, tax)
		if err != nil {
			return nil, err
		}
		if rate != nil {
			out = append(out, rate)
		}
	}
	return out, nil
}

// InclusiveTaxPercentage returns the sum of the percentages of the line's
// tax rates that are included in the price.
func (l *InvoiceLineItem) InclusiveTaxPercentage(ctx context.Context) (float64, error) {
	return l.taxPercentage(ctx, true)
}

// ExclusiveTaxPercentage returns the sum of the percentages of the line's
// tax rates that are added to the price.
func (l *InvoiceLineItem) ExclusiveTaxPercentage(ctx context.Context) (float64, error) {
	return l.taxPercentage(ctx, false)
}

// HasBothInclusiveAndExclusiveTax reports whether the line has a tax rate
// that is included in the price and one that is added to it.
func (l *InvoiceLineItem) HasBothInclusiveAndExclusiveTax(ctx context.Context) (bool, error) {
	in, err := l.InclusiveTaxPercentage(ctx)
	if err != nil {
		return false, err
	}
	ex, err := l.ExclusiveTaxPercentage(ctx)
	return in != 0 && ex != 0, err
}

func (l *InvoiceLineItem) taxPercentage(ctx context.Context, inclusive bool) (float64, error) {
	var sum float64
	for _, tax := range l.LineItem.Taxes {
		rate, err := l.taxRate(ctx, tax)
		if err != nil {
			return 0, err
		}
		if rate != nil && rate.Inclusive == inclusive {
			sum += rate.Percentage
		}
	}
	return sum, nil
}

// taxRate returns the tax rate of a tax from a Stripe tax rate, or nil.
func (l *InvoiceLineItem) taxRate(ctx context.Context, tax *stripe.InvoiceLineItemTax) (*stripe.TaxRate, error) {
	if tax.Type != stripe.InvoiceLineItemTaxTypeTaxRateDetails || tax.TaxRateDetails == nil {
		return nil, nil
	}
	return fetchTaxRate(ctx, l.inv.e(), tax.TaxRateDetails.TaxRate)
}

// PriceID returns the ID of the line's price, or "".
func (l *InvoiceLineItem) PriceID() string {
	if p := l.LineItem.Pricing; p != nil && p.PriceDetails != nil && p.PriceDetails.Price != nil {
		return p.PriceDetails.Price.ID
	}
	return ""
}

// Price returns the line's price. It uses the price that came with the line
// when it was expanded, and fetches it otherwise. It returns nil when the
// line has no price, or Stripe no longer has it.
func (l *InvoiceLineItem) Price(ctx context.Context) (*stripe.Price, error) {
	p := l.LineItem.Pricing
	if p == nil || p.PriceDetails == nil || p.PriceDetails.Price == nil || p.PriceDetails.Price.ID == "" {
		return nil, nil
	}
	if price := p.PriceDetails.Price; price.Object != "" {
		return price, nil
	}
	e := l.inv.e()
	if e == nil {
		return nil, fmt.Errorf("%w: price %s", ErrDetached, l.PriceID())
	}
	segment, ok := pathSegment(l.PriceID())
	if !ok {
		return nil, fmt.Errorf("%w: price ID %q is not usable in a request path", ErrInvalidArgument, l.PriceID())
	}
	var price stripe.Price
	if err := e.call(ctx, http.MethodGet, "/v1/prices/"+segment, nil, &price); err != nil {
		if isMissing(err) {
			return nil, nil
		}
		return nil, err
	}
	return &price, nil
}

// TaxBehavior returns the tax behaviour of the line's price, such as
// "inclusive" or "exclusive", or "" when the line has no price.
func (l *InvoiceLineItem) TaxBehavior(ctx context.Context) (string, error) {
	price, err := l.Price(ctx)
	if err != nil || price == nil {
		return "", err
	}
	return string(price.TaxBehavior), nil
}

// HasPeriod reports whether the line has a billing period.
func (l *InvoiceLineItem) HasPeriod() bool { return l.LineItem.Period != nil }

// PeriodStart returns the start of the line's period in UTC, or nil.
func (l *InvoiceLineItem) PeriodStart() *time.Time {
	if !l.HasPeriod() {
		return nil
	}
	t := time.Unix(l.LineItem.Period.Start, 0).UTC()
	return &t
}

// PeriodEnd returns the end of the line's period in UTC, or nil.
func (l *InvoiceLineItem) PeriodEnd() *time.Time {
	if !l.HasPeriod() {
		return nil
	}
	t := time.Unix(l.LineItem.Period.End, 0).UTC()
	return &t
}

// StartDate returns the start of the line's period as a date such as
// "Jun 14, 2019", or "" when the line has no period.
func (l *InvoiceLineItem) StartDate() string { return formatDate(l.PeriodStart()) }

// EndDate returns the end of the line's period as a date such as
// "Jun 14, 2019", or "" when the line has no period.
func (l *InvoiceLineItem) EndDate() string { return formatDate(l.PeriodEnd()) }

func formatDate(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.Format("Jan 2, 2006")
}

// PeriodStartAndEndAreEqual reports whether the line's period starts and
// ends at the same time, as it does for a one-off charge.
func (l *InvoiceLineItem) PeriodStartAndEndAreEqual() bool {
	return l.HasPeriod() && l.LineItem.Period.Start == l.LineItem.Period.End
}

// Parent returns what the line was created for, or nil.
func (l *InvoiceLineItem) Parent() *stripe.InvoiceLineItemParent { return l.LineItem.Parent }

// IsSubscription reports whether the line comes from a subscription.
func (l *InvoiceLineItem) IsSubscription() bool {
	p := l.LineItem.Parent
	return p != nil && (p.Type == stripe.InvoiceLineItemParentTypeSubscriptionItemDetails || p.Type == "subscription_details")
}

// IsInvoiceItem reports whether the line comes from an invoice item.
func (l *InvoiceLineItem) IsInvoiceItem() bool {
	p := l.LineItem.Parent
	return p != nil && p.Type == stripe.InvoiceLineItemParentTypeInvoiceItemDetails
}

// SubscriptionID returns the ID of the subscription that the line comes
// from, or "".
func (l *InvoiceLineItem) SubscriptionID() string {
	switch p := l.LineItem.Parent; {
	case p == nil:
		return ""
	case p.SubscriptionItemDetails != nil:
		return p.SubscriptionItemDetails.Subscription
	case p.InvoiceItemDetails != nil:
		return p.InvoiceItemDetails.Subscription
	}
	return ""
}

// SubscriptionItemID returns the ID of the subscription item that the line
// comes from, or "".
func (l *InvoiceLineItem) SubscriptionItemID() string {
	if p := l.LineItem.Parent; p != nil && p.SubscriptionItemDetails != nil {
		return p.SubscriptionItemDetails.SubscriptionItem
	}
	return ""
}

// InvoiceItemID returns the ID of the invoice item that the line comes from,
// or "".
func (l *InvoiceLineItem) InvoiceItemID() string {
	if p := l.LineItem.Parent; p != nil && p.InvoiceItemDetails != nil {
		return p.InvoiceItemDetails.InvoiceItem
	}
	return ""
}

// IsProration reports whether the line is a proration for a change to a
// subscription.
func (l *InvoiceLineItem) IsProration() bool {
	switch p := l.LineItem.Parent; {
	case p == nil:
		return false
	case p.SubscriptionItemDetails != nil:
		return p.SubscriptionItemDetails.Proration
	case p.InvoiceItemDetails != nil:
		return p.InvoiceItemDetails.Proration
	}
	return false
}

func (l *InvoiceLineItem) format(amount int64) string {
	return formatWith(l.inv.e(), amount, string(l.LineItem.Currency))
}
