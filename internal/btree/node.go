// Package btree implements a copy-on-write B+tree over fixed-size pages.
//
// The tree never modifies a page that is already part of a committed version.
// An update writes new copies of the pages on the path from the leaf to the
// root and returns a new root, so the previous root remains a valid tree.
package btree

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"sort"
)

// PageSize is the size of every tree node in bytes.
const PageSize = 4096

// Size limits. A leaf holding one maximum-size pair must fit in a page.
const (
	MaxKeySize   = 1000
	MaxValueSize = 3072
)

// Page types stored in the first two bytes of a page.
const (
	TypeInternal = 1
	TypeLeaf     = 2
)

// Node layout, all integers little-endian:
//
//	0   type      uint16
//	2   count     uint16
//	4   checksum  uint32, owned by the page store
//	8   ends      count * uint16, end of each cell relative to the cell area
//	    cells     leaf: keyLen uint16, key, value
//	              internal: child uint64, key
const (
	headerSize       = 8
	endSize          = 2
	leafCellHead     = 2
	internalCellHead = 8
)

// ErrCorrupt reports a page whose contents do not form a valid node.
var ErrCorrupt = errors.New("btree: corrupt node")

func init() {
	if headerSize+endSize+leafCellHead+MaxKeySize+MaxValueSize > PageSize {
		panic("btree: size limits do not fit in a page")
	}
}

// node is a read-only view of an encoded page.
type node []byte

func (n node) kind() uint16  { return binary.LittleEndian.Uint16(n[0:]) }
func (n node) count() int    { return int(binary.LittleEndian.Uint16(n[2:])) }
func (n node) leaf() bool    { return n.kind() == TypeLeaf }
func (n node) cellBase() int { return headerSize + n.count()*endSize }

func (n node) end(i int) int {
	return int(binary.LittleEndian.Uint16(n[headerSize+i*endSize:]))
}

func (n node) cell(i int) []byte {
	start := 0
	if i > 0 {
		start = n.end(i - 1)
	}
	base := n.cellBase()
	return n[base+start : base+n.end(i)]
}

func (n node) key(i int) []byte {
	c := n.cell(i)
	if n.leaf() {
		size := int(binary.LittleEndian.Uint16(c))
		return c[leafCellHead : leafCellHead+size]
	}
	return c[internalCellHead:]
}

func (n node) value(i int) []byte {
	c := n.cell(i)
	return c[leafCellHead+int(binary.LittleEndian.Uint16(c)):]
}

func (n node) child(i int) uint64 { return binary.LittleEndian.Uint64(n.cell(i)) }

// size is the number of bytes of the page in use.
func (n node) size() int { return n.cellBase() + n.end(n.count()-1) }

// search returns the first position whose key is >= key, and whether it is equal.
func (n node) search(key []byte) (int, bool) {
	i := sort.Search(n.count(), func(i int) bool { return bytes.Compare(n.key(i), key) >= 0 })
	return i, i < n.count() && bytes.Equal(n.key(i), key)
}

// childFor returns the position of the child whose range covers key. Keys
// smaller than every separator belong to the first child.
func (n node) childFor(key []byte) int {
	i, found := n.search(key)
	if found || i == 0 {
		return i
	}
	return i - 1
}

// validate checks the bounds that the accessors rely on, so that a damaged
// page is reported as an error instead of causing an out-of-range access.
func (n node) validate() error {
	if len(n) != PageSize {
		return fmt.Errorf("%w: page is %d bytes", ErrCorrupt, len(n))
	}
	if k := n.kind(); k != TypeLeaf && k != TypeInternal {
		return fmt.Errorf("%w: unknown type %d", ErrCorrupt, k)
	}
	count := n.count()
	if count == 0 || n.cellBase() > PageSize {
		return fmt.Errorf("%w: bad cell count %d", ErrCorrupt, count)
	}
	head := internalCellHead
	if n.leaf() {
		head = leafCellHead
	}
	base, start := n.cellBase(), 0
	for i := range count {
		end := n.end(i)
		if end < start+head || base+end > PageSize {
			return fmt.Errorf("%w: cell %d out of bounds", ErrCorrupt, i)
		}
		keySize, valueSize := end-start-head, 0
		if n.leaf() {
			total := keySize
			keySize = int(binary.LittleEndian.Uint16(n[base+start:]))
			valueSize = total - keySize
		}
		// Splitting relies on these limits, so a larger pair must not be
		// accepted even though it could be read.
		if keySize < 1 || keySize > MaxKeySize || valueSize < 0 || valueSize > MaxValueSize {
			return fmt.Errorf("%w: cell %d has invalid sizes", ErrCorrupt, i)
		}
		start = end
	}
	return nil
}
