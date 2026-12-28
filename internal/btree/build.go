package btree

import "encoding/binary"

// entry is the decoded form of one cell. Leaves use value, internal nodes
// use child. The slices may alias the page they were read from, which is safe
// because pages are never modified once written.
type entry struct {
	key   []byte
	value []byte
	child uint64
}

func (n node) entries(extra int) []entry {
	out := make([]entry, n.count(), n.count()+extra)
	for i := range out {
		out[i].key = n.key(i)
		if n.leaf() {
			out[i].value = n.value(i)
		} else {
			out[i].child = n.child(i)
		}
	}
	return out
}

func entrySize(kind uint16, e entry) int {
	if kind == TypeLeaf {
		return endSize + leafCellHead + len(e.key) + len(e.value)
	}
	return endSize + internalCellHead + len(e.key)
}

// encode writes the entries into a new page. The caller guarantees they fit.
func encode(kind uint16, entries []entry) node {
	n := make(node, PageSize)
	binary.LittleEndian.PutUint16(n[0:], kind)
	binary.LittleEndian.PutUint16(n[2:], uint16(len(entries)))
	base := n.cellBase()
	pos := base
	for i, e := range entries {
		if kind == TypeLeaf {
			binary.LittleEndian.PutUint16(n[pos:], uint16(len(e.key)))
			pos += leafCellHead
			pos += copy(n[pos:], e.key)
			pos += copy(n[pos:], e.value)
		} else {
			binary.LittleEndian.PutUint64(n[pos:], e.child)
			pos += internalCellHead
			pos += copy(n[pos:], e.key)
		}
		binary.LittleEndian.PutUint16(n[headerSize+i*endSize:], uint16(pos-base))
	}
	return n
}
