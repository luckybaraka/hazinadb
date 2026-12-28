package btree

import "fmt"

// Memory is a Store that keeps pages on the heap. It backs the write buffer of
// a transaction and the tests of this package.
type Memory struct {
	pages map[uint64][]byte
	next  uint64
}

// NewMemory returns an empty Memory store.
func NewMemory() *Memory { return &Memory{pages: map[uint64][]byte{}, next: 1} }

// Read implements Reader.
func (m *Memory) Read(page uint64) ([]byte, error) {
	data, ok := m.pages[page]
	if !ok {
		return nil, fmt.Errorf("btree: page %d does not exist", page)
	}
	return data, nil
}

// Alloc implements Store.
func (m *Memory) Alloc(data []byte) (uint64, error) {
	page := m.next
	m.next++
	m.pages[page] = data
	return page, nil
}

// Free implements Store.
func (m *Memory) Free(page uint64) error {
	if _, ok := m.pages[page]; !ok {
		return fmt.Errorf("btree: double free of page %d", page)
	}
	delete(m.pages, page)
	return nil
}
