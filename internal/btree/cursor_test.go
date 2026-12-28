package btree

import (
	"fmt"
	"testing"
)

func cursorTree(t *testing.T, n int) *Cursor {
	t.Helper()
	mem := NewMemory()
	tree := New(mem, 0)
	for i := range n {
		if err := tree.Set(fmt.Appendf(nil, "%05d", i*2), fmt.Append(nil, i)); err != nil {
			t.Fatal(err)
		}
	}
	return NewCursor(mem, tree.Root())
}

func TestCursorWalksBothWays(t *testing.T) {
	const n = 3000
	c := cursorTree(t, n)
	i := 0
	err := c.SeekGE(nil)
	for ; err == nil && c.Valid(); err = c.Next() {
		if want := fmt.Sprintf("%05d", i*2); string(c.Key()) != want || string(c.Value()) != fmt.Sprint(i) {
			t.Fatalf("position %d is %s=%s", i, c.Key(), c.Value())
		}
		i++
	}
	if err != nil || i != n {
		t.Fatalf("forward scan saw %d keys, err %v", i, err)
	}
	err = c.SeekLE(nil)
	for ; err == nil && c.Valid(); err = c.Prev() {
		i--
		if want := fmt.Sprintf("%05d", i*2); string(c.Key()) != want {
			t.Fatalf("got %s, want %s", c.Key(), want)
		}
	}
	if err != nil || i != 0 {
		t.Fatalf("backward scan stopped at %d, err %v", i, err)
	}
}

func TestCursorSeek(t *testing.T) {
	const n = 1000
	c := cursorTree(t, n)
	for k := range 2*n + 1 {
		key := fmt.Appendf(nil, "%05d", k)
		if err := c.SeekGE(key); err != nil {
			t.Fatal(err)
		}
		if want := (k + 1) / 2 * 2; want < 2*n {
			if !c.Valid() || string(c.Key()) != fmt.Sprintf("%05d", want) {
				t.Fatalf("SeekGE(%s) missed %05d", key, want)
			}
		} else if c.Valid() {
			t.Fatalf("SeekGE(%s) = %s, want none", key, c.Key())
		}
		if err := c.SeekLE(key); err != nil {
			t.Fatal(err)
		}
		if want := min(k/2*2, 2*n-2); !c.Valid() || string(c.Key()) != fmt.Sprintf("%05d", want) {
			t.Fatalf("SeekLE(%s) missed %05d", key, want)
		}
	}
	if err := c.SeekLE([]byte("0")); err != nil || c.Valid() {
		t.Fatalf("SeekLE before the first key: valid=%v err=%v", c.Valid(), err)
	}
}

func TestCursorOnEmptyTree(t *testing.T) {
	c := NewCursor(NewMemory(), 0)
	if err := c.SeekGE(nil); err != nil || c.Valid() {
		t.Fatal("cursor on an empty tree must not be valid")
	}
	if err := c.SeekLE(nil); err != nil || c.Valid() {
		t.Fatal("cursor on an empty tree must not be valid")
	}
}
