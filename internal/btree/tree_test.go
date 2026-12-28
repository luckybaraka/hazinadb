package btree

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand/v2"
	"testing"
)

// harness mirrors every tree operation in a map and compares the two.
type harness struct {
	t    *testing.T
	mem  *Memory
	tree *Tree
	want map[string]string
}

func newHarness(t *testing.T) *harness {
	mem := NewMemory()
	return &harness{t: t, mem: mem, tree: New(mem, 0), want: map[string]string{}}
}

func (h *harness) set(key, value string) {
	h.t.Helper()
	if err := h.tree.Set([]byte(key), []byte(value)); err != nil {
		h.t.Fatal(err)
	}
	h.want[key] = value
}

func (h *harness) delete(key string) {
	h.t.Helper()
	found, err := h.tree.Delete([]byte(key))
	if err != nil {
		h.t.Fatal(err)
	}
	if _, ok := h.want[key]; ok != found {
		h.t.Fatalf("Delete(%q) = %v, want %v", key, found, ok)
	}
	delete(h.want, key)
}

// verify checks the invariants, the contents, and that no page is leaked.
func (h *harness) verify() {
	h.t.Helper()
	pages := 0
	if err := Check(h.mem, h.tree.Root(), func(uint64) error { pages++; return nil }); err != nil {
		h.t.Fatal(err)
	}
	if pages != len(h.mem.pages) {
		h.t.Fatalf("tree uses %d pages but %d are allocated", pages, len(h.mem.pages))
	}
	for k, v := range h.want {
		got, found, err := h.tree.Get([]byte(k))
		if err != nil || !found || string(got) != v {
			h.t.Fatalf("Get(%.20q) = %.20q, %v, %v; want %.20q", k, got, found, err, v)
		}
	}
}

func TestSetReplacesAndSplits(t *testing.T) {
	h := newHarness(t)
	for i := range 5000 {
		h.set(fmt.Sprintf("key-%05d", i*7919%5000), fmt.Sprint(i))
	}
	h.set("key-00000", "replaced")
	h.verify()
	if _, found, _ := h.tree.Get([]byte("missing")); found {
		t.Fatal("found a key that was never inserted")
	}
}

func TestKeySmallerThanEverySeparator(t *testing.T) {
	h := newHarness(t)
	for i := 2000; i > 0; i-- {
		h.set(fmt.Sprintf("%05d", i), "v")
	}
	h.verify()
}

func TestLargePairInTheMiddleSplitsThreeWays(t *testing.T) {
	h := newHarness(t)
	h.set("a", string(make([]byte, 1900)))
	h.set("c", string(make([]byte, 1900)))
	h.set("b"+string(make([]byte, MaxKeySize-1)), string(make([]byte, MaxValueSize)))
	h.verify()
	if n, _ := load(h.mem, h.tree.Root()); n.count() != 3 {
		t.Fatalf("root has %d children, want 3", n.count())
	}
}

func TestLimits(t *testing.T) {
	tree := New(NewMemory(), 0)
	for _, tc := range []struct {
		key, value int
		want       error
	}{
		{0, 0, ErrEmptyKey}, {MaxKeySize + 1, 0, ErrKeyTooLarge},
		{1, MaxValueSize + 1, ErrValueTooLarge}, {MaxKeySize, MaxValueSize, nil},
	} {
		if err := tree.Set(make([]byte, tc.key), make([]byte, tc.value)); !errors.Is(err, tc.want) {
			t.Errorf("Set(%d, %d) = %v, want %v", tc.key, tc.value, err, tc.want)
		}
	}
}

func TestDeleteEverythingReturnsToEmpty(t *testing.T) {
	h := newHarness(t)
	for i := range 3000 {
		h.set(fmt.Sprintf("%05d", i), "some value")
	}
	for i := range 3000 {
		h.delete(fmt.Sprintf("%05d", i*7%3000))
		if i%500 == 0 {
			h.verify()
		}
	}
	h.verify()
	if h.tree.Root() != 0 {
		t.Fatal("an empty tree must have no root")
	}
}

func TestRandomOperationsMatchMap(t *testing.T) {
	for seed := range uint64(8) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			rng := rand.New(rand.NewPCG(seed, 1))
			h := newHarness(t)
			for i := range 6000 {
				id := rng.IntN(800)
				key := fmt.Sprintf("%04d", id) + string(bytes.Repeat([]byte("k"), id*id%(MaxKeySize-4)))
				if rng.IntN(5) < 2 {
					h.delete(key)
				} else {
					size := rng.IntN(60)
					if rng.IntN(10) == 0 {
						size = rng.IntN(MaxValueSize + 1)
					}
					h.set(key, string(bytes.Repeat([]byte{byte('a' + i%26)}, size)))
				}
				if i%300 == 0 {
					h.verify()
				}
			}
			h.verify()
		})
	}
}

// A damaged file can contain a node that is its own child.
func TestCycleIsReported(t *testing.T) {
	mem := NewMemory()
	mem.pages[1] = encode(TypeInternal, []entry{{key: []byte("a"), child: 1}})
	tree := New(mem, 1)
	key := []byte("k")
	_, _, getErr := tree.Get(key)
	_, deleteErr := tree.Delete(key)
	for name, err := range map[string]error{
		"Get": getErr, "Delete": deleteErr, "Set": tree.Set(key, nil),
		"SeekGE": tree.Cursor().SeekGE(key), "SeekLE": tree.Cursor().SeekLE(nil),
		"Check": Check(mem, 1, func(uint64) error { return nil }),
	} {
		if !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s: got %v, want ErrCorrupt", name, err)
		}
	}
}
