package bencode

import (
	"bytes"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
)

func TestParseReadsEachKind(t *testing.T) {
	value, err := Parse([]byte("d3:agei-7e4:name4:\xffabc4:tagsl1:ai0eee"))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	dict, err := value.Dict()
	if err != nil {
		t.Fatalf("Dict() error = %v", err)
	}

	if age, err := dict.Int("age"); err != nil || age != -7 {
		t.Errorf("Int(age) = %d, %v, want -7", age, err)
	}
	if name, err := dict.Text("name"); err != nil || name != "\xffabc" {
		t.Errorf("Text(name) = %q, %v, want %q", name, err, "\xffabc")
	}
	tags, err := dict.List("tags")
	if err != nil || len(tags) != 2 {
		t.Fatalf("List(tags) = %v, %v, want 2 values", tags, err)
	}
	if tag, err := tags[0].Text(); err != nil || tag != "a" {
		t.Errorf("tags[0].Text() = %q, %v, want a", tag, err)
	}
	if tag, err := tags[1].Int(); err != nil || tag != 0 {
		t.Errorf("tags[1].Int() = %d, %v, want 0", tag, err)
	}
}

func TestParseAcceptsTheLargestIntegers(t *testing.T) {
	for _, want := range []int64{math.MaxInt64, math.MinInt64} {
		value, err := Parse(fmt.Appendf(nil, "i%de", want))
		if err != nil {
			t.Fatalf("Parse() of %d: error = %v", want, err)
		}
		if number, err := value.Int(); err != nil || number != want {
			t.Errorf("Int() = %d, %v, want %d", number, err, want)
		}
	}
}

func TestParseAcceptsTextUpToTheEnd(t *testing.T) {
	value, err := Parse([]byte("3:abc"))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if text, err := value.Text(); err != nil || text != "abc" {
		t.Errorf("Text() = %q, %v, want abc", text, err)
	}
}

func TestRawKeepsTheOriginalBytes(t *testing.T) {
	// The keys aren't sorted, so encoding the value again would change it.
	const info = "d1:bi1e1:ai2ee"
	value, err := Parse([]byte("d4:info" + info + "e"))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	dict, err := value.Dict()
	if err != nil {
		t.Fatalf("Dict() error = %v", err)
	}
	if raw := string(dict["info"].Raw()); raw != info {
		t.Errorf("Raw() = %q, want %q", raw, info)
	}
}

func TestParsePrefixReturnsTheRest(t *testing.T) {
	value, rest, err := ParsePrefix([]byte("d1:ai1eeDATA"))
	if err != nil {
		t.Fatalf("ParsePrefix() error = %v", err)
	}
	if raw := string(value.Raw()); raw != "d1:ai1ee" {
		t.Errorf("ParsePrefix() value = %q, want d1:ai1ee", raw)
	}
	if string(rest) != "DATA" {
		t.Errorf("ParsePrefix() rest = %q, want DATA", rest)
	}
}

func TestAppendToRawKeepsTheRest(t *testing.T) {
	value, rest, err := ParsePrefix([]byte("i1eDATA"))
	if err != nil {
		t.Fatalf("ParsePrefix() error = %v", err)
	}
	if appended := append(value.Raw(), '!'); string(appended) != "i1e!" {
		t.Errorf("append(Raw(), '!') = %q, want i1e!", appended)
	}
	if string(rest) != "DATA" {
		t.Errorf("rest = %q after appending to Raw(), want DATA", rest)
	}
}

func TestParseAcceptsNestingUpToTheLimit(t *testing.T) {
	const lists = maxDepth + 1 // The outermost list isn't inside another value.
	if _, err := Parse([]byte(strings.Repeat("l", lists) + strings.Repeat("e", lists))); err != nil {
		t.Errorf("Parse() of %d nested lists: error = %v", lists, err)
	}
}

func TestParseRejectsInvalidInput(t *testing.T) {
	tests := map[string]string{
		"empty":                  "",
		"unknown kind":           "x",
		"bytes after the value":  "i1ei2e",
		"integer without end":    "i12",
		"integer without digits": "ie",
		"integer with zeros":     "i012e",
		"negative zero":          "i-0e",
		"integer with a plus":    "i+1e",
		"integer too large":      "i9223372036854775808e",
		"text without colon":     "3abc",
		"text cut off":           "4:abc",
		"text length with zeros": "03:abc",
		"text length too large":  "99999999999999999999:a",
		"list without end":       "li1e",
		"dictionary without end": "d1:ai1e",
		"key without value":      "d1:ae",
		"key that isn't text":    "di1ei2ee",
		"key that repeats":       "d1:ai1e1:ai2ee",
		"negative text length":   "-1:a",
		"lists too deep":         strings.Repeat("l", maxDepth+2) + strings.Repeat("e", maxDepth+2),
		"dictionaries too deep":  strings.Repeat("d1:a", maxDepth+2) + "i1e" + strings.Repeat("e", maxDepth+2),
	}
	for name, input := range tests {
		t.Run(name, func(t *testing.T) {
			if value, err := Parse([]byte(input)); err == nil {
				t.Errorf("Parse(%.20q) = %q, want an error", input, value.Raw())
			}
		})
	}
}

func TestAccessorsRejectOtherKinds(t *testing.T) {
	value, err := Parse([]byte("d1:ii1e1:t1:xe"))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	dict, err := value.Dict()
	if err != nil {
		t.Fatalf("Dict() error = %v", err)
	}

	calls := map[string]func() error{
		"Int of a text":       func() error { _, err := dict.Int("t"); return err },
		"Text of an integer":  func() error { _, err := dict.Text("i"); return err },
		"List of an integer":  func() error { _, err := dict.List("i"); return err },
		"Dict of an integer":  func() error { _, err := dict.Dict("i"); return err },
		"Int of no value":     func() error { _, err := dict.Int("missing"); return err },
		"Int of a dictionary": func() error { _, err := value.Int(); return err },
	}
	for name, call := range calls {
		if call() == nil {
			t.Errorf("%s: error = nil, want an error", name)
		}
	}
}

func TestEncode(t *testing.T) {
	value := map[string]any{
		"b": []any{1, int64(-2), "x"},
		"a": map[string]any{},
		"c": "",
	}
	const want = "d1:ade1:bli1ei-2e1:xe1:c0:e"
	encoded, err := Encode(value)
	if err != nil {
		t.Fatalf("Encode() error = %v", err)
	}
	if string(encoded) != want {
		t.Errorf("Encode() = %q, want %q", encoded, want)
	}

	for name, value := range map[string]any{
		"list":       []any{1.5},
		"dictionary": map[string]any{"a": 1.5},
	} {
		if encoded, err := Encode(value); err == nil {
			t.Errorf("Encode() of a %s with 1.5 = %q, want an error", name, encoded)
		}
	}
}

func FuzzParse(f *testing.F) {
	for _, seed := range []string{"i1e", "3:abc", "l1:ae", "d1:ali1eee", "d1:b0:1:a0:e"} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, input []byte) {
		value, rest, err := ParsePrefix(input)
		if err != nil {
			return
		}
		if joined := slices.Concat(value.Raw(), rest); !bytes.Equal(joined, input) {
			t.Errorf("ParsePrefix(%q) = %q and %q, which don't add up to the input", input, value.Raw(), rest)
		}
		if _, err := Parse(value.Raw()); err != nil {
			t.Errorf("Parse(%q) error = %v, want the value that ParsePrefix returned", value.Raw(), err)
		}
	})
}
