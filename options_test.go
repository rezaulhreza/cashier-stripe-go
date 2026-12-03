package cashier

import (
	"maps"
	"testing"
)

func TestMergeOptionsCallerWins(t *testing.T) {
	t.Parallel()

	defaults := Options{"customer": "cus_1", "return_url": "https://app.example/home"}
	caller := Options{"return_url": "https://app.example/x"}
	defaultsBefore, callerBefore := maps.Clone(defaults), maps.Clone(caller)

	got := mergeOptions(defaults, caller)

	if got["return_url"] != "https://app.example/x" {
		t.Errorf("return_url = %v, want the caller value", got["return_url"])
	}
	if got["customer"] != "cus_1" {
		t.Errorf("customer = %v, want the default value", got["customer"])
	}
	if !maps.Equal(defaults, defaultsBefore) || !maps.Equal(caller, callerBefore) {
		t.Errorf("mergeOptions changed an input: defaults %v, caller %v", defaults, caller)
	}
}

func TestMergeOptionsNilInputs(t *testing.T) {
	t.Parallel()

	got := mergeOptions(nil, nil)
	if got == nil || len(got) != 0 {
		t.Errorf("mergeOptions(nil, nil) = %#v, want an empty non-nil map", got)
	}
}
