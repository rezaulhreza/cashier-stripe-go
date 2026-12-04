package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/rezaulhreza/cashier-stripe-go/cashiertest"
)

func env(vars map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) { v, ok := vars[k]; return v, ok }
}

func TestRun(t *testing.T) {
	t.Parallel()
	withKey := env(map[string]string{"STRIPE_SECRET": "sk_test_fake"})
	tests := []struct {
		name       string
		args       []string
		lookup     func(string) (string, bool)
		code       int
		stdout     []string
		stderr     string
		wantCreate bool
	}{
		{
			name: "creates the endpoint", args: []string{"-url", "https://example.com/stripe/webhook"}, lookup: withKey,
			stdout:     []string{"Created webhook endpoint we_fake_1 for https://example.com/stripe/webhook.", "Signing secret: whsec_fake_1", "STRIPE_WEBHOOK_SECRET"},
			wantCreate: true,
		},
		{
			name: "creates it turned off", args: []string{"-url=https://example.com/hook", "-disabled", "-description", "Billing"}, lookup: withKey,
			stdout:     []string{"we_fake_1", "turned off", "Signing secret: whsec_fake_1"},
			wantCreate: true,
		},
		{name: "no URL", args: nil, lookup: withKey, code: 2, stderr: "-url is required"},
		{name: "unknown flag", args: []string{"-url", "https://example.com/hook", "-secret", "sk_live_x"}, lookup: withKey, code: 2, stderr: "flag provided but not defined"},
		{name: "extra argument", args: []string{"-url", "https://example.com/hook", "extra"}, lookup: withKey, code: 2, stderr: `unexpected argument "extra"`},
		{name: "help", args: []string{"-h"}, lookup: withKey, code: 0, stderr: "Usage:"},
		{name: "no secret", args: []string{"-url", "https://example.com/hook"}, lookup: env(nil), code: 1, stderr: "set STRIPE_SECRET"},
		{name: "blank secret", args: []string{"-url", "https://example.com/hook"}, lookup: env(map[string]string{"STRIPE_SECRET": " "}), code: 1, stderr: "set STRIPE_SECRET"},
		{name: "relative URL", args: []string{"-url", "/stripe/webhook"}, lookup: withKey, code: 1, stderr: "not an absolute http or https URL"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			fake := cashiertest.NewFakeStripe()
			var stdout, stderr bytes.Buffer
			code := run(t.Context(), tt.args, tt.lookup, &stdout, &stderr, fake.Backends())
			if code != tt.code {
				t.Fatalf("exit code = %d, want %d; stderr %q", code, tt.code, stderr.String())
			}
			for _, s := range tt.stdout {
				if !strings.Contains(stdout.String(), s) {
					t.Errorf("stdout %q does not contain %q", stdout.String(), s)
				}
			}
			if !strings.Contains(stderr.String(), tt.stderr) {
				t.Errorf("stderr %q does not contain %q", stderr.String(), tt.stderr)
			}
			if created := len(fake.Requests()) > 0; created != tt.wantCreate {
				t.Errorf("request sent = %v, want %v", created, tt.wantCreate)
			}
		})
	}
}

func TestRunSendsTheOptions(t *testing.T) {
	t.Parallel()
	fake := cashiertest.NewFakeStripe()
	var out bytes.Buffer
	args := []string{"-url", "https://example.com/hook", "-description", "Billing", "-disabled"}
	if code := run(t.Context(), args, env(map[string]string{"STRIPE_SECRET": "sk_test_fake"}), &out, &out, fake.Backends()); code != 0 {
		t.Fatalf("exit code = %d: %s", code, out.String())
	}
	reqs := fake.Requests()
	if len(reqs) != 2 || reqs[0].Params.Get("description") != "Billing" || reqs[0].Params.Get("url") != "https://example.com/hook" ||
		reqs[1].Params.Get("disabled") != "true" {
		t.Fatalf("requests = %+v", reqs)
	}
}
