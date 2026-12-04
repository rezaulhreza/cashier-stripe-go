package cashier

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/stripe/stripe-go/v87"
)

// Invoice is a Stripe invoice of a customer, with amounts formatted in the
// invoice's currency. Read any other field through Invoice. An Invoice is
// not safe for concurrent use.
//
// An invoice from [Customer.UpcomingInvoice] or
// [Subscription.PreviewInvoice] is a preview: Stripe has not stored it, so
// it has no ID, and the methods that change it return an error.
type Invoice struct {
	// Invoice is the Stripe object. Refresh and the methods that change the
	// invoice replace it.
	Invoice *stripe.Invoice

	a *account
	// preview holds the request of a preview invoice, nil otherwise.
	preview  Options
	expanded bool
}

// newInvoice wraps inv, which must belong to the account's customer.
// Otherwise the error wraps [ErrInvalidInvoice].
func (a *account) newInvoice(inv *stripe.Invoice, preview Options) (*Invoice, error) {
	if inv.Customer == nil || inv.Customer.ID != a.stripeID() {
		return nil, fmt.Errorf("%w: invoice %s does not belong to Stripe customer %q", ErrInvalidInvoice, inv.ID, a.stripeID())
	}
	return &Invoice{Invoice: inv, a: a, preview: preview}, nil
}

// Owner returns the billable model that the invoice belongs to, or nil for
// a value that the library did not return.
func (i *Invoice) Owner() BillableModel {
	if i.a == nil {
		return nil
	}
	return i.a.model
}

// Date returns the time the invoice was created, in UTC. Call In on the
// result for another time zone.
func (i *Invoice) Date() time.Time { return time.Unix(i.Invoice.Created, 0).UTC() }

// DueDate returns the date by which the invoice must be paid, in UTC, or nil
// when it has none.
func (i *Invoice) DueDate() *time.Time {
	if i.Invoice.DueDate == 0 {
		return nil
	}
	t := time.Unix(i.Invoice.DueDate, 0).UTC()
	return &t
}

// Total returns [Invoice.RawTotal] formatted.
func (i *Invoice) Total() string { return i.format(i.RawTotal()) }

// RawTotal returns the total after the customer's starting balance, which
// is negative for a credit.
func (i *Invoice) RawTotal() int64 { return i.Invoice.Total + i.RawStartingBalance() }

// RealTotal returns [Invoice.RawRealTotal] formatted.
func (i *Invoice) RealTotal() string { return i.format(i.RawRealTotal()) }

// RawRealTotal returns the total before the customer's balance.
func (i *Invoice) RawRealTotal() int64 { return i.Invoice.Total }

// Subtotal returns the total before discounts and tax, formatted.
func (i *Invoice) Subtotal() string { return i.format(i.Invoice.Subtotal) }

// AmountDue returns [Invoice.RawAmountDue] formatted.
func (i *Invoice) AmountDue() string { return i.format(i.RawAmountDue()) }

// RawAmountDue returns the amount that the customer must pay.
func (i *Invoice) RawAmountDue() int64 { return i.Invoice.AmountDue }

// AmountPaid returns [Invoice.RawAmountPaid] formatted.
func (i *Invoice) AmountPaid() string { return i.format(i.RawAmountPaid()) }

// RawAmountPaid returns the amount that the customer has paid.
func (i *Invoice) RawAmountPaid() int64 { return i.Invoice.AmountPaid }

// HasStartingBalance reports whether the customer had a credit before the
// invoice.
func (i *Invoice) HasStartingBalance() bool { return i.RawStartingBalance() < 0 }

// StartingBalance returns [Invoice.RawStartingBalance] formatted.
func (i *Invoice) StartingBalance() string { return i.format(i.RawStartingBalance()) }

// RawStartingBalance returns the customer's balance before the invoice. A
// negative balance is a credit.
func (i *Invoice) RawStartingBalance() int64 { return i.Invoice.StartingBalance }

// HasEndingBalance reports whether the invoice has an ending balance, which
// Stripe sets when it finalises the invoice.
func (i *Invoice) HasEndingBalance() bool {
	return i.Invoice.Status != "" && i.Invoice.Status != stripe.InvoiceStatusDraft
}

