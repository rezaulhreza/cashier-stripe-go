package cashier_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	cashier "github.com/rezaulhreza/cashier-stripe-go"
)

func lookup(m map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) { v, ok := m[k]; return v, ok }
}

func TestConfigFromLookupReadsEnvNames(t *testing.T) {
	t.Parallel()

	cfg, err := cashier.ConfigFromLookup(lookup(map[string]string{
		"STRIPE_SECRET":            "sk_test_9",
		"STRIPE_KEY":               "pk_test_9",
		"STRIPE_WEBHOOK_SECRET":    "whsec_9",
		"STRIPE_WEBHOOK_TOLERANCE": "600",
		"CASHIER_PATH":             "billing",
		"CASHIER_CURRENCY":         "gbp",
		"CASHIER_CURRENCY_LOCALE":  "en_GB",
	}))
	if err != nil {
		t.Fatalf("ConfigFromLookup() error = %v", err)
	}
	want := cashier.Config{
		Secret:           "sk_test_9",
		Key:              "pk_test_9",
		WebhookSecret:    "whsec_9",
		WebhookTolerance: 600 * time.Second,
		Path:             "billing",
		Currency:         "gbp",
		CurrencyLocale:   "en_GB",
	}
	if cfg.Secret != want.Secret || cfg.Key != want.Key || cfg.WebhookSecret != want.WebhookSecret ||
		cfg.WebhookTolerance != want.WebhookTolerance || cfg.Path != want.Path ||
		cfg.Currency != want.Currency || cfg.CurrencyLocale != want.CurrencyLocale {
		t.Errorf("ConfigFromLookup() = %+v, want %+v", cfg, want)
	}
}

func TestConfigFromLookupTreatsEmptyValuesAsUnset(t *testing.T) {
	t.Parallel()

	cfg, err := cashier.ConfigFromLookup(lookup(map[string]string{
		"STRIPE_SECRET":            "sk_test_9",
		"STRIPE_WEBHOOK_TOLERANCE": "",
		"CASHIER_CURRENCY":         "",
	}))
	if err != nil {
		t.Fatalf("ConfigFromLookup() error = %v", err)
	}
	if cfg.WebhookTolerance != 0 || cfg.Currency != "" {
		t.Errorf("empty values were read as set: %+v", cfg)
	}

	_, err = cashier.ConfigFromLookup(lookup(map[string]string{"STRIPE_SECRET": ""}))
	if !errors.Is(err, cashier.ErrMissingConfig) {
		t.Errorf("empty STRIPE_SECRET: error = %v, want ErrMissingConfig", err)
	}
}

func TestConfigFromLookupTreatsBlankValuesAsUnset(t *testing.T) {
	t.Parallel()

	for _, secret := range []string{" ", "   ", "\t", " \n "} {
		_, err := cashier.ConfigFromLookup(lookup(map[string]string{"STRIPE_SECRET": secret}))
		if !errors.Is(err, cashier.ErrMissingConfig) {
			t.Errorf("STRIPE_SECRET %q: error = %v, want ErrMissingConfig", secret, err)
		}
	}

	cfg, err := cashier.ConfigFromLookup(lookup(map[string]string{
		"STRIPE_SECRET":            "sk_test_9",
		"STRIPE_KEY":               "  ",
		"STRIPE_WEBHOOK_SECRET":    "  ",
		"STRIPE_WEBHOOK_TOLERANCE": " ",
		"CASHIER_PATH":             " billing ",
		"CASHIER_CURRENCY":         " ",
		"CASHIER_CURRENCY_LOCALE":  " ",
	}))
	if err != nil {
		t.Fatalf("ConfigFromLookup() error = %v", err)
	}
	want := cashier.Config{Secret: "sk_test_9", Path: "billing"}
	if cfg.Secret != want.Secret || cfg.Path != want.Path || cfg.Key != "" || cfg.WebhookSecret != "" ||
		cfg.WebhookTolerance != 0 || cfg.Currency != "" || cfg.CurrencyLocale != "" {
		t.Errorf("ConfigFromLookup() = %+v, want only Secret and Path set", cfg)
	}

	padded := " sk_test_9\n"
	cfg, err = cashier.ConfigFromLookup(lookup(map[string]string{"STRIPE_SECRET": padded}))
	if err != nil || cfg.Secret != "sk_test_9" {
		t.Errorf("padded STRIPE_SECRET: Secret = %q, error = %v, want it trimmed", cfg.Secret, err)
	}
}

