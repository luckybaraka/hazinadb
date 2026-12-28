package btree

import (
	"errors"
	"fmt"
	"slices"
)

// Errors returned for keys and values the tree cannot hold.
var (
	ErrEmptyKey      = errors.New("btree: empty key")
	ErrKeyTooLarge   = errors.New("btree: key exceeds the size limit")
	ErrValueTooLarge = errors.New("btree: value exceeds the size limit")
)

// maxDepth bounds every descent, so that a cycle in a damaged file is reported
// instead of followed forever. A tree this deep would not fit on any disk.
const maxDepth = 64

var errTooDeep = fmt.Errorf("%w: tree is deeper than %d levels", ErrCorrupt, maxDepth)

// Reader loads pages by number.
type Reader interface {
	Read(page uint64) ([]byte, error)
}

// Store loads, allocates and releases pages. Page number 0 is never allocated,
// so the tree uses it to mean "no page".
type Store interface {
	Reader
	Alloc(data []byte) (uint64, error)
	Free(page uint64) error
}

// Tree is an updatable B+tree. The zero root is an empty tree.
type Tree struct {
	store Store
	root  uint64
}

// New returns the tree rooted at root.
func New(store Store, root uint64) *Tree { return &Tree{store: store, root: root} }

// Root returns the page number of the current root, or 0 if the tree is empty.
func (t *Tree) Root() uint64 { return t.root }

// Get returns the value stored under key. The result aliases the page.
func (t *Tree) Get(key []byte) ([]byte, bool, error) { return Get(t.store, t.root, key) }

// Get looks key up in the tree rooted at root. The result aliases the page.
func Get(r Reader, root uint64, key []byte) ([]byte, bool, error) {
	page := root
	for depth := 0; page != 0; depth++ {
		if depth > maxDepth {
			return nil, false, errTooDeep
		}
		n, err := load(r, page)
		if err != nil {
			return nil, false, err
		}
		if n.leaf() {
			i, found := n.search(key)
			if !found {
				return nil, false, nil
			}
			return n.value(i), true, nil
		}
		page = n.child(n.childFor(key))
	}
	return nil, false, nil
}

func load(r Reader, page uint64) (node, error) {
	data, err := r.Read(page)
	if err != nil {
		return nil, err
	}
	n := node(data)
	return n, n.validate()
}

// Set inserts key or replaces its value.
func (t *Tree) Set(key, value []byte) error {
	if err := checkKey(key); err != nil {
		return err
	}
	if len(value) > MaxValueSize {
		return ErrValueTooLarge
	}
	if t.root == 0 {
		refs, err := t.write(TypeLeaf, []entry{{key: key, value: value}})
		if err != nil {
			return err
		}
		t.root = refs[0].child
		return nil
	}
	refs, err := t.set(t.root, 0, key, value)
	if err != nil {
		return err
	}
	return t.setRoot(refs)
}

func checkKey(key []byte) error {
	switch {
	case len(key) == 0:
		return ErrEmptyKey
	case len(key) > MaxKeySize:
		return ErrKeyTooLarge
	}
	return nil
}

// set returns the entries that replace page in its parent.
func (t *Tree) set(page uint64, depth int, key, value []byte) ([]entry, error) {
	if depth > maxDepth {
		return nil, errTooDeep
	}
	n, err := load(t.store, page)
	if err != nil {
		return nil, err
	}
	entries := n.entries(2)
	if n.leaf() {
		i, found := n.search(key)
		e := entry{key: key, value: value}
		if found {
			entries[i] = e
		} else {
			entries = slices.Insert(entries, i, e)
		}
	} else {
		i := n.childFor(key)
		refs, err := t.set(n.child(i), depth+1, key, value)
		if err != nil {
			return nil, err
		}
		entries = slices.Replace(entries, i, i+1, refs...)
	}
	if err := t.store.Free(page); err != nil {
		return nil, err
	}
	return t.write(n.kind(), entries)
}

// write stores entries in as many pages as they need and returns one internal
// entry per page. Each is keyed by the first key of its page.
func (t *Tree) write(kind uint16, entries []entry) ([]entry, error) {
	if len(entries) == 0 {
		return nil, nil
	}
	groups := split(kind, entries)
	refs := make([]entry, len(groups))
	for i, g := range groups {
		page, err := t.store.Alloc(encode(kind, g))
		if err != nil {
			return nil, err
		}
		refs[i] = entry{key: g[0].key, child: page}
	}
	return refs, nil
}

// setRoot installs the pages that replace the old root. It adds levels while
// there is more than one page and removes levels that have a single child.
func (t *Tree) setRoot(refs []entry) error {
	var err error
	for len(refs) > 1 {
		if refs, err = t.write(TypeInternal, refs); err != nil {
			return err
		}
	}
	if len(refs) == 0 {
		t.root = 0
		return nil
	}
	root := refs[0].child
	for {
		n, err := load(t.store, root)
		if err != nil {
			return err
		}
		if n.leaf() || n.count() > 1 {
			t.root = root
			return nil
		}
		if err := t.store.Free(root); err != nil {
			return err
		}
		root = n.child(0)
	}
}
