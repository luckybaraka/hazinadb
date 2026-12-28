package pager

import (
	"encoding/binary"
	"fmt"
	"maps"
	"slices"
)

// Writer collects page changes on top of the current version. Only one Writer
// is open at a time. It implements btree.Store.
type Writer struct {
	pager *Pager
	base  *Snapshot
	next  meta // the version being built

	dirty    map[uint64]dirtyPage // pages to write, by page number
	recycled []uint64             // allocated and freed again by this writer
	freed    []uint64             // released pages of the base version
	reusable uint64               // newest release version that is safe to reuse
	done     bool
}

// dirtyPage is the new content of a page. Tree pages get a checksum when
// they are written, list pages do not.
type dirtyPage struct {
	data []byte
	list bool
}

// Begin opens a Writer, waiting for the previous one to finish.
func (p *Pager) Begin() (*Writer, error) {
	p.writer.Lock()
	base, err := p.Snapshot()
	if err != nil {
		p.writer.Unlock()
		return nil, err
	}
	p.mu.Lock()
	failed, reusable := p.failed, p.oldestReader()
	p.mu.Unlock()
	if failed {
		base.Release()
		p.writer.Unlock()
		return nil, ErrFailed
	}
	return &Writer{
		pager: p, base: base, next: base.state.meta,
		dirty: map[uint64]dirtyPage{}, reusable: reusable,
	}, nil
}

// Root returns the tree root of the version the writer started from.
func (w *Writer) Root() uint64 { return w.base.Root() }

// Read implements btree.Reader. It sees pages allocated by this writer.
func (w *Writer) Read(page uint64) ([]byte, error) {
	if d, ok := w.dirty[page]; ok {
		return d.data, nil
	}
	return w.base.Read(page)
}

// Alloc implements btree.Store.
func (w *Writer) Alloc(data []byte) (uint64, error) {
	page, err := w.take()
	if err != nil {
		return 0, err
	}
	w.dirty[page] = dirtyPage{data: data}
	return page, nil
}

// Free implements btree.Store.
func (w *Writer) Free(page uint64) error {
	if _, ok := w.dirty[page]; ok {
		delete(w.dirty, page)
		w.recycled = append(w.recycled, page)
	} else {
		w.freed = append(w.freed, page)
	}
	return nil
}

// take returns an unused page number. It prefers pages this writer already
// gave back, then the free list, then growing the file.
func (w *Writer) take() (uint64, error) {
	if n := len(w.recycled); n > 0 {
		page := w.recycled[n-1]
		w.recycled = w.recycled[:n-1]
		return page, nil
	}
	page, ok, err := w.popFree()
	if err != nil {
		return 0, err
	}
	if !ok {
		page = w.next.pageCount
		w.next.pageCount++
	}
	return page, nil
}

func (w *Writer) loadList(page uint64) (listPage, error) {
	if d, ok := w.dirty[page]; ok {
		return d.data, nil
	}
	data, err := w.base.state.raw(page)
	if err != nil {
		return nil, err
	}
	return data, listPage(data).validate(page)
}

// popFree takes the page at the head of the free list if no snapshot needs it.
func (w *Writer) popFree() (uint64, bool, error) {
	free := &w.next.free
	if free.headSeq == free.tailSeq {
		return 0, false, nil
	}
	head, err := w.loadList(free.headPage)
	if err != nil {
		return 0, false, err
	}
	page, version, err := head.entry(free.headSeq)
	if err != nil {
		return 0, false, err
	}
	if version > w.reusable {
		return 0, false, nil
	}
	if page < metaSlots || page >= w.next.pageCount {
		return 0, false, fmt.Errorf("%w: free list contains page %d", ErrCorrupt, page)
	}
	free.headSeq++
	if free.headSeq%listCapacity == 0 {
		// The list page itself is used up. The previous version still refers
		// to it, so it goes through the free list like any other page.
		if head.next() == 0 {
			return 0, false, fmt.Errorf("%w: free list ends early at page %d", ErrCorrupt, free.headPage)
		}
		w.freed = append(w.freed, free.headPage)
		free.headPage = head.next()
	}
	return page, true, nil
}

// pushFree appends a page to the tail of the free list.
func (w *Writer) pushFree(page uint64) error {
	free := &w.next.free
	tail, err := w.loadList(free.tailPage)
	if err != nil {
		return err
	}
	if _, ok := w.dirty[free.tailPage]; !ok {
		tail = slices.Clone(tail)
		w.dirty[free.tailPage] = dirtyPage{data: tail, list: true}
	}
	tail.setEntry(free.tailSeq, page, w.next.version)
	free.tailSeq++
	if free.tailSeq%listCapacity == 0 {
		// Link a new page right away so that the tail always has a free slot.
		added, err := w.take()
		if err != nil {
			return err
		}
		w.dirty[added] = dirtyPage{data: newListPage(), list: true}
		tail.setNext(added)
		free.tailPage = added
	}
	return nil
}

// Commit makes the changes durable with root as the new tree root. The writer
// is finished afterwards, whether or not Commit succeeds. It returns the new
// version number.
func (w *Writer) Commit(root uint64) (uint64, error) {
	if w.done {
		return 0, fmt.Errorf("pager: writer is already finished")
	}
	defer w.Rollback()
	if root == w.next.root && len(w.dirty) == 0 && len(w.freed) == 0 {
		return w.next.version, nil
	}
	w.next.version++
	w.next.root = root
	for len(w.freed)+len(w.recycled) > 0 {
		from := &w.freed
		if len(w.freed) == 0 {
			from = &w.recycled
		}
		page := (*from)[len(*from)-1]
		*from = (*from)[:len(*from)-1]
		if err := w.pushFree(page); err != nil {
			return 0, err
		}
	}
	chunks, err := mapChunks(w.pager.file, w.base.state.chunks, w.next.pageCount)
	if err != nil {
		return 0, err
	}
	err = w.persist()

	p := w.pager
	p.mu.Lock()
	defer p.mu.Unlock()
	// Keep new mappings even on failure so that Close can release them.
	p.current.chunks = chunks
	if err != nil {
		p.failed = true
		return 0, fmt.Errorf("pager: commit: %w", err)
	}
	p.current.meta = w.next
	return w.next.version, nil
}

// persist writes the pages, then the meta slot. The sync between them ensures
// that a meta on disk never refers to pages that are not.
func (w *Writer) persist() error {
	out := w.pager.out
	if w.next.pageCount > w.base.state.meta.pageCount {
		// Recycled pages are never written, so the file must be extended
		// explicitly to cover the new page count.
		if err := out.Truncate(int64(w.next.pageCount * PageSize)); err != nil {
			return err
		}
	}
	for _, page := range slices.Sorted(maps.Keys(w.dirty)) {
		d := w.dirty[page]
		if !d.list {
			binary.LittleEndian.PutUint32(d.data[4:], pageChecksum(d.data))
		}
		if _, err := out.WriteAt(d.data, int64(page*PageSize)); err != nil {
			return err
		}
	}
	if err := w.sync(); err != nil {
		return err
	}
	slot := int64(w.next.version % metaSlots * PageSize)
	if _, err := out.WriteAt(w.next.encode(), slot); err != nil {
		return err
	}
	return w.sync()
}

func (w *Writer) sync() error {
	if w.pager.opts.NoSync {
		return nil
	}
	return w.pager.out.Sync()
}

// Rollback discards the changes. It has no effect after Commit.
func (w *Writer) Rollback() {
	if w.done {
		return
	}
	w.done = true
	w.base.Release()
	w.pager.writer.Unlock()
}
