package table

import (
	"fmt"
	"slices"

	"github.com/luckybaraka/hazinadb/internal/kv"
)

func (t *Table) indexPosition(name string) int {
	return slices.IndexFunc(t.Indexes, func(ix Index) bool { return ix.Name == name })
}

// AddIndex creates an index over the given columns and fills it from the
// existing rows.
func (t *Table) AddIndex(tx *kv.Tx, name string, columns []int) error {
	if t.indexPosition(name) >= 0 {
		return fmt.Errorf("%w: %s", ErrIndexExists, name)
	}
	if err := t.validateKey(columns); err != nil {
		return fmt.Errorf("index %s: %w", name, err)
	}
	id, err := nextID(tx)
	if err != nil {
		return err
	}
	ix := Index{ID: id, Name: name, Columns: columns}
	it := t.Scan(tx, Range{})
	for it.Next() {
		if err := tx.Set(t.indexKey(ix, it.Row()), nil); err != nil {
			return fmt.Errorf("index %s: %w", name, err)
		}
	}
	if err := it.Err(); err != nil {
		return err
	}
	t.Indexes = append(t.Indexes, ix)
	return t.save(tx)
}

// RemoveIndex deletes an index and its entries.
func (t *Table) RemoveIndex(tx *kv.Tx, name string) error {
	i := t.indexPosition(name)
	if i < 0 {
		return fmt.Errorf("%w: %s", ErrNoIndex, name)
	}
	if err := clearSpace(tx, t.Indexes[i].ID); err != nil {
		return err
	}
	t.Indexes = slices.Delete(t.Indexes, i, i+1)
	return t.save(tx)
}
