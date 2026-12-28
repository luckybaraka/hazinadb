package pager

import (
	"fmt"

	"github.com/luckybaraka/hazinadb/internal/btree"
)

// Usage counts the pages of a version by purpose.
type Usage struct {
	Total, Meta, Tree, FreeList, Free uint64
}

// Check verifies the whole version: page checksums, tree invariants, the free
// list chain, and that every page has exactly one owner.
func (s *Snapshot) Check() (Usage, error) {
	m := s.state.meta
	use := Usage{Total: m.pageCount, Meta: metaSlots}
	seen := make([]bool, m.pageCount)
	claim := func(page uint64, count *uint64) error {
		if page < metaSlots || page >= m.pageCount {
			return fmt.Errorf("%w: page %d is out of range", ErrCorrupt, page)
		}
		if seen[page] {
			return fmt.Errorf("%w: page %d has two owners", ErrCorrupt, page)
		}
		seen[page] = true
		*count++
		return nil
	}

	err := btree.Check(s, m.root, func(page uint64) error { return claim(page, &use.Tree) })
	if err != nil {
		return use, err
	}
	page := m.free.headPage
	for seq := m.free.headSeq; ; {
		if err := claim(page, &use.FreeList); err != nil {
			return use, err
		}
		data, err := s.state.raw(page)
		if err != nil {
			return use, err
		}
		list := listPage(data)
		if err := list.validate(page); err != nil {
			return use, err
		}
		pageEnd := (seq/listCapacity + 1) * listCapacity
		for ; seq < min(pageEnd, m.free.tailSeq); seq++ {
			freed, _, err := list.entry(seq)
			if err != nil {
				return use, err
			}
			if err := claim(freed, &use.Free); err != nil {
				return use, err
			}
		}
		if page == m.free.tailPage {
			if seq != m.free.tailSeq {
				return use, fmt.Errorf("%w: free list tail is at %d, want %d", ErrCorrupt, seq, m.free.tailSeq)
			}
			break
		}
		page = list.next()
	}
	if owned := use.Meta + use.Tree + use.FreeList + use.Free; owned != use.Total {
		return use, fmt.Errorf("%w: %d pages have no owner", ErrCorrupt, use.Total-owned)
	}
	return use, nil
}
