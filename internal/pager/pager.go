package pager

import (
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"os"
	"sync"
)

// Errors returned by a Pager.
var (
	ErrClosed = errors.New("pager: database is closed")
	ErrBusy   = errors.New("pager: transactions are still open")
	// ErrFailed is returned for every commit after one that failed during I/O.
	// The kernel may have dropped the unsynced data, so the state on disk is
	// only known again after reopening the file.
	ErrFailed = errors.New("pager: an earlier write failed, reopen the database")
)

// Options configures Open.
type Options struct {
	// NoSync skips fsync. A crash can then lose or corrupt data, so it is only
	// for tests and for bulk loads that can be repeated.
	NoSync bool
}

// Pager owns the database file. It is safe for concurrent use.
type Pager struct {
	file *os.File
	out  writeFile
	opts Options

	writer sync.Mutex // held by the open Writer

	mu      sync.Mutex // guards the fields below
	current state
	readers map[uint64]int // open snapshots per version
	failed  bool
	closed  bool
}

// state is everything needed to read one version.
type state struct {
	meta   meta
	chunks [][]byte
}

// Open opens the database file at path, creating it if it does not exist.
func Open(path string, opts Options) (*Pager, error) {
	f, err := openFile(path)
	if err != nil {
		return nil, err
	}
	st, err := loadState(f)
	if err != nil {
		return nil, errors.Join(fmt.Errorf("open %s: %w", path, err), f.Close())
	}
	return &Pager{file: f, out: f, opts: opts, current: st, readers: map[uint64]int{}}, nil
}

func loadState(f *os.File) (state, error) {
	info, err := f.Stat()
	if err != nil {
		return state{}, err
	}
	if info.Size() < metaSlots*PageSize {
		return state{}, fmt.Errorf("%w: file is only %d bytes", ErrCorrupt, info.Size())
	}
	var slots [metaSlots][]byte
	for i := range slots {
		slots[i] = make([]byte, metaSize)
		if _, err := f.ReadAt(slots[i], int64(i)*PageSize); err != nil {
			return state{}, err
		}
	}
	m, err := latestMeta(slots)
	if err != nil {
		return state{}, err
	}
	if have := uint64(info.Size()) / PageSize; m.pageCount > have {
		return state{}, fmt.Errorf("%w: file has %d pages, meta expects %d", ErrCorrupt, have, m.pageCount)
	}
	chunks, err := mapChunks(f, nil, m.pageCount)
	return state{m, chunks}, err
}

// Close releases the file. It fails with ErrBusy while snapshots are open,
// because their pages would disappear.
func (p *Pager) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return ErrClosed
	}
	if len(p.readers) > 0 {
		return ErrBusy
	}
	p.closed = true
	return errors.Join(unmapChunks(p.current.chunks), p.file.Close())
}

// Snapshot pins the current version for reading until Release is called.
func (p *Pager) Snapshot() (*Snapshot, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil, ErrClosed
	}
	p.readers[p.current.meta.version]++
	return &Snapshot{pager: p, state: p.current}, nil
}

// OldestReader returns the oldest version that an open snapshot or writer uses,
// or the current version if there are none.
func (p *Pager) OldestReader() uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.oldestReader()
}

// oldestReader returns the oldest version that is still being read, or the
// current version if there are no readers. The caller holds p.mu.
func (p *Pager) oldestReader() uint64 {
	oldest := p.current.meta.version
	for v := range p.readers {
		oldest = min(oldest, v)
	}
	return oldest
}

// Snapshot is a read-only view of one committed version.
type Snapshot struct {
	pager    *Pager
	state    state
	released bool
}

// Version returns the commit number of the snapshot.
func (s *Snapshot) Version() uint64 { return s.state.meta.version }

// Root returns the tree root of the snapshot.
func (s *Snapshot) Root() uint64 { return s.state.meta.root }

// Read returns a page after verifying its checksum. The result is only valid
// until Release.
func (s *Snapshot) Read(page uint64) ([]byte, error) {
	data, err := s.state.raw(page)
	if err != nil {
		return nil, err
	}
	if pageChecksum(data) != binary.LittleEndian.Uint32(data[4:]) {
		return nil, fmt.Errorf("%w: checksum mismatch in page %d", ErrCorrupt, page)
	}
	return data, nil
}

// Release unpins the version. Calling it again has no effect.
func (s *Snapshot) Release() {
	s.pager.mu.Lock()
	defer s.pager.mu.Unlock()
	if s.released {
		return
	}
	s.released = true
	v := s.state.meta.version
	if s.pager.readers[v]--; s.pager.readers[v] == 0 {
		delete(s.pager.readers, v)
	}
}

// raw returns the bytes of a page without verifying them.
func (s state) raw(page uint64) ([]byte, error) {
	if page < metaSlots || page >= s.meta.pageCount {
		return nil, fmt.Errorf("%w: page %d is out of range", ErrCorrupt, page)
	}
	chunk, at := s.chunks[page/pagesPerChunk], page%pagesPerChunk*PageSize
	return chunk[at : at+PageSize : at+PageSize], nil
}

// pageChecksum covers the whole page except the checksum field at bytes 4 to 8.
func pageChecksum(data []byte) uint32 {
	return crc32.Update(crc32.Checksum(data[:4], castagnoli), castagnoli, data[8:])
}
