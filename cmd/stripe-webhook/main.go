// Command stripe-webhook creates the Stripe webhook endpoint that an app
// built on github.com/rezaulhreza/cashier-stripe-go needs. The endpoint sends
// the events that the library handles, on the Stripe API version that the
// library uses.
//
// It reads the Stripe secret key from the STRIPE_SECRET environment variable,
// so that the key does not go into the shell history:
//
//	STRIPE_SECRET=sk_test_... stripe-webhook -url https://example.com/stripe/webhook
//
// Flags:
//
//	-url string          the URL that Stripe sends events to (required)
//	-description string  a description to show in the Stripe dashboard
//	-disabled            create the endpoint turned off
//
// It prints the endpoint ID and its signing secret. Set the secret as
// STRIPE_WEBHOOK_SECRET in the app's environment.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"

	cashier "github.com/rezaulhreza/cashier-stripe-go"
	"github.com/stripe/stripe-go/v87"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code := run(ctx, os.Args[1:], os.LookupEnv, os.Stdout, os.Stderr, nil)
	stop()
	os.Exit(code)
}

// run creates the endpoint and returns the exit code: 0 on success, 1 when
// the endpoint cannot be created, and 2 for wrong flags. backends replaces
// Stripe's live API when it is not nil.
func run(ctx context.Context, args []string, lookup func(string) (string, bool), stdout, stderr io.Writer, backends *stripe.Backends) int {
	flags := flag.NewFlagSet("stripe-webhook", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() {
		printf(stderr, "Usage: STRIPE_SECRET=sk_... stripe-webhook -url URL [-description TEXT] [-disabled]\n")
		flags.PrintDefaults()
	}
	endpointURL := flags.String("url", "", "the URL that Stripe sends events to (required)")
	description := flags.String("description", "", "a description to show in the Stripe dashboard")
	disabled := flags.Bool("disabled", false, "create the endpoint turned off")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if flags.NArg() > 0 {
		printf(stderr, "stripe-webhook: unexpected argument %q\n", flags.Arg(0))
		flags.Usage()
		return 2
	}
	if *endpointURL == "" {
		printf(stderr, "stripe-webhook: -url is required\n")
		flags.Usage()
		return 2
	}
	secret, _ := lookup("STRIPE_SECRET")
	if strings.TrimSpace(secret) == "" {
		printf(stderr, "stripe-webhook: set STRIPE_SECRET to your Stripe secret key\n")
		return 1
	}

	cfg := cashier.Config{Secret: secret, Backends: backends}
	opts := cashier.WebhookEndpointOptions{Description: *description, Disabled: *disabled}
	endpoint, err := cashier.CreateWebhookEndpoint(ctx, cfg, *endpointURL, opts)
	if endpoint != nil {
		printf(stdout, "Created webhook endpoint %s for %s.\n", endpoint.ID, endpoint.URL)
		if endpoint.Status == "disabled" {
			printf(stdout, "The endpoint is turned off. Turn it on in the Stripe dashboard when the app is ready.\n")
		}
		printf(stdout, "Signing secret: %s\n", endpoint.Secret)
		printf(stdout, "Set it as STRIPE_WEBHOOK_SECRET in the app's environment. The Stripe dashboard can show it again.\n")
	}
	if err != nil {
		printf(stderr, "stripe-webhook: %v\n", err)
		return 1
	}
	return 0
}

// printf writes to the terminal. A failed write cannot be reported anywhere,
// so its error is ignored.
func printf(w io.Writer, format string, a ...any) {
	_, _ = fmt.Fprintf(w, format, a...)
}
