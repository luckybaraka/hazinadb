package btree

// Cursor walks the keys of one version of a tree in either direction. It must
// not be used after the pages of that version have been released.
type Cursor struct {
	reader Reader
	root   uint64
	path   []position // from the root to a leaf, empty when not on a key
}

type position struct {
	node  node
	index int
}

// NewCursor returns a cursor over the tree at root. It starts on no key.
func NewCursor(r Reader, root uint64) *Cursor { return &Cursor{reader: r, root: root} }

// Valid reports whether the cursor is on a key.
func (c *Cursor) Valid() bool { return len(c.path) > 0 }

// Key returns the current key. It aliases the page.
func (c *Cursor) Key() []byte { p := c.path[len(c.path)-1]; return p.node.key(p.index) }

// Value returns the current value. It aliases the page.
func (c *Cursor) Value() []byte { p := c.path[len(c.path)-1]; return p.node.value(p.index) }

// SeekGE moves to the first key that is >= key. A nil key means the first key.
func (c *Cursor) SeekGE(key []byte) error {
	if err := c.descend(func(n node) int { return n.childFor(key) }); err != nil || !c.Valid() {
		return err
	}
	leaf := &c.path[len(c.path)-1]
	leaf.index, _ = leaf.node.search(key)
	if leaf.index == leaf.node.count() {
		leaf.index--
		return c.Next()
	}
	return nil
}

// SeekLE moves to the last key that is <= key. A nil key means the last key.
func (c *Cursor) SeekLE(key []byte) error {
	if key == nil {
		return c.descend(lastIndex)
	}
	if err := c.descend(func(n node) int { return n.childFor(key) }); err != nil || !c.Valid() {
		return err
	}
	leaf := &c.path[len(c.path)-1]
	i, found := leaf.node.search(key)
	if found {
		leaf.index = i
		return nil
	}
	leaf.index = i
	return c.Prev()
}

// Next moves to the following key.
func (c *Cursor) Next() error {
	return c.step(1, func(node) int { return 0 })
}

// Prev moves to the preceding key.
func (c *Cursor) Prev() error {
	return c.step(-1, lastIndex)
}

func lastIndex(n node) int { return n.count() - 1 }

// step moves by delta within the deepest node that has room for it, then
// follows edge down to a leaf.
func (c *Cursor) step(delta int, edge func(node) int) error {
	for c.Valid() {
		p := &c.path[len(c.path)-1]
		if next := p.index + delta; next >= 0 && next < p.node.count() {
			p.index = next
			if p.node.leaf() {
				return nil
			}
			return c.follow(p.node.child(next), edge)
		}
		c.path = c.path[:len(c.path)-1]
	}
	return nil
}

func (c *Cursor) descend(choose func(node) int) error {
	c.path = c.path[:0]
	if c.root == 0 {
		return nil
	}
	return c.follow(c.root, choose)
}

// follow pushes the nodes from page down to a leaf onto the path.
func (c *Cursor) follow(page uint64, choose func(node) int) error {
	for {
		if len(c.path) > maxDepth {
			c.path = c.path[:0]
			return errTooDeep
		}
		n, err := load(c.reader, page)
		if err != nil {
			c.path = c.path[:0]
			return err
		}
		i := choose(n)
		c.path = append(c.path, position{n, i})
		if n.leaf() {
			return nil
		}
		page = n.child(i)
	}
}

// Cursor returns a cursor over the current version of the tree.
func (t *Tree) Cursor() *Cursor { return NewCursor(t.store, t.root) }
