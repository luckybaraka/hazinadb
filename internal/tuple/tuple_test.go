package tuple

import (
	"bytes"
	"math"
	"slices"
	"testing"
)

func sign(n int) int { return max(-1, min(1, n)) }

func TestEncodingPreservesOrder(t *testing.T) {
	for name, values := range map[string][]Value{
		"int": {NewInt(math.MinInt64), NewInt(-256), NewInt(-1), NewInt(0), NewInt(1),
			NewInt(255), NewInt(256), NewInt(math.MaxInt64)},
		"text": {NewText(""), NewText("\x00"), NewText("\x00\x00"), NewText("\x00\x01"), NewText("\x01"),
			NewText("a"), NewText("a\x00"), NewText("a\x00b"), NewText("a\x01"), NewText("ab"),
			NewText("b"), NewText("é"), NewText("\xff"), NewText("\xff\xff")},
		"bool": {NewBool(false), NewBool(true)},
	} {
		for i, a := range values {
			for j, b := range values {
				// A second column must not affect the order of the first.
				ka, kb := Append(nil, a, NewInt(-int64(i))), Append(nil, b, NewInt(-int64(j)))
				if got, want := bytes.Compare(ka, kb), sign(i-j); got != want {
					t.Errorf("%s: %q and %q compare as %d, want %d", name, a, b, got, want)
				}
				if got := Compare(a, b); got != sign(i-j) {
					t.Errorf("%s: Compare(%q, %q) = %d", name, a, b, got)
				}
			}
		}
	}
}

func TestPrefixEnd(t *testing.T) {
	prefix := Append(nil, NewText("a"))
	end := PrefixEnd(prefix)
	for _, v := range []Value{NewInt(math.MaxInt64), NewText("\xff\xff"), NewBool(true)} {
		if bytes.Compare(Append(bytes.Clone(prefix), v), end) >= 0 {
			t.Errorf("key with suffix %q is not below the prefix end", v)
		}
	}
	for _, s := range []string{"a\x00", "a\x01", "b"} {
		if bytes.Compare(Append(nil, NewText(s)), end) <= 0 {
			t.Errorf("unrelated key %q is below the prefix end", s)
		}
	}
}

func FuzzRoundTrip(f *testing.F) {
	f.Add(int64(-5), "a\x00b", true)
	f.Fuzz(func(t *testing.T, n int64, s string, b bool) {
		in := []Value{NewText(s), NewInt(n), NewBool(b), NewText(s)}
		out, err := Decode(Append(nil, in...))
		if err != nil || !slices.Equal(in, out) {
			t.Fatalf("Decode = %v, %v; want %v", out, err, in)
		}
	})
}

func FuzzDecode(f *testing.F) {
	f.Add([]byte{2, 'a', 0})
	f.Add([]byte{1, 0, 0})
	f.Fuzz(func(t *testing.T, data []byte) {
		values, err := Decode(data)
		if err == nil && !bytes.Equal(Append(nil, values...), data) {
			t.Fatalf("%x decodes to %v, which encodes differently", data, values)
		}
	})
}
