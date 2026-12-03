// Package form encodes nested request parameters in the bracket notation that
// the Stripe API reads, such as metadata[plan]=pro and items[0][price]=p1.
package form

import (
	"errors"
	"fmt"
	"math"
	"net/url"
	"reflect"
	"sort"
	"strconv"
	"strings"
)

// ErrUnsupported reports a value that Encode cannot represent.
var ErrUnsupported = errors.New("form: unsupported value")

// maxDepth stops a map that contains itself from recursing without end.
const maxDepth = 32

// Encode returns params as a URL-encoded string. Keys are sorted at each
// level, so the same input always gives the same output.
//
// Nested maps encode as a[b]=c and slices as a[0]=x. A nil value, or a nil
// pointer, encodes as an empty value (key=). A map or slice that has no
// members, or whose members are all left out, is left out.
func Encode(params map[string]any) (string, error) {
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var pairs []string
	for _, k := range keys {
		// Taking the value through a pointer keeps its interface kind, so a
		// nil value reaches appendValue as a nil interface and not as an
		// invalid reflect.Value.
		val := params[k]
		var err error
		if pairs, err = appendValue(pairs, k, reflect.ValueOf(&val).Elem(), 0); err != nil {
			return "", err
		}
	}
	return strings.Join(pairs, "&"), nil
}

func appendValue(dst []string, path string, v reflect.Value, depth int) ([]string, error) {
	// Bounded so that a pointer or interface that refers to itself ends in an
	// error and not in an endless loop.
	for range maxDepth + 1 {
		if v.Kind() != reflect.Interface && v.Kind() != reflect.Pointer {
			break
		}
		if v.IsNil() {
			return append(dst, encodeKey(path)+"="), nil
		}
		v = v.Elem()
	}

	switch v.Kind() {
	case reflect.String:
		return appendPair(dst, path, v.String()), nil
	case reflect.Bool:
		return appendPair(dst, path, strconv.FormatBool(v.Bool())), nil
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return appendPair(dst, path, strconv.FormatInt(v.Int(), 10)), nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return appendPair(dst, path, strconv.FormatUint(v.Uint(), 10)), nil
	case reflect.Float32, reflect.Float64:
		f := v.Float()
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return nil, unsupported(path, v.Type())
		}
		return appendPair(dst, path, strconv.FormatFloat(f, 'f', -1, v.Type().Bits())), nil
	case reflect.Map:
		return appendMap(dst, path, v, depth+1)
	case reflect.Slice, reflect.Array:
		return appendList(dst, path, v, depth+1)
	default:
		return nil, unsupported(path, v.Type())
	}
}

func appendMap(dst []string, path string, v reflect.Value, depth int) ([]string, error) {
	if depth > maxDepth {
		return nil, fmt.Errorf("%w at %q: nesting is deeper than %d levels", ErrUnsupported, path, maxDepth)
	}
	if v.Type().Key().Kind() != reflect.String {
		return nil, unsupported(path, v.Type())
	}

	keys := v.MapKeys()
	sort.Slice(keys, func(i, j int) bool { return keys[i].String() < keys[j].String() })
	for _, k := range keys {
		var err error
		if dst, err = appendValue(dst, path+"["+k.String()+"]", v.MapIndex(k), depth); err != nil {
			return nil, err
		}
	}
	return dst, nil
}

func appendList(dst []string, path string, v reflect.Value, depth int) ([]string, error) {
	if depth > maxDepth {
		return nil, fmt.Errorf("%w at %q: nesting is deeper than %d levels", ErrUnsupported, path, maxDepth)
	}
	for i := range v.Len() {
		var err error
		if dst, err = appendValue(dst, path+"["+strconv.Itoa(i)+"]", v.Index(i), depth); err != nil {
			return nil, err
		}
	}
	return dst, nil
}

func appendPair(dst []string, path, value string) []string {
	return append(dst, encodeKey(path)+"="+url.QueryEscape(value))
}

// encodeKey escapes a key path but leaves the brackets, which the API reads
// as structure.
func encodeKey(path string) string {
	escaped := url.QueryEscape(path)
	escaped = strings.ReplaceAll(escaped, "%5B", "[")
	return strings.ReplaceAll(escaped, "%5D", "]")
}

func unsupported(path string, t reflect.Type) error {
	return fmt.Errorf("%w at %q: type %s", ErrUnsupported, path, t)
}