// EndingBalance returns [Invoice.RawEndingBalance] formatted.
func (i *Invoice) EndingBalance() string { return i.format(i.RawEndingBalance()) }

// RawEndingBalance returns the customer's balance after the invoice.
func (i *Invoice) RawEndingBalance() int64 { return i.Invoice.EndingBalance }

// HasAppliedBalance reports whether the invoice used some of the customer's
// credit.
func (i *Invoice) HasAppliedBalance() bool { return i.RawAppliedBalance() < 0 }

// AppliedBalance returns [Invoice.RawAppliedBalance] formatted.
func (i *Invoice) AppliedBalance() string { return i.format(i.RawAppliedBalance()) }

// RawAppliedBalance returns the part of the customer's balance that the
// invoice used: the starting balance less the ending balance.
func (i *Invoice) RawAppliedBalance() int64 { return i.RawStartingBalance() - i.RawEndingBalance() }

// Tax returns the sum of the invoice's taxes, formatted.
func (i *Invoice) Tax() string {
	var sum int64
	for _, t := range i.Invoice.TotalTaxes {
		sum += t.Amount
	}
	return i.format(sum)
}

// Taxes returns the invoice's taxes. A tax from a Stripe tax rate carries
// the rate; a rate that is not expanded is fetched.
func (i *Invoice) Taxes(ctx context.Context) ([]*Tax, error) {
	out := make([]*Tax, 0, len(i.Invoice.TotalTaxes))
	for _, t := range i.Invoice.TotalTaxes {
		tax := &Tax{amount: t.Amount, currency: string(i.Invoice.Currency), e: i.e()}
		if t.Type == stripe.InvoiceTotalTaxTypeTaxRateDetails && t.TaxRateDetails != nil {
			rate, err := i.taxRate(ctx, t.TaxRateDetails.TaxRate)
			if err != nil {
				return nil, err
			}
			tax.rate = rate
		}
		out = append(out, tax)
	}
	return out, nil
}

// HasTax reports whether any line of the invoice has a tax. It fetches the
// lines.
func (i *Invoice) HasTax(ctx context.Context) (bool, error) {
	lines, err := i.InvoiceLineItems(ctx, nil)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(lines, func(l *InvoiceLineItem) bool {
		return (l.IsInvoiceItem() || l.IsSubscription()) && l.HasTaxRates()
	}), nil
}

// IsNotTaxExempt reports whether the customer's tax status on the invoice
// is "none".
func (i *Invoice) IsNotTaxExempt() bool { return i.taxExempt(stripe.CustomerTaxExemptNone) }

// IsTaxExempt reports whether the customer was exempt from tax on the
// invoice.
func (i *Invoice) IsTaxExempt() bool { return i.taxExempt(stripe.CustomerTaxExemptExempt) }

// ReverseChargeApplies reports whether the customer accounts for the tax on
// the invoice.
func (i *Invoice) ReverseChargeApplies() bool { return i.taxExempt(stripe.CustomerTaxExemptReverse) }

func (i *Invoice) taxExempt(want stripe.CustomerTaxExempt) bool {
	return i.Invoice.CustomerTaxExempt != nil && *i.Invoice.CustomerTaxExempt == want
}

// ChargesAutomatically reports whether Stripe charges the customer's
// payment method for the invoice.
func (i *Invoice) ChargesAutomatically() bool {
	return i.Invoice.CollectionMethod == stripe.InvoiceCollectionMethodChargeAutomatically
}

// SendsInvoice reports whether Stripe emails the invoice to the customer
// for payment.
func (i *Invoice) SendsInvoice() bool {
	return i.Invoice.CollectionMethod == stripe.InvoiceCollectionMethodSendInvoice
}

// IsOpen reports whether the invoice is finalised and waits for payment.
func (i *Invoice) IsOpen() bool { return i.Invoice.Status == stripe.InvoiceStatusOpen }

// IsDraft reports whether the invoice is a draft.
func (i *Invoice) IsDraft() bool { return i.Invoice.Status == stripe.InvoiceStatusDraft }

// IsPaid reports whether the invoice is paid.
func (i *Invoice) IsPaid() bool { return i.Invoice.Status == stripe.InvoiceStatusPaid }

