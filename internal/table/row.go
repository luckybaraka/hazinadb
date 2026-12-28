package table

import (
	"fmt"
	"slices"

	"github.com/luckybaraka/hazinadb/internal/kv"
	"github.com/luckybaraka/hazinadb/internal/tuple"
)

func pick(row Row, columns []int) []tuple.Value {
	out := make([]tuple.Value, len(columns))
	for i, c := range columns {
		out[i] = row[c]
	}
	return out
}

// rowKey is the table ID followed by the primary key values.
func (t *Table) rowKey(row Row) []byte { return spaceKey(t.ID, pick(row, t.PrimaryKey)...) }

// indexKey is the index ID, the indexed values, then the primary key values.
// The primary key makes the key unique and leads back to the row.
func (t *Table) indexKey(ix Index, row Row) []byte {
	return tuple.Append(spaceKey(ix.ID, pick(row, ix.Columns)...), pick(row, t.PrimaryKey)...)
}

// encodeRest encodes the columns that are not part of the primary key.
func (t *Table) encodeRest(row Row) []byte {
	var out []byte
	for i, v := range row {
		if !slices.Contains(t.PrimaryKey, i) {
			out = tuple.Append(out, v)
		}
	}
	return out
}

// decodeRow rebuilds a row from its primary key values and stored value.
func (t *Table) decodeRow(primary []tuple.Value, data []byte) (Row, error) {
	rest, err := tuple.Decode(data)
	if err != nil {
		return nil, fmt.Errorf("table %s: %w", t.Name, err)
	}
	if len(primary) != len(t.PrimaryKey) || len(primary)+len(rest) != len(t.Columns) {
		return nil, fmt.Errorf("table %s: %w", t.Name, tuple.ErrInvalid)
	}
	row := make(Row, len(t.Columns))
	for i := range row {
		if k := slices.Index(t.PrimaryKey, i); k >= 0 {
			row[i] = primary[k]
		} else {
			row[i], rest = rest[0], rest[1:]
		}
	}
	return row, t.checkRow(row)
}

// get returns the row with the given primary key values.
func (t *Table) get(tx *kv.Tx, primary []tuple.Value) (Row, bool, error) {
	data, found, err := tx.Get(spaceKey(t.ID, primary...))
	if err != nil || !found {
		return nil, false, err
	}
	row, err := t.decodeRow(primary, data)
	return row, err == nil, err
}

// Insert adds a row. It fails with ErrDuplicateKey if the primary key exists.
func (t *Table) Insert(tx *kv.Tx, row Row) error {
	if err := t.checkRow(row); err != nil {
		return err
	}
	key := t.rowKey(row)
	_, found, err := tx.Get(key)
	if err != nil {
		return err
	}
	if found {
		return fmt.Errorf("%w in table %s: %v", ErrDuplicateKey, t.Name, pick(row, t.PrimaryKey))
	}
	if err := tx.Set(key, t.encodeRest(row)); err != nil {
		return fmt.Errorf("table %s: %w", t.Name, err)
	}
	for _, ix := range t.Indexes {
		if err := tx.Set(t.indexKey(ix, row), nil); err != nil {
			return fmt.Errorf("index %s: %w", ix.Name, err)
		}
	}
	return nil
}

// Delete removes a row that was read in the same transaction.
func (t *Table) Delete(tx *kv.Tx, row Row) error {
	for _, ix := range t.Indexes {
		if err := tx.Delete(t.indexKey(ix, row)); err != nil {
			return err
		}
	}
	return tx.Delete(t.rowKey(row))
}
