package cashier

import (
	"strconv"
	"strings"
)

// formatOptions holds the settings that FormatOption values change.
type formatOptions struct {
	trim              bool
	minFractionDigits int
}

// FormatOption changes how FormatAmount writes an amount.
type FormatOption func(*formatOptions)

// WithMinFractionDigits makes FormatAmount remove trailing zeros from the
// fraction, down to n digits. With n = 0, "$10.00" becomes "$10" and "$10.50"
// becomes "$10.5". A value of n that is larger than the currency's number of
// fraction digits has no effect.
func WithMinFractionDigits(n int) FormatOption {
	return func(o *formatOptions) { o.trim, o.minFractionDigits = true, max(n, 0) }
}

// FormatAmount writes amount, in the smallest unit of currency, as text such
// as "$1,234.56". The currency code is not case-sensitive. A currency without
// a known symbol appears as its upper-case code and a space, for example
// "KWD 1.234". An unknown code uses two fraction digits. ISK and UGX amounts
// are divided by 100 because Stripe sends them with two implied decimals.
//
// Every locale uses the same rules: a symbol before the number, a comma
// between groups of three digits and a full stop before the fraction.
// The locale argument is accepted so that the signature stays stable. An
// application that needs locale-aware output sets Config.FormatCurrency.
func FormatAmount(amount int64, currency, locale string, opts ...FormatOption) string {
	var o formatOptions
	for _, opt := range opts {
		opt(&o)
	}

	code := strings.ToUpper(currency)
	if code == "ISK" || code == "UGX" {
		// Stripe sends these with two implied decimal places that are always zero.
		amount /= 100
	}
	symbol, digits := currencyFormat(code)
	if symbol == "" {
		symbol = code + " "
	}

	unit := int64(1)
	for range digits {
		unit *= 10
	}
	// Splitting before taking the sign keeps the smallest int64 value safe.
	whole, rest := amount/unit, amount%unit
	if rest < 0 {
		rest = -rest
	}

	var b strings.Builder
	if amount < 0 {
		b.WriteByte('-')
	}
	b.WriteString(symbol)
	b.WriteString(groupThousands(strings.TrimPrefix(strconv.FormatInt(whole, 10), "-")))

	if digits > 0 {
		fraction := strconv.FormatInt(rest, 10)
		fraction = strings.Repeat("0", digits-len(fraction)) + fraction
		for o.trim && len(fraction) > o.minFractionDigits && fraction[len(fraction)-1] == '0' {
			fraction = fraction[:len(fraction)-1]
		}
		if fraction != "" {
			b.WriteByte('.')
			b.WriteString(fraction)
		}
	}
	return b.String()
}

func groupThousands(digits string) string {
	if len(digits) <= 3 {
		return digits
	}
	var b strings.Builder
	lead := len(digits) % 3
	if lead > 0 {
		b.WriteString(digits[:lead])
	}
	for i := lead; i < len(digits); i += 3 {
		if b.Len() > 0 {
			b.WriteByte(',')
		}
		b.WriteString(digits[i : i+3])
	}
	return b.String()
}

// currencyFormat returns the symbol and the number of fraction digits for an
// upper-case currency code. An empty symbol means the code has no symbol.
func currencyFormat(code string) (symbol string, digits int) {
	switch code {
	case "USD":
		return "$", 2
	case "EUR":
		return "€", 2
	case "GBP":
		return "£", 2
	case "JPY":
		return "¥", 0
	case "CAD":
		return "CA$", 2
	case "AUD":
		return "A$", 2
	case "NZD":
		return "NZ$", 2
	case "HKD":
		return "HK$", 2
	case "MXN":
		return "MX$", 2
	case "TWD":
		return "NT$", 2
	case "BRL":
		return "R$", 2
	case "CNY":
		return "CN¥", 2
	case "INR":
		return "₹", 2
	case "ILS":
		return "₪", 2
	case "KRW":
		return "₩", 0
	case "PHP":
		return "₱", 2
	case "VND":
		return "₫", 0
	case "XAF":
		return "FCFA", 0
	case "XOF":
		return "F CFA", 0
	case "XPF":
		return "CFPF", 0
	case "BIF", "CLP", "DJF", "GNF", "ISK", "KMF", "MGA", "PYG", "RWF", "UGX", "VUV":
		return "", 0
	case "BHD", "IQD", "JOD", "KWD", "LYD", "OMR", "TND":
		return "", 3
	default:
		return "", 2
	}
}