// IsUncollectible reports whether the invoice was marked as uncollectible.
func (i *Invoice) IsUncollectible() bool {
	return i.Invoice.Status == stripe.InvoiceStatusUncollectible
}

// IsVoid reports whether the invoice was voided.
func (i *Invoice) IsVoid() bool { return i.Invoice.Status == stripe.InvoiceStatusVoid }

// ConfirmationSecret returns the client secret that confirms the invoice's
// payment in the browser, or "" when Stripe did not send one. Stripe sends
// it only when the request expands "confirmation_secret".
func (i *Invoice) ConfirmationSecret() string {
	if i.Invoice.ConfirmationSecret == nil {
		return ""
	}
	return i.Invoice.ConfirmationSecret.ClientSecret
}

// Parent returns what the invoice was created for, such as a subscription
// or a quote, or nil.
func (i *Invoice) Parent() *stripe.InvoiceParent { return i.Invoice.Parent }

// SubscriptionDetails returns the details of the subscription that the
// invoice was created for, or nil when it was not created for one.
func (i *Invoice) SubscriptionDetails() *stripe.InvoiceParentSubscriptionDetails {
	if p := i.Invoice.Parent; p != nil && p.Type == stripe.InvoiceParentTypeSubscriptionDetails {
		return p.SubscriptionDetails
	}
	return nil
}

// SubscriptionID returns the ID of the subscription that the invoice was
// created for, or "".
func (i *Invoice) SubscriptionID() string {
	if d := i.SubscriptionDetails(); d != nil && d.Subscription != nil {
		return d.Subscription.ID
	}
	return ""
}

// SubscriptionProrationDate returns the time that the invoice's prorations
// were calculated for, or nil.
func (i *Invoice) SubscriptionProrationDate() *time.Time {
	if d := i.SubscriptionDetails(); d != nil && d.SubscriptionProrationDate != 0 {
		t := time.Unix(d.SubscriptionProrationDate, 0).UTC()
		return &t
	}
	return nil
}

// QuoteID returns the ID of the quote that the invoice was created for, or
// "".
func (i *Invoice) QuoteID() string {
	if p := i.Invoice.Parent; p != nil && p.Type == stripe.InvoiceParentTypeQuoteDetails && p.QuoteDetails != nil {
		return p.QuoteDetails.Quote
	}
	return ""
}

// AccountTaxIDs returns the tax IDs of your Stripe account on the invoice.
// Stripe sends them in full only when the request expands
// "account_tax_ids", as [Invoice.ExpandDetails] does.
func (i *Invoice) AccountTaxIDs() []*stripe.TaxID { return i.Invoice.AccountTaxIDs }

// CustomerTaxIDs returns the customer's tax IDs on the invoice.
func (i *Invoice) CustomerTaxIDs() []*stripe.InvoiceCustomerTaxID { return i.Invoice.CustomerTaxIDs }

// InvoiceLineItems returns the invoice's lines with their prices expanded.
// opts go to Stripe, for example "limit"; Stripe's default page holds 10
// lines. A preview has no stored lines, so it returns the lines that came
// with the preview.
func (i *Invoice) InvoiceLineItems(ctx context.Context, opts Options) ([]*InvoiceLineItem, error) {
	var lines []*stripe.InvoiceLineItem
	if i.Invoice.ID == "" {
		if i.Invoice.Lines != nil {
			lines = i.Invoice.Lines.Data
		}
	} else {
		path, err := i.path()
		if err != nil {
			return nil, err
		}
		expand, err := expandFrom(opts)
		if err != nil {
			return nil, err
		}
		params := mergeOptions(opts, nil)
		if !slices.Contains(expand, linePriceExpand) {
			params["expand"] = append(slices.Clone(expand), linePriceExpand)
		}
		var list stripe.InvoiceLineItemList
		if err := i.a.e.call(ctx, http.MethodGet, path+"/lines", params, &list); err != nil {
			return nil, err
		}
		lines = list.Data
	}
	out := make([]*InvoiceLineItem, len(lines))
	for n, l := range lines {
		out[n] = &InvoiceLineItem{LineItem: l, inv: i}
	}
	return out, nil
}

