package pager

import (
	"encoding/binary"
	"fmt"
	"hash/crc32"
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
//	16   entries  204 * (page uint64, version uint64, checksum uint32)
//
// The tail page is updated in place. That is crash-safe because a commit only
// writes entries beyond the tail position recorded in the previous meta, and
// it rewrites earlier bytes with the same contents. A torn write would break a
// checksum over the whole page, so each entry has its own. It also covers the
// sequence number, which exposes entries read from the wrong page. Without it, a
// damaged entry could name a page in use and cause it to be overwritten.
const (
	typeFreeList  = 3
	listHeader    = 16
	listEntrySize = 20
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

func (p listPage) entry(seq uint64) (page, version uint64, err error) {
	at := listHeader + seq%listCapacity*listEntrySize
	if entryChecksum(seq, p[at:at+16]) != binary.LittleEndian.Uint32(p[at+16:]) {
		return 0, 0, fmt.Errorf("%w: checksum mismatch in free list entry %d", ErrCorrupt, seq)
	}
	return binary.LittleEndian.Uint64(p[at:]), binary.LittleEndian.Uint64(p[at+8:]), nil
}

func entryChecksum(seq uint64, body []byte) uint32 {
	prefix := binary.LittleEndian.AppendUint64(nil, seq)
	return crc32.Update(crc32.Checksum(prefix, castagnoli), castagnoli, body)
}

func (p listPage) setEntry(seq, page, version uint64) {
	at := listHeader + seq%listCapacity*listEntrySize
	binary.LittleEndian.PutUint64(p[at:], page)
	binary.LittleEndian.PutUint64(p[at+8:], version)
	binary.LittleEndian.PutUint32(p[at+16:], entryChecksum(seq, p[at:at+16]))
}

func (p listPage) validate(page uint64) error {
	if t := binary.LittleEndian.Uint16(p); t != typeFreeList {
		return fmt.Errorf("%w: page %d has type %d, want a free list page", ErrCorrupt, page, t)
	}
	return nil
}