func TestConfigFromLookupRequiresStripeSecret(t *testing.T) {
	t.Parallel()

	_, err := cashier.ConfigFromLookup(lookup(nil))
	if !errors.Is(err, cashier.ErrMissingConfig) {
		t.Fatalf("error = %v, want ErrMissingConfig", err)
	}
	if !strings.Contains(err.Error(), "STRIPE_SECRET") {
		t.Errorf("error %q does not name STRIPE_SECRET", err)
	}
}

func TestConfigFromLookupRejectsBadTolerance(t *testing.T) {
	t.Parallel()

	for _, value := range []string{"soon", "-5", "1.5", "9223372036854775807"} {
		t.Run(value, func(t *testing.T) {
			t.Parallel()

			_, err := cashier.ConfigFromLookup(lookup(map[string]string{
				"STRIPE_SECRET":            "sk_test_9",
				"STRIPE_WEBHOOK_TOLERANCE": value,
			}))
			if !errors.Is(err, cashier.ErrMissingConfig) {
				t.Fatalf("error = %v, want ErrMissingConfig", err)
			}
			if !strings.Contains(err.Error(), "STRIPE_WEBHOOK_TOLERANCE") {
				t.Errorf("error %q does not name STRIPE_WEBHOOK_TOLERANCE", err)
			}
		})
	}
}

func TestConfigHidesSecrets(t *testing.T) {
	t.Parallel()

	cfg := cashier.Config{Secret: "sk_live_abc", WebhookSecret: "whsec_abc", Currency: "gbp"}

	var logLine strings.Builder
	slog.New(slog.NewTextHandler(&logLine, nil)).Info("start", slog.Any("config", cfg))

	outputs := map[string]string{
		"%v":   fmt.Sprintf("%v", cfg),
		"%+v":  fmt.Sprintf("%+v", cfg),
		"%#v":  fmt.Sprintf("%#v", cfg),
		"slog": logLine.String(),
	}
	for name, out := range outputs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for _, secret := range []string{"sk_live_abc", "whsec_abc"} {
				if strings.Contains(out, secret) {
					t.Errorf("output leaks %q: %s", secret, out)
				}
			}
			for _, want := range []string{"gbp", "[redacted]"} {
				if !strings.Contains(out, want) {
					t.Errorf("output lacks %q: %s", want, out)
				}
			}
		})
	}
}

func TestConfigShowsEmptySecretsAsEmpty(t *testing.T) {
	t.Parallel()

	cfg := cashier.Config{Currency: "gbp"}

	var logLine strings.Builder
	slog.New(slog.NewTextHandler(&logLine, nil)).Info("start", slog.Any("config", cfg))

	outputs := map[string]string{
		"String":   cfg.String(),
		"GoString": cfg.GoString(),
		"slog":     logLine.String(),
	}
	for name, out := range outputs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if strings.Contains(out, "[redacted]") {
				t.Errorf("unset secrets are shown as redacted: %s", out)
			}
			if !strings.Contains(out, "gbp") {
				t.Errorf("output lacks %q: %s", "gbp", out)
			}
		})
	}
}

func TestConfigFromLookupRejectsNilLookup(t *testing.T) {
	t.Parallel()

	_, err := cashier.ConfigFromLookup(nil)
	if !errors.Is(err, cashier.ErrMissingConfig) {
		t.Errorf("error = %v, want ErrMissingConfig", err)
	}
}

func TestConfigJSONOmitsSecrets(t *testing.T) {
	t.Parallel()

	cfg := cashier.Config{
		Secret:         "sk_live_abc",
		WebhookSecret:  "whsec_abc",
		Currency:       "gbp",
		FormatCurrency: func(int64, string, string) string { return "" },
	}
	out, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("json.Marshal() error = %v", err)
	}
	for _, secret := range []string{"sk_live_abc", "whsec_abc"} {
		if strings.Contains(string(out), secret) {
			t.Errorf("JSON leaks %q: %s", secret, out)
		}
	}
	if !strings.Contains(string(out), "gbp") {
		t.Errorf("JSON lacks %q: %s", "gbp", out)
	}
}
