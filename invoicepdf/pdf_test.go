package invoicepdf

import (
	"bytes"
	"strings"
	"testing"
)

func TestEncode(t *testing.T) {
	t.Parallel()
	tests := []struct {
		in   string
		want []byte
	}{
		{"Plain ASCII 123", []byte("Plain ASCII 123")},
		{"£€é…–", []byte{0xa3, 0x80, 0xe9, 0x85, 0x96}},
		{"tab\there", []byte("tab here")},
		{"Ω李😀", []byte("???")},
		{"bell\x07nul\x00del\x7f", []byte("bell?nul?del?")},
		{"\u0081", []byte("?")},
		{"bad \xff byte", []byte("bad ? byte")},
	}
	for _, tt := range tests {
		if got := encode(tt.in); !bytes.Equal(got, tt.want) {
			t.Errorf("encode(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestWriteStringEscapes(t *testing.T) {
	t.Parallel()
	var b bytes.Buffer
	writeString(&b, encode(`a(b)c\d £`))
	if got := b.String(); got != `(a\(b\)c\\d \243)` {
		t.Fatalf("writeString = %s", got)
	}
}

func TestNum(t *testing.T) {
	t.Parallel()
	for in, want := range map[float64]string{0: "0", 595.28: "595.28", 12.5: "12.5", 10: "10", -0.001: "0", 1.005e3: "1005", 3.14159: "3.14"} {
		if got := num(in); got != want {
			t.Errorf("num(%v) = %q, want %q", in, got, want)
		}
	}
}

func TestWidth(t *testing.T) {
	t.Parallel()
	// "Hello" in Helvetica: H 722, e 556, l 222, l 222, o 556.
	if got := width([]byte("Hello"), regular, 10); got != 22.78 {
		t.Fatalf("width = %v, want 22.78", got)
	}
	if width([]byte("Hello"), bold, 10) <= width([]byte("Hello"), regular, 10) {
		t.Fatal("bold text is not wider than regular text")
	}
}

func TestWrap(t *testing.T) {
	t.Parallel()
	lines := wrap("one two three four five six seven eight nine ten", regular, 10, 60)
	if len(lines) < 3 {
		t.Fatalf("wrap = %q, want several lines", lines)
	}
	for _, l := range lines {
		if width(encode(l), regular, 10) > 60 {
			t.Errorf("line %q is wider than 60 points", l)
		}
	}
	if strings.Join(lines, " ") != "one two three four five six seven eight nine ten" {
		t.Errorf("wrap lost words: %q", lines)
	}

	long := wrap(strings.Repeat("x", 100), regular, 10, 50)
	if len(long) < 2 || strings.Join(long, "") != strings.Repeat("x", 100) {
		t.Errorf("long word = %q", long)
	}
	if got := wrap("first\r\nsecond", regular, 10, 500); len(got) != 2 || got[0] != "first" || got[1] != "second" {
		t.Errorf("line breaks = %q", got)
	}
}

func TestSafeAmount(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"£1.00":     "£1.00",
		"₹1,500.00": "INR 1,500.00",
		"-₹5.00":    "-INR 5.00",
	} {
		if got := safeAmount(in, "inr"); got != want {
			t.Errorf("safeAmount(%q) = %q, want %q", in, got, want)
		}
	}
}
