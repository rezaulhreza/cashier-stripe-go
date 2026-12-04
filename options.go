package cashier

import "maps"

// Options holds the Stripe API parameters for one call. Keys are Stripe's
// parameter names, such as "return_url" or "metadata". Values may be strings,
// numbers, bools, nested Options or maps with string keys, and slices.
//
// A nil value is sent as an empty value (key=), which unsets the field at
// Stripe. A map or slice with no members is left out at any depth, so it
// changes nothing. A value of any other type, such as a struct or a channel,
// makes the call return [ErrInvalidOptions] and sends no request.
//
// An Options value is not safe for concurrent writes. The package never
// changes an Options value that the caller passes in.
type Options map[string]any

// mergeOptions returns a new map that holds defaults overlaid with caller.
// A key in caller replaces the same key in defaults. Nested maps are replaced,
// not merged. Neither input changes.
func mergeOptions(defaults, caller Options) Options {
	merged := make(Options, len(defaults)+len(caller))
	maps.Copy(merged, defaults)
	maps.Copy(merged, caller)
	return merged
}

// asOptions returns a copy of v as Options when v is a map with string
// keys: Options, map[string]any or map[string]string.
func asOptions(v any) (Options, bool) {
	switch m := v.(type) {
	case Options:
		return maps.Clone(m), true
	case map[string]any:
		return Options(maps.Clone(m)), true
	case map[string]string:
		out := make(Options, len(m))
		for k, s := range m {
			out[k] = s
		}
		return out, true
	}
	return nil, false
}
