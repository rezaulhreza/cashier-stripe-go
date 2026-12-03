package cashier_test

import (
	"testing"

	cashier "github.com/rezaulhreza/cashier-stripe-go"
)

func TestFormatAmount(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		amount   int64
		currency string
		opts     []cashier.FormatOption
		want     string
	}{
		{"usd", 1000, "usd", nil, "$10.00"},
		{"trim all zeros", 1000, "usd", []cashier.FormatOption{cashier.WithMinFractionDigits(0)}, "$10"},
		{"trim keeps significant digit", 1050, "usd", []cashier.FormatOption{cashier.WithMinFractionDigits(0)}, "$10.5"},
		{"negative", -200, "usd", nil, "-$2.00"},
		{"thousands", 123456, "usd", nil, "$1,234.56"},
		{"gbp", 500, "gbp", nil, "£5.00"},
		{"upper-case code", 1000, "EUR", nil, "€10.00"},
		{"zero-decimal", 1000, "jpy", nil, "¥1,000"},
		{"three decimals without symbol", 1234, "kwd", nil, "KWD 1.234"},
		{"unknown code", 1000, "xyz", nil, "XYZ 10.00"},
		{"millions", 123456789, "usd", nil, "$1,234,567.89"},
		{"zero", 0, "usd", nil, "$0.00"},
		{"under one unit", 5, "usd", nil, "$0.05"},
		{"negative without symbol", -1234, "kwd", nil, "-KWD 1.234"},
		{"zero-decimal without symbol", 1500, "krw", nil, "₩1,500"},
		{"isk", 500, "isk", nil, "ISK 5"},
		{"isk thousands", 150000, "isk", nil, "ISK 1,500"},
		{"negative isk", -500, "isk", nil, "-ISK 5"},
		{"ugx", 123400, "ugx", nil, "UGX 1,234"},
		{"upper-case ugx", 123400, "UGX", nil, "UGX 1,234"},
		{"zero-decimal code without symbol", 1500, "clp", nil, "CLP 1,500"},
		{"multi-letter symbol", 1000, "cad", nil, "CA$10.00"},
		{"minimum of one digit", 1000, "usd", []cashier.FormatOption{cashier.WithMinFractionDigits(1)}, "$10.0"},
		{"minimum above exponent is capped", 1000, "usd", []cashier.FormatOption{cashier.WithMinFractionDigits(5)}, "$10.00"},
		{"negative minimum is zero", 1000, "usd", []cashier.FormatOption{cashier.WithMinFractionDigits(-1)}, "$10"},
		{"negative under one unit", -5, "usd", nil, "-$0.05"},
		{"negative zero-decimal", -1000, "jpy", nil, "-¥1,000"},
		{"smallest int64", -9223372036854775808, "usd", nil, "-$92,233,720,368,547,758.08"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := cashier.FormatAmount(tt.amount, tt.currency, "en", tt.opts...); got != tt.want {
				t.Errorf("FormatAmount(%d, %q) = %q, want %q", tt.amount, tt.currency, got, tt.want)
			}
		})
	}
}

func TestFormatAmountIgnoresLocale(t *testing.T) {
	t.Parallel()

	if got, want := cashier.FormatAmount(123456, "eur", "de_DE"), "€1,234.56"; got != want {
		t.Errorf("FormatAmount() = %q, want %q", got, want)
	}
}
