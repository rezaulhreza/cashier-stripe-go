package invoicepdf

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	cashier "github.com/rezaulhreza/cashier-stripe-go"
	"github.com/stripe/stripe-go/v87"
)

// document is the text of an invoice, ready for layout.
type document struct {
	number   string
	vendor   Party
	customer Party
	meta     [][2]string
	memo     string
	hasTax   bool
	lines    []line
	totals   []total
	notes    []string
}

type line struct {
	description, period, quantity, unitPrice, tax, amount string
}

type total struct {
	label, value string
	strong       bool
}

// title returns the document title for the PDF information.
func (d *document) title() string {
	if d.number == "" {
		return "Invoice"
	}
	return "Invoice " + d.number
}

// linePage is the number of lines that one request reads.
const linePage = 100

// collect reads inv and turns it into text.
func collect(ctx context.Context, inv *cashier.Invoice, opts Options) (*document, error) {
	if err := inv.ExpandDetails(ctx); err != nil {
		return nil, err
	}
	si := inv.Invoice
	layoutDate := opts.DateLayout
	if layoutDate == "" {
		layoutDate = "2 January 2006"
	}
	loc := opts.Location
	if loc == nil {
		loc = time.UTC
	}
	date := func(t time.Time) string { return t.In(loc).Format(layoutDate) }
	currency := string(si.Currency)
	money := func(s string) string { return safeAmount(s, currency) }

	doc := &document{number: si.Number, vendor: opts.Vendor, customer: opts.Customer, memo: si.Description}
	if doc.vendor.isZero() {
		doc.vendor = vendorFrom(inv)
	}
	if doc.customer.isZero() {
		doc.customer = customerFrom(si)
	}

	if si.Number != "" {
		doc.meta = append(doc.meta, [2]string{"Invoice number", si.Number})
	}
	doc.meta = append(doc.meta, [2]string{"Date of issue", date(inv.Date())})
	if due := inv.DueDate(); due != nil {
		doc.meta = append(doc.meta, [2]string{"Date due", date(*due)})
	}
	if st := si.StatusTransitions; st != nil && st.PaidAt != 0 {
		doc.meta = append(doc.meta, [2]string{"Date paid", date(time.Unix(st.PaidAt, 0))})
	}
	if status := statusText(inv); status != "" {
		doc.meta = append(doc.meta, [2]string{"Status", status})
	}

	lines, err := allLines(ctx, inv)
	if err != nil {
		return nil, err
	}
	for _, l := range lines {
		if l.HasTaxRates() {
			doc.hasTax = true
		}
		row := line{
			description: l.LineItem.Description,
			quantity:    quantity(l.LineItem),
			unitPrice:   money(l.UnitAmountExcludingTax()),
			amount:      money(l.Total()),
		}
		if l.HasPeriod() && !l.PeriodStartAndEndAreEqual() {
			row.period = date(*l.PeriodStart()) + " – " + date(*l.PeriodEnd())
		}
		if row.tax, err = lineTax(ctx, l); err != nil {
			return nil, err
		}
		doc.lines = append(doc.lines, row)
	}

	doc.totals = append(doc.totals, total{label: "Subtotal", value: money(inv.Subtotal())})
	discountRows, err := discounts(ctx, inv, money)
	if err != nil {
		return nil, err
	}
	doc.totals = append(doc.totals, discountRows...)
	taxes, err := inv.Taxes(ctx)
	if err != nil {
		return nil, err
	}
	for _, t := range taxes {
		doc.totals = append(doc.totals, total{label: taxLabel(t), value: money(t.Amount())})
	}
	doc.totals = append(doc.totals, total{label: "Total", value: money(inv.RealTotal()), strong: true})
	if inv.HasAppliedBalance() {
		doc.totals = append(doc.totals, total{label: "Balance applied", value: money(inv.AppliedBalance())})
	}
	doc.totals = append(doc.totals,
		total{label: "Amount paid", value: money(inv.AmountPaid())},
		total{label: "Amount due", value: money(inv.AmountDue()), strong: true},
	)

	if inv.ReverseChargeApplies() {
		doc.notes = append(doc.notes, "Reverse charge: the customer accounts for the tax on this invoice.")
	}
	if inv.IsTaxExempt() {
		doc.notes = append(doc.notes, "The customer is exempt from tax.")
	}
	if si.Footer != "" {
		doc.notes = append(doc.notes, si.Footer)
	}
	return doc, nil
}

// allLines reads every line of inv, one page of linePage lines at a time.
// A preview carries its lines, so it needs no paging.
func allLines(ctx context.Context, inv *cashier.Invoice) ([]*cashier.InvoiceLineItem, error) {
	expand := []string{"data.taxes.tax_rate_details.tax_rate"}
	if inv.Invoice.ID == "" {
		return inv.InvoiceLineItems(ctx, cashier.Options{"expand": expand})
	}
	var out []*cashier.InvoiceLineItem
	params := cashier.Options{"limit": linePage, "expand": expand}
	for {
		page, err := inv.InvoiceLineItems(ctx, params)
		if err != nil {
			return nil, err
		}
		out = append(out, page...)
		if len(page) < linePage {
			return out, nil
		}
		params = cashier.Options{"limit": linePage, "expand": expand, "starting_after": page[len(page)-1].LineItem.ID}
	}
}