// linePriceExpand expands the price of each line in a list of lines.
const linePriceExpand = "data.pricing.price_details.price"

// InvoiceItems returns the lines of the invoice that come from invoice items,
// such as those that [Customer.Tab] adds.
func (i *Invoice) InvoiceItems(ctx context.Context) ([]*InvoiceLineItem, error) {
	return i.filterLines(ctx, (*InvoiceLineItem).IsInvoiceItem)
}

// Subscriptions returns the lines of the invoice that come from
// subscriptions.
func (i *Invoice) Subscriptions(ctx context.Context) ([]*InvoiceLineItem, error) {
	return i.filterLines(ctx, (*InvoiceLineItem).IsSubscription)
}

func (i *Invoice) filterLines(ctx context.Context, keep func(*InvoiceLineItem) bool) ([]*InvoiceLineItem, error) {
	lines, err := i.InvoiceLineItems(ctx, nil)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(lines, func(l *InvoiceLineItem) bool { return !keep(l) }), nil
}

// Tab adds an invoice item to this draft invoice, as [Customer.Tab] does,
// and then refreshes the invoice.
func (i *Invoice) Tab(ctx context.Context, description string, amount int64, opts Options) (*stripe.InvoiceItem, error) {
	if _, err := i.path(); err != nil {
		return nil, err
	}
	item, err := i.a.tab(ctx, description, amount, mergeOptions(opts, Options{"invoice": i.Invoice.ID}))
	if err != nil {
		return nil, err
	}
	return item, i.Refresh(ctx)
}

// TabPrice adds an invoice item for a price to this draft invoice, as
// [Customer.TabPrice] does, and then refreshes the invoice.
func (i *Invoice) TabPrice(ctx context.Context, price string, quantity int64, opts Options) (*stripe.InvoiceItem, error) {
	if _, err := i.path(); err != nil {
		return nil, err
	}
	item, err := i.a.tabPrice(ctx, price, quantity, mergeOptions(opts, Options{"invoice": i.Invoice.ID}))
	if err != nil {
		return nil, err
	}
	return item, i.Refresh(ctx)
}

// Refresh fetches the invoice again. expand lists the fields that Stripe
// returns in full, such as "payments". A preview is built again from the
// request that made it.
func (i *Invoice) Refresh(ctx context.Context, expand ...string) error {
	if i.a == nil {
		return fmt.Errorf("%w: invoice %s", ErrDetached, i.Invoice.ID)
	}
	var got stripe.Invoice
	if i.Invoice.ID == "" && i.preview != nil {
		params := mergeOptions(i.preview, nil)
		if len(expand) > 0 {
			params["expand"] = expand
		}
		if err := i.a.e.call(ctx, http.MethodPost, "/v1/invoices/create_preview", params, &got); err != nil {
			return err
		}
	} else {
		path, err := i.path()
		if err != nil {
			return err
		}
		if err := i.a.e.call(ctx, http.MethodGet, path, expandOptions(expand), &got); err != nil {
			return err
		}
	}
	i.Invoice = &got
	return nil
}

// detailExpands are the fields that an invoice document shows.
var detailExpands = []string{
	"account_tax_ids",
	"discounts",
	"lines.data.taxes.tax_rate_details.tax_rate",
	"lines.data.pricing.price_details.price",
	"payments",
	"total_discount_amounts.discount",
	"total_taxes.tax_rate_details.tax_rate",
}

// ExpandDetails fetches the invoice once with the fields that an invoice
// document shows in full: your account's tax IDs, the discounts, the taxes
// and prices of the lines, the payments and the tax totals. Later calls do
// nothing. A document renderer calls it before it reads the invoice.
func (i *Invoice) ExpandDetails(ctx context.Context) error {
	if i.expanded {
		return nil
	}
	if err := i.Refresh(ctx, detailExpands...); err != nil {
		return err
	}
	i.expanded = true
	return nil
}

// Finalize finalises a draft invoice, so that it can be paid. opts go to
// Stripe.
func (i *Invoice) Finalize(ctx context.Context, opts Options) error {
	return i.action(ctx, "finalize", opts)
}

// Pay pays the invoice now. opts go to Stripe, for example
// "payment_method". A declined card is a *stripe.Error.
func (i *Invoice) Pay(ctx context.Context, opts Options) error { return i.action(ctx, "pay", opts) }

