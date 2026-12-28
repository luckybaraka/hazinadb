package table

import (
	"bytes"
	"fmt"

	"github.com/luckybaraka/hazinadb/internal/kv"
)

// Verify decodes every row of the table and checks that each index has exactly
// one entry per row, with the values of that row.
func (t *Table) Verify(tx *kv.Tx) error {
	rows, err := t.countRows(tx, nil)
	if err != nil {
		return err
	}
	for i := range t.Indexes {
		ix := &t.Indexes[i]
		entries, err := t.countRows(tx, ix)
		if err != nil {
			return err
		}
		if entries != rows {
			return fmt.Errorf("index %s of table %s has %d entries for %d rows", ix.Name, t.Name, entries, rows)
		}
	}
	return nil
}

// countRows counts the rows found through an index, or through the primary key
// if ix is nil.
func (t *Table) countRows(tx *kv.Tx, ix *Index) (int, error) {
	n := 0
	it := t.Scan(tx, Range{Index: ix})
	for it.Next() {
		if ix != nil && !bytes.Equal(t.indexKey(*ix, it.Row()), it.inner.Key()) {
			return 0, fmt.Errorf("index %s of table %s does not match its rows", ix.Name, t.Name)
		}
		n++
	}
	if err := it.Err(); err != nil {
		return 0, fmt.Errorf("table %s: %w", t.Name, err)
	}
	return n, nil
}
