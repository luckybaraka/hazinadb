package btree

import (
	"bytes"
	"errors"
	"testing"
)

func leafEntries(pairs ...string) []entry {
	var out []entry
	for i := 0; i < len(pairs); i += 2 {
		out = append(out, entry{key: []byte(pairs[i]), value: []byte(pairs[i+1])})
	}
	return out
}

func TestLeafRoundTrip(t *testing.T) {
	in := leafEntries("apple", "1", "banana", "", "cherry", "three")
	n := encode(TypeLeaf, in)
	if err := n.validate(); err != nil {
		t.Fatal(err)
	}
	for i, got := range n.entries(0) {
		if !bytes.Equal(got.key, in[i].key) || !bytes.Equal(got.value, in[i].value) {
			t.Errorf("entry %d = %q:%q, want %q:%q", i, got.key, got.value, in[i].key, in[i].value)
		}
	}
}

func TestInternalRoundTrip(t *testing.T) {
	n := encode(TypeInternal, []entry{{key: []byte("a"), child: 7}, {key: []byte("m"), child: 1 << 40}})
	if err := n.validate(); err != nil {
		t.Fatal(err)
	}
	if n.child(0) != 7 || n.child(1) != 1<<40 || string(n.key(1)) != "m" {
		t.Fatalf("unexpected contents: %v", n.entries(0))
	}
}

func TestMaximumPairFitsInOnePage(t *testing.T) {
	n := encode(TypeLeaf, []entry{{key: make([]byte, MaxKeySize), value: make([]byte, MaxValueSize)}})
	if err := n.validate(); err != nil {
		t.Fatal(err)
	}
	if n.size() > PageSize {
		t.Fatalf("size %d exceeds the page", n.size())
	}
}

func TestSearch(t *testing.T) {
	n := encode(TypeLeaf, leafEntries("b", "", "d", "", "f", ""))
	for _, tc := range []struct {
		key   string
		pos   int
		found bool
		child int
	}{
		{"a", 0, false, 0}, {"b", 0, true, 0}, {"c", 1, false, 0},
		{"d", 1, true, 1}, {"f", 2, true, 2}, {"g", 3, false, 2},
	} {
		pos, found := n.search([]byte(tc.key))
		if pos != tc.pos || found != tc.found {
			t.Errorf("search(%q) = %d, %v; want %d, %v", tc.key, pos, found, tc.pos, tc.found)
		}
		if got := n.childFor([]byte(tc.key)); got != tc.child {
			t.Errorf("childFor(%q) = %d, want %d", tc.key, got, tc.child)
		}
	}
}

func TestValidateRejectsInvalidSizes(t *testing.T) {
	for _, e := range []entry{
		{key: nil},
		{key: make([]byte, MaxKeySize+1)},
		{key: []byte("k"), value: make([]byte, MaxValueSize+1)},
	} {
		if err := encode(TypeLeaf, []entry{e}).validate(); !errors.Is(err, ErrCorrupt) {
			t.Errorf("key %d, value %d: got %v, want ErrCorrupt", len(e.key), len(e.value), err)
		}
	}
}

func FuzzValidate(f *testing.F) {
	f.Add([]byte(encode(TypeLeaf, leafEntries("a", "1", "b", "2")))[:64])
	f.Add([]byte{1, 0, 255, 255})
	f.Fuzz(func(t *testing.T, data []byte) {
		n := make(node, PageSize)
		copy(n, data)
		if err := n.validate(); err != nil {
			if !errors.Is(err, ErrCorrupt) {
				t.Fatalf("unexpected error type: %v", err)
			}
			return
		}
		n.entries(0) // Must not panic on any page that validates.
		n.size()
	})
}
