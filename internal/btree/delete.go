package btree

import "slices"

// mergeThreshold is the page usage at or below which a node is merged into a
// sibling. A low threshold avoids splitting and merging the same pages when a
// workload alternates between inserts and deletes.
const mergeThreshold = PageSize / 4

// Delete removes key and reports whether it was present.
func (t *Tree) Delete(key []byte) (bool, error) {
	if err := checkKey(key); err != nil {
		return false, err
	}
	// Look first: deleting an absent key must not copy any pages.
	if _, found, err := t.Get(key); err != nil || !found {
		return false, err
	}
	refs, err := t.delete(t.root, key)
	if err != nil {
		return false, err
	}
	return true, t.setRoot(refs)
}

// delete removes a key known to exist below page and returns the entries that
// replace page in its parent. The result is empty if the page became empty.
func (t *Tree) delete(page uint64, key []byte) ([]entry, error) {
	n, err := load(t.store, page)
	if err != nil {
		return nil, err
	}
	entries := n.entries(1)
	if n.leaf() {
		i, _ := n.search(key)
		entries = slices.Delete(entries, i, i+1)
	} else {
		i := n.childFor(key)
		refs, err := t.delete(n.child(i), key)
		if err != nil {
			return nil, err
		}
		entries = slices.Replace(entries, i, i+1, refs...)
		if len(refs) == 1 {
			if entries, err = t.mergeChild(entries, i); err != nil {
				return nil, err
			}
		}
	}
	if err := t.store.Free(page); err != nil {
		return nil, err
	}
	return t.write(n.kind(), entries)
}

// mergeChild joins child i with a neighbour if it is small and both fit in one
// page. It returns the updated entries of the parent.
func (t *Tree) mergeChild(entries []entry, i int) ([]entry, error) {
	child, err := load(t.store, entries[i].child)
	if err != nil {
		return nil, err
	}
	if child.size() > mergeThreshold {
		return entries, nil
	}
	for _, left := range []int{i - 1, i} {
		if left < 0 || left+1 >= len(entries) {
			continue
		}
		a, err := load(t.store, entries[left].child)
		if err != nil {
			return nil, err
		}
		b, err := load(t.store, entries[left+1].child)
		if err != nil {
			return nil, err
		}
		if a.size()+b.size()-headerSize > PageSize {
			continue
		}
		merged, err := t.write(a.kind(), append(a.entries(b.count()), b.entries(0)...))
		if err != nil {
			return nil, err
		}
		for _, old := range entries[left : left+2] {
			if err := t.store.Free(old.child); err != nil {
				return nil, err
			}
		}
		return slices.Replace(entries, left, left+2, merged...), nil
	}
	return entries, nil
}
