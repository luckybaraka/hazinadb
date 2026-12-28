package pager

import (
	"encoding/binary"
	"fmt"
)

// The free list is a queue of released pages stored in a chain of pages.
// Entries are appended at the tail and reused from the head. Each entry holds
// the version whose commit released the page, so a page is reused only when no
// open snapshot is older than that version.
//
// List page layout, little-endian:
//
//	0    type     uint16, always typeFreeList
//	8    next     uint64, 0 in the last page
//	16   entries  255 * (page uint64, version uint64)
//
// The tail page is updated in place. That is crash-safe because a commit only
// writes entries beyond the tail position recorded in the previous meta, and
// it rewrites earlier bytes with the same contents. For the same reason list
// pages carry no checksum: a torn write would invalidate it.
const (
	typeFreeList  = 3
	listHeader    = 16
	listEntrySize = 16
	listCapacity  = (PageSize - listHeader) / listEntrySize
)

// freeList is the position of the queue. Sequence numbers only grow, and
// seq % listCapacity is the slot inside a list page. The queue always owns at
// least one page, and that page always has a free slot at the tail.
type freeList struct {
	headPage, headSeq uint64
	tailPage, tailSeq uint64
}

type listPage []byte

func newListPage() listPage {
	p := make(listPage, PageSize)
	binary.LittleEndian.PutUint16(p, typeFreeList)
	return p
}

func (p listPage) next() uint64        { return binary.LittleEndian.Uint64(p[8:]) }
func (p listPage) setNext(page uint64) { binary.LittleEndian.PutUint64(p[8:], page) }

func (p listPage) entry(seq uint64) (page, version uint64) {
	at := listHeader + seq%listCapacity*listEntrySize
	return binary.LittleEndian.Uint64(p[at:]), binary.LittleEndian.Uint64(p[at+8:])
}

func (p listPage) setEntry(seq, page, version uint64) {
	at := listHeader + seq%listCapacity*listEntrySize
	binary.LittleEndian.PutUint64(p[at:], page)
	binary.LittleEndian.PutUint64(p[at+8:], version)
}

func (p listPage) validate(page uint64) error {
	if t := binary.LittleEndian.Uint16(p); t != typeFreeList {
		return fmt.Errorf("%w: page %d has type %d, want a free list page", ErrCorrupt, page, t)
	}
	return nil
}