func vendorFrom(inv *cashier.Invoice) Party {
	p := Party{Name: inv.Invoice.AccountName}
	for _, id := range inv.AccountTaxIDs() {
		if id != nil && id.Value != "" {
			p.TaxIDs = append(p.TaxIDs, id.Value)
		}
	}
	return p
}

func customerFrom(si *stripe.Invoice) Party {
	p := Party{Name: si.CustomerName, Phone: si.CustomerPhone, Email: si.CustomerEmail}
	if p.Name == "" {
		p.Name, p.Email = si.CustomerEmail, ""
	}
	if a := si.CustomerAddress; a != nil {
		p.Address = nonEmpty(a.Line1, a.Line2, strings.Join(nonEmpty(a.City, strings.Join(nonEmpty(a.State, a.PostalCode), " ")), ", "), a.Country)
	}
	for _, id := range si.CustomerTaxIDs {
		if id != nil && id.Value != "" {
			p.TaxIDs = append(p.TaxIDs, id.Value)
		}
	}
	return p
}

func nonEmpty(values ...string) []string {
	var out []string
	for _, v := range values {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}

func statusText(inv *cashier.Invoice) string {
	switch {
	case inv.Invoice.ID == "":
		return "Preview"
	case inv.IsDraft():
		return "Draft"
	case inv.IsOpen():
		return "Open"
	case inv.IsPaid():
		return "Paid"
	case inv.IsVoid():
		return "Void"
	case inv.IsUncollectible():
		return "Uncollectible"
	}
	return ""
}

func quantity(l *stripe.InvoiceLineItem) string {
	if !l.QuantityDecimal.IsZero() {
		return l.QuantityDecimal.String()
	}
	return strconv.FormatInt(l.Quantity, 10)
}

// lineTax describes the tax rates of l, such as "20%", "20% incl." or
// "5% incl. + 20%".
func lineTax(ctx context.Context, l *cashier.InvoiceLineItem) (string, error) {
	in, err := l.InclusiveTaxPercentage(ctx)
	if err != nil {
		return "", err
	}
	ex, err := l.ExclusiveTaxPercentage(ctx)
	if err != nil {
		return "", err
	}
	var parts []string
	if in != 0 {
		parts = append(parts, percent(in)+" incl.")
	}
	if ex != 0 {
		parts = append(parts, percent(ex))
	}
	return strings.Join(parts, " + "), nil
}

func percent(p float64) string { return strconv.FormatFloat(p, 'f', -1, 64) + "%" }

// discounts returns one row for each discount amount on the invoice,
// including discounts that apply to single lines.
func discounts(ctx context.Context, inv *cashier.Invoice, money func(string) string) ([]total, error) {
	attached, err := inv.Discounts(ctx)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]*cashier.Discount, len(attached))
	for _, d := range attached {
		byID[d.Discount.ID] = d
	}
	var rows []total
	for _, a := range inv.Invoice.TotalDiscountAmounts {
		if a.Discount == nil || a.Amount == 0 {
			continue
		}
		d := byID[a.Discount.ID]
		if d == nil {
			d = &cashier.Discount{Discount: a.Discount}
		}
		label, err := discountLabel(ctx, d, money)
		if err != nil {
			return nil, err
		}
		rows = append(rows, total{label: label, value: "-" + money(inv.DiscountFor(d))})
	}
	return rows, nil
}

// discountLabel names the discount after its coupon. A line discount whose
// coupon Stripe did not send in full is called "Discount".
func discountLabel(ctx context.Context, d *cashier.Discount, money func(string) string) (string, error) {
	if src := d.Discount.Source; src == nil || src.Coupon == nil || src.Coupon.ID == "" {
		return "Discount", nil
	}
	c, err := d.Coupon(ctx)
	if errors.Is(err, cashier.ErrDetached) {
		return "Discount", nil
	}
	if err != nil {
		return "", err
	}
	return couponLabel(c, money), nil
}

func couponLabel(c *cashier.Coupon, money func(string) string) string {
	switch {
	case c.IsPercentage():
		return c.Name() + " (" + percent(c.PercentOff()) + " off)"
	case c.RawAmountOff() != 0:
		return c.Name() + " (" + money(c.AmountOff()) + " off)"
	}
	return c.Name()
}

func taxLabel(t *cashier.Tax) string {
	r := t.TaxRate()
	if r == nil {
		return "Tax"
	}
	label := r.DisplayName
	if label == "" {
		label = "Tax"
	}
	if r.Jurisdiction != "" {
		label += " " + r.Jurisdiction
	}
	label += " " + percent(r.Percentage)
	if r.Inclusive {
		label += " (included)"
	}
	return label
}

// safeAmount replaces each run of characters in s that the PDF fonts cannot
// show with the upper-case currency code and a space, so that "₹1,500.00"
// becomes "INR 1,500.00".
func safeAmount(s, currency string) string {
	if strings.IndexFunc(s, func(r rune) bool { return !encodable(r) }) < 0 {
		return s
	}
	var b strings.Builder
	replaced := false
	for _, r := range s {
		if encodable(r) {
			b.WriteRune(r)
			replaced = false
		} else if !replaced {
			b.WriteString(strings.ToUpper(currency) + " ")
			replaced = true
		}
	}
	return b.String()
}
