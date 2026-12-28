// Package pager stores fixed-size pages in a single file and commits groups of
// page changes atomically.
//
// Committed pages are never overwritten while a snapshot can still reach them.
// A commit writes new pages, syncs, then switches to the new version by
// writing one of two meta slots and syncing again.
package pager

import (
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"math"

	"github.com/luckybaraka/hazinadb/internal/btree"
)

// PageSize is the unit of allocation in the file.
const PageSize = btree.PageSize

const (
	magic         = "HAZINADB"
	formatVersion = 1
	metaSlots     = 2 // pages 0 and 1
	metaSize      = 84
)

// ErrCorrupt reports file contents that fail validation.
var ErrCorrupt = errors.New("pager: corrupt file")

var castagnoli = crc32.MakeTable(crc32.Castagnoli)

// meta describes one committed version of the file.
type meta struct {
	version   uint64
	root      uint64
	pageCount uint64
	free      freeList
}

// encode lays the meta out as magic, format version, page size, the fields of
// meta in order, and a CRC-32C of everything before it.
func (m meta) encode() []byte {
	buf := make([]byte, 0, metaSize)
	buf = append(buf, magic...)
	buf = binary.LittleEndian.AppendUint32(buf, formatVersion)
	buf = binary.LittleEndian.AppendUint32(buf, PageSize)
	for _, v := range []uint64{
		m.version, m.root, m.pageCount,
		m.free.headPage, m.free.headSeq, m.free.tailPage, m.free.tailSeq,
	} {
		buf = binary.LittleEndian.AppendUint64(buf, v)
	}
	// Reserved space, so that a field can be added without moving the checksum.
	buf = append(buf, make([]byte, metaSize-4-len(buf))...)
	return binary.LittleEndian.AppendUint32(buf, crc32.Checksum(buf, castagnoli))
}

func decodeMeta(buf []byte) (meta, error) {
	if len(buf) < metaSize || string(buf[:8]) != magic {
		return meta{}, fmt.Errorf("%w: not a HazinaDB meta page", ErrCorrupt)
	}
	body := buf[:metaSize-4]
	if crc32.Checksum(body, castagnoli) != binary.LittleEndian.Uint32(buf[metaSize-4:]) {
		return meta{}, fmt.Errorf("%w: meta checksum mismatch", ErrCorrupt)
	}
	if v := binary.LittleEndian.Uint32(buf[8:]); v != formatVersion {
		return meta{}, fmt.Errorf("pager: unsupported format version %d", v)
	}
	if v := binary.LittleEndian.Uint32(buf[12:]); v != PageSize {
		return meta{}, fmt.Errorf("pager: unsupported page size %d", v)
	}
	field := func(i int) uint64 { return binary.LittleEndian.Uint64(buf[16+8*i:]) }
	m := meta{
		version: field(0), root: field(1), pageCount: field(2),
		free: freeList{headPage: field(3), headSeq: field(4), tailPage: field(5), tailSeq: field(6)},
	}
	return m, m.validate()
}

// validate checks the values that the rest of the package relies on.
func (m meta) validate() error {
	inFile := func(page uint64) bool { return page >= metaSlots && page < m.pageCount }
	switch {
	case m.version == 0 || m.version == math.MaxUint64:
		return fmt.Errorf("%w: invalid version %d", ErrCorrupt, m.version)
	case m.root != 0 && !inFile(m.root):
		return fmt.Errorf("%w: root page %d is out of range", ErrCorrupt, m.root)
	case !inFile(m.free.headPage) || !inFile(m.free.tailPage) || m.free.headSeq > m.free.tailSeq:
		return fmt.Errorf("%w: invalid free list position", ErrCorrupt)
	}
	return nil
}

// latestMeta picks the newest valid slot. One damaged slot is expected after a
// crash during a commit, and the other slot then holds the version before it.
func latestMeta(slots [metaSlots][]byte) (meta, error) {
	var best meta
	var errs []error
	for _, buf := range slots {
		m, err := decodeMeta(buf)
		if err != nil {
			errs = append(errs, err)
		} else if m.version > best.version {
			best = m
		}
	}
	if len(errs) == metaSlots {
		return meta{}, errors.Join(errs...)
	}
	return best, nil
}