// Send emails the invoice to the customer for payment.
func (i *Invoice) Send(ctx context.Context, opts Options) error { return i.action(ctx, "send", opts) }

// Void voids a finalised invoice.
func (i *Invoice) Void(ctx context.Context, opts Options) error { return i.action(ctx, "void", opts) }

// MarkUncollectible marks an open invoice as not collectable.
func (i *Invoice) MarkUncollectible(ctx context.Context, opts Options) error {
	return i.action(ctx, "mark_uncollectible", opts)
}

// Delete deletes a draft invoice. Invoice then holds Stripe's answer, which
// has Deleted set.
func (i *Invoice) Delete(ctx context.Context, opts Options) error {
	path, err := i.path()
	if err != nil {
		return err
	}
	var got stripe.Invoice
	if err := i.a.e.call(ctx, http.MethodDelete, path, opts, &got); err != nil {
		return err
	}
	i.Invoice = &got
	return nil
}

func (i *Invoice) action(ctx context.Context, action string, opts Options) error {
	path, err := i.path()
	if err != nil {
		return err
	}
	var got stripe.Invoice
	if err := i.a.e.call(ctx, http.MethodPost, path+"/"+action, opts, &got); err != nil {
		return err
	}
	i.Invoice = &got
	return nil
}

// Payments returns the payments of the invoice. It uses the payments that
// came with the invoice when the request expanded them, and fetches them
// otherwise.
func (i *Invoice) Payments(ctx context.Context) ([]*InvoicePayment, error) {
	if i.Invoice.Payments != nil && len(i.Invoice.Payments.Data) > 0 {
		return i.e().wrapInvoicePayments(i.Invoice.Payments.Data), nil
	}
	if i.Invoice.ID == "" {
		return nil, nil
	}
	if i.a == nil {
		return nil, fmt.Errorf("%w: invoice %s", ErrDetached, i.Invoice.ID)
	}
	return i.a.e.invoicePayments(ctx, Options{"invoice": i.Invoice.ID})
}

// LatestPayment returns the payment intent of the invoice's last payment, or
// nil when the invoice has no payment.
func (i *Invoice) LatestPayment(ctx context.Context) (*Payment, error) {
	if err := i.Refresh(ctx, "payments"); err != nil {
		return nil, err
	}
	return i.a.e.latestInvoicePayment(ctx, i.Invoice)
}

// latestInvoicePayment returns the payment intent of the last payment in
// inv.Payments, fetched in full, or nil when the invoice has none. The
// payments must be expanded. It reads the first page of payments only.
func (e *engine) latestInvoicePayment(ctx context.Context, inv *stripe.Invoice) (*Payment, error) {
	if inv == nil || inv.Payments == nil || len(inv.Payments.Data) == 0 {
		return nil, nil
	}
	last := inv.Payments.Data[len(inv.Payments.Data)-1]
	if last.Payment == nil || last.Payment.PaymentIntent == nil || last.Payment.PaymentIntent.ID == "" {
		return nil, nil
	}
	p := newPayment(e, &stripe.PaymentIntent{ID: last.Payment.PaymentIntent.ID})
	if err := p.Refresh(ctx); err != nil {
		return nil, err
	}
	return p, nil
}

func (i *Invoice) path() (string, error) {
	if i.a == nil {
		return "", fmt.Errorf("%w: invoice %s", ErrDetached, i.Invoice.ID)
	}
	if i.Invoice.ID == "" {
		return "", fmt.Errorf("%w: a preview invoice cannot be changed or fetched", ErrInvalidInvoice)
	}
	segment, ok := pathSegment(i.Invoice.ID)
	if !ok {
		return "", fmt.Errorf("%w: invoice ID %q is not usable in a request path", ErrInvalidInvoice, i.Invoice.ID)
	}
	return "/v1/invoices/" + segment, nil
}

// e returns the client, or nil for a value that the library did not return.
func (i *Invoice) e() *engine {
	if i == nil || i.a == nil {
		return nil
	}
	return i.a.e
}

func (i *Invoice) format(amount int64) string {
	return formatWith(i.e(), amount, string(i.Invoice.Currency))
}

