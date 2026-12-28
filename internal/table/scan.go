package table

import (
	"fmt"

	"github.com/luckybaraka/hazinadb/internal/kv"
	"github.com/luckybaraka/hazinadb/internal/tuple"
)

// Bound limits one side of a range.
type Bound struct {
	Value     tuple.Value
	Inclusive bool
}

// Range selects rows by a prefix of the columns of a key: the first columns
// equal Equal, and the next column lies between Low and High. An empty Range
// selects every row.
type Range struct {
	Index     *Index // nil scans the primary key
	Equal     []tuple.Value
	Low, High *Bound
	Reverse   bool
}

// keys returns the first key of the range and the first key after it.
func (r Range) keys(id uint32) (start, end []byte) {
	prefix := spaceKey(id, r.Equal...)
	start, end = prefix, tuple.PrefixEnd(prefix)
	if r.Low != nil {
		start = tuple.Append(prefix[:len(prefix):len(prefix)], r.Low.Value)
		if !r.Low.Inclusive {
			start = tuple.PrefixEnd(start)
		}
	}
	if r.High != nil {
		end = tuple.Append(prefix[:len(prefix):len(prefix)], r.High.Value)
		if r.High.Inclusive {
			end = tuple.PrefixEnd(end)
		}
	}
	return start, end
}

// Iterator returns rows in the order of the scanned key.
type Iterator struct {
	table *Table
	tx    *kv.Tx
	index *Index
	inner *kv.Iterator
	row   Row
	err   error
}

// Scan returns an iterator over the rows in r.
func (t *Table) Scan(tx *kv.Tx, r Range) *Iterator {
	id := t.ID
	if r.Index != nil {
		id = r.Index.ID
	}
	start, end := r.keys(id)
	return &Iterator{table: t, tx: tx, index: r.Index, inner: tx.Scan(start, end, r.Reverse)}
}

// Next moves to the next row and reports whether there is one.
func (it *Iterator) Next() bool {
	if it.err != nil || !it.inner.Next() {
		return false
	}
	it.row, it.err = it.load()
	return it.err == nil
}

func (it *Iterator) load() (Row, error) {
	values, err := tuple.Decode(it.inner.Key()[4:])
	if err != nil {
		return nil, err
	}
	if it.index == nil {
		return it.table.decodeRow(values, it.inner.Value())
	}
	if len(values) != len(it.index.Columns)+len(it.table.PrimaryKey) {
		return nil, tuple.ErrInvalid
	}
	row, found, err := it.table.get(it.tx, values[len(it.index.Columns):])
	if err == nil && !found {
		err = fmt.Errorf("index %s refers to a row that does not exist", it.index.Name)
	}
	return row, err
}

// Row returns the current row.
func (it *Iterator) Row() Row { return it.row }

// Err returns the error that ended the iteration, if any.
func (it *Iterator) Err() error {
	if it.err != nil {
		return it.err
	}
	return it.inner.Err()
}
