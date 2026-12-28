package btree

import (
	"bytes"
	"fmt"
)

// Check walks the whole tree and verifies its invariants: every page is valid,
// keys are strictly increasing, each separator equals the first key below it,
// and all leaves are at the same depth. It calls visit once for every page.
func Check(r Reader, root uint64, visit func(page uint64) error) error {
	if root == 0 {
		return nil
	}
	c := checker{reader: r, visit: visit, leafDepth: -1}
	_, err := c.walk(root, 0)
	return err
}

// maxDepth bounds the walk so that a cycle in a damaged file cannot recurse
// forever. A tree this deep would not fit on any disk.
const maxDepth = 64

type checker struct {
	reader    Reader
	visit     func(uint64) error
	leafDepth int
	last      []byte
}

// walk checks the subtree at page and returns its first key.
func (c *checker) walk(page uint64, depth int) ([]byte, error) {
	if depth > maxDepth {
		return nil, fmt.Errorf("%w: tree deeper than %d levels", ErrCorrupt, maxDepth)
	}
	n, err := load(c.reader, page)
	if err != nil {
		return nil, fmt.Errorf("page %d: %w", page, err)
	}
	if err := c.visit(page); err != nil {
		return nil, err
	}
	if n.leaf() {
		if c.leafDepth == -1 {
			c.leafDepth = depth
		}
		if depth != c.leafDepth {
			return nil, fmt.Errorf("%w: leaf %d at depth %d, want %d", ErrCorrupt, page, depth, c.leafDepth)
		}
		for i := range n.count() {
			if c.last != nil && bytes.Compare(c.last, n.key(i)) >= 0 {
				return nil, fmt.Errorf("%w: keys out of order in page %d", ErrCorrupt, page)
			}
			c.last = n.key(i)
		}
		return n.key(0), nil
	}
	for i := range n.count() {
		first, err := c.walk(n.child(i), depth+1)
		if err != nil {
			return nil, err
		}
		if !bytes.Equal(first, n.key(i)) {
			return nil, fmt.Errorf("%w: separator %d of page %d does not match its child", ErrCorrupt, i, page)
		}
	}
	return n.key(0), nil
}
