package cashier

// BillableModel is the type constraint for the model that pays, for example a
// user or a team. A pointer to your struct satisfies it when the struct embeds
// [Billable], which supplies BillableFields, and defines BillableKey.
type BillableModel interface {
	// BillableKey returns the value that identifies the model's row in your
	// [Store]: an int64, a string, or a [database/sql/driver.Valuer] such as a
	// UUID type.
	BillableKey() any

	// BillableFields returns the model's embedded [Billable] columns. Embedding
	// [Billable] provides this method.
	BillableFields() *Billable
}

// The interfaces below are optional. A model implements the ones for the data
// it has, and the library finds them with a type assertion. A method that is
// missing, or that returns an empty value, sends nothing to Stripe.
type (
	// StripeNamer supplies the customer's name.
	StripeNamer interface{ StripeName() string }

	// StripeEmailer supplies the customer's email address.
	StripeEmailer interface{ StripeEmail() string }

	// StripePhoner supplies the customer's phone number.
	StripePhoner interface{ StripePhone() string }

	// StripeAddresser supplies the customer's billing address.
	StripeAddresser interface{ StripeAddress() *Address }

	// StripeLocalesProvider supplies the customer's preferred locales, which
	// Stripe uses for emails and invoices.
	StripeLocalesProvider interface{ StripePreferredLocales() []string }

	// StripeMetadataProvider supplies metadata to store on the customer.
	StripeMetadataProvider interface{ StripeMetadata() map[string]string }

	// CurrencyPreferrer supplies the model's currency, as a lower-case ISO
	// 4217 code. [Customer.PreferredCurrency] uses it before the configured
	// currency.
	CurrencyPreferrer interface{ PreferredCurrency() string }

	// TaxRatesProvider supplies the IDs of the Stripe tax rates that apply
	// to the model's subscriptions as a whole.
	TaxRatesProvider interface{ TaxRates() []string }

	// PriceTaxRatesProvider supplies Stripe tax rate IDs for single prices,
	// keyed by price ID. They apply to the subscription item of that price.
	PriceTaxRatesProvider interface{ PriceTaxRates() map[string][]string }
)

// taxRates returns the model's subscription tax rates, or nil.
func taxRates(owner BillableModel) []string {
	if p, ok := owner.(TaxRatesProvider); ok {
		if rates := p.TaxRates(); len(rates) > 0 {
			return rates
		}
	}
	return nil
}

// priceTaxRates returns the model's tax rates for price, or nil.
func priceTaxRates(owner BillableModel, price string) []string {
	if p, ok := owner.(PriceTaxRatesProvider); ok {
		if rates := p.PriceTaxRates()[price]; len(rates) > 0 {
			return rates
		}
	}
	return nil
}

// Address is a postal address. Empty fields are left out of requests to
// Stripe. It holds plain data and is not safe for concurrent writes.
type Address struct {
	City       string
	Country    string // two-letter ISO 3166-1 code
	Line1      string
	Line2      string
	PostalCode string
	State      string
}

// options returns the non-empty fields under the names that Stripe uses, or
// nil when every field is empty.
func (a *Address) options() Options {
	if a == nil {
		return nil
	}
	fields := map[string]string{
		"city":        a.City,
		"country":     a.Country,
		"line1":       a.Line1,
		"line2":       a.Line2,
		"postal_code": a.PostalCode,
		"state":       a.State,
	}
	out := make(Options, len(fields))
	for k, v := range fields {
		if v != "" {
			out[k] = v
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