// taxRate returns rate when Stripe sent it in full, and otherwise fetches
// it. It returns nil for no rate, or a rate that Stripe no longer has.
func (i *Invoice) taxRate(ctx context.Context, rate *stripe.TaxRate) (*stripe.TaxRate, error) {
	return fetchTaxRate(ctx, i.e(), rate)
}

func fetchTaxRate(ctx context.Context, e *engine, rate *stripe.TaxRate) (*stripe.TaxRate, error) {
	if rate == nil || rate.ID == "" || rate.Object != "" {
		return rate, nil
	}
	if e == nil {
		return nil, fmt.Errorf("%w: tax rate %s", ErrDetached, rate.ID)
	}
	segment, ok := pathSegment(rate.ID)
	if !ok {
		return nil, fmt.Errorf("%w: tax rate ID %q is not usable in a request path", ErrInvalidArgument, rate.ID)
	}
	var got stripe.TaxRate
	if err := e.call(ctx, http.MethodGet, "/v1/tax_rates/"+segment, nil, &got); err != nil {
		if isMissing(err) {
			return nil, nil
		}
		return nil, err
	}
	return &got, nil
}

// formatWith formats amount with the client's settings, or with the
// defaults when e is nil.
func formatWith(e *engine, amount int64, currency string) string {
	if e == nil {
		return FormatAmount(amount, currency, defaultCurrencyLocale)
	}
	return e.formatAmount(amount, currency)
}

// Tax is one tax on an invoice: its amount, and the Stripe tax rate when
// the tax came from one. It is safe for concurrent reads.
type Tax struct {
	amount   int64
	currency string
	rate     *stripe.TaxRate
	e        *engine
}

// Currency returns the tax's currency code.
func (t *Tax) Currency() string { return t.currency }

// Amount returns the tax amount, formatted.
func (t *Tax) Amount() string { return formatWith(t.e, t.amount, t.currency) }

// RawAmount returns the tax amount in the smallest unit of the currency.
func (t *Tax) RawAmount() int64 { return t.amount }

// IsInclusive reports whether the tax is included in the prices. A tax
// without a tax rate is not.
func (t *Tax) IsInclusive() bool { return t.rate != nil && t.rate.Inclusive }

// TaxRate returns the Stripe tax rate, such as its percentage and display
// name, or nil when the tax did not come from a tax rate.
func (t *Tax) TaxRate() *stripe.TaxRate { return t.rate }

// InvoicePayment is one payment of an invoice. Read any other field
// through InvoicePayment. It is safe for concurrent reads.
type InvoicePayment struct {
	InvoicePayment *stripe.InvoicePayment

	e *engine
}

func (e *engine) wrapInvoicePayments(data []*stripe.InvoicePayment) []*InvoicePayment {
	out := make([]*InvoicePayment, len(data))
	for n, p := range data {
		out[n] = &InvoicePayment{InvoicePayment: p, e: e}
	}
	return out
}

func (e *engine) invoicePayments(ctx context.Context, params Options) ([]*InvoicePayment, error) {
	var list stripe.InvoicePaymentList
	if err := e.call(ctx, http.MethodGet, "/v1/invoice_payments", params, &list); err != nil {
		return nil, err
	}
	return e.wrapInvoicePayments(list.Data), nil
}

// Amount returns [InvoicePayment.RawAmount] formatted.
func (p *InvoicePayment) Amount() string { return formatWith(p.e, p.RawAmount(), p.Currency()) }

// RawAmount returns the amount paid, or the amount requested while nothing
// is paid.
func (p *InvoicePayment) RawAmount() int64 {
	if p.InvoicePayment.AmountPaid != 0 {
		return p.InvoicePayment.AmountPaid
	}
	return p.InvoicePayment.AmountRequested
}

// Currency returns the payment's currency code.
func (p *InvoicePayment) Currency() string { return string(p.InvoicePayment.Currency) }

// Status returns the payment's status, such as "open", "paid" or
// "canceled".
func (p *InvoicePayment) Status() string { return p.InvoicePayment.Status }

// IsCompleted reports whether the payment is paid.
func (p *InvoicePayment) IsCompleted() bool { return p.InvoicePayment.Status == "paid" }
