package form

import (
	"errors"
	"math"
	"net/url"
	"strings"
	"testing"
)

func ptr[T any](v T) *T { return &v }

func TestEncode(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		params map[string]any
		want   string
	}{
		{"space becomes plus", map[string]any{"name": "Ada Lovelace"}, "name=Ada+Lovelace"},
		{"value is escaped", map[string]any{"email": "ada@example.com"}, "email=ada%40example.com"},
		{"nested map", map[string]any{"metadata": map[string]any{"plan": "pro", "seats": 3}}, "metadata[plan]=pro&metadata[seats]=3"},
		{"string slice", map[string]any{"expand": []string{"a.b", "c"}}, "expand[0]=a.b&expand[1]=c"},
		{
			"slice of maps",
			map[string]any{"items": []any{
				map[string]any{"price": "p1"},
				map[string]any{"price": "p2", "quantity": 2},
			}},
			"items[0][price]=p1&items[1][price]=p2&items[1][quantity]=2",
		},
		{"nil", map[string]any{"name": nil}, "name="},
		{"nil pointer and pointer", map[string]any{"name": (*string)(nil), "b": ptr("x")}, "b=x&name="},
		{"empty containers", map[string]any{"metadata": map[string]any{}, "locales": []string{}}, ""},
		{"containers of empty containers", map[string]any{"address": map[string]any{"line2": []any{}}, "ok": true}, "ok=true"},
		{"scalars", map[string]any{"amount": 10.5, "qty": int64(2), "u": uint8(3), "off": false}, "amount=10.5&off=false&qty=2&u=3"},
		{"typed string map", map[string]any{"opts": map[string]string{"k": "v"}}, "opts[k]=v"},
		{"brackets in keys stay literal", map[string]any{"a b": map[string]any{"c&d": "x"}}, "a+b[c%26d]=x"},
		{"empty string is kept", map[string]any{"name": ""}, "name="},
		{"array", map[string]any{"ids": [2]int{7, 8}}, "ids[0]=7&ids[1]=8"},
		{"nil inside slice", map[string]any{"x": []any{nil, "y"}}, "x[0]=&x[1]=y"},
		{"whole float", map[string]any{"f": 3.0}, "f=3"},
		{"no params", nil, ""},
		{"empty nested key stays bracketed", map[string]any{"": map[string]any{"k": "v"}}, "[k]=v"},
		{"empty top-level key", map[string]any{"": "v"}, "=v"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := Encode(tt.params)
			if err != nil {
				t.Fatalf("Encode() error = %v", err)
			}
			if got != tt.want {
				t.Errorf("Encode() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestEncodeRejectsUnsupportedTypes(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		value any
	}{
		{"struct", struct{}{}},
		{"channel", make(chan int)},
		{"map with non-string keys", map[int]string{1: "a"}},
		{"NaN", math.NaN()},
		{"positive infinity", math.Inf(1)},
		{"negative infinity", math.Inf(-1)},
		{"float32 NaN", float32(math.NaN())},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, err := Encode(map[string]any{"x": tt.value})
			if !errors.Is(err, ErrUnsupported) {
				t.Fatalf("Encode() error = %v, want ErrUnsupported", err)
			}
			if !strings.Contains(err.Error(), "x") {
				t.Errorf("error %q does not name the key", err)
			}
		})
	}
}

func TestEncodeNamesNestedKeyPath(t *testing.T) {
	t.Parallel()

	_, err := Encode(map[string]any{"a": []any{map[string]any{"b": make(chan int)}}})
	if !errors.Is(err, ErrUnsupported) {
		t.Fatalf("Encode() error = %v, want ErrUnsupported", err)
	}
	if !strings.Contains(err.Error(), "a[0][b]") {
		t.Errorf("error %q does not name the key path a[0][b]", err)
	}
}

func TestEncodeRejectsDeepNesting(t *testing.T) {
	t.Parallel()

	loop := map[string]any{}
	loop["next"] = loop

	_, err := Encode(loop)
	if !errors.Is(err, ErrUnsupported) {
		t.Fatalf("Encode() error = %v, want ErrUnsupported", err)
	}
}

func TestEncodeRejectsReferenceCycles(t *testing.T) {
	t.Parallel()

	var viaPointer any
	viaPointer = &viaPointer
	viaSlice := []any{nil}
	viaSlice[0] = viaSlice

	tests := []struct {
		name  string
		value any
	}{
		{"pointer and interface", viaPointer},
		{"slice", viaSlice},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, err := Encode(map[string]any{"x": tt.value})
			if !errors.Is(err, ErrUnsupported) {
				t.Fatalf("Encode() error = %v, want ErrUnsupported", err)
			}
		})
	}
}

func FuzzEncode(f *testing.F) {
	f.Add("name", "Ada Lovelace", "k", "v")
	f.Add("a[b]", "%zz&=", "]", "\x00")
	f.Fuzz(func(t *testing.T, k1, v1, k2, v2 string) {
		params := map[string]any{k1: map[string]any{k2: v2}, k2: v1}
		got, err := Encode(params)
		if err != nil {
			t.Fatalf("Encode() error = %v", err)
		}
		again, err := Encode(params)
		if err != nil || again != got {
			t.Fatalf("Encode() is not stable: %q then %q (err %v)", got, again, err)
		}
		if _, err := url.ParseQuery(got); err != nil {
			t.Fatalf("url.ParseQuery(%q) error = %v", got, err)
		}
	})
}
