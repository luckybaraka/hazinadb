package table

import (
	"fmt"

	"github.com/luckybaraka/hazinadb/internal/tuple"
)

// A definition is stored as one tuple, because it is decoded by every
// statement and a tuple is much cheaper to decode than JSON:
//
//	id, name
//	column count, then name and type of each column
//	primary key column count, then each position
//	index count, then id, name, column count and positions of each index

func (t *Table) encode() []byte {
	var out []tuple.Value
	number := func(n int) { out = append(out, tuple.NewInt(int64(n))) }
	text := func(s string) { out = append(out, tuple.NewText(s)) }
	numbers := func(list []int) {
		number(len(list))
		for _, n := range list {
			number(n)
		}
	}
	number(int(t.ID))
	text(t.Name)
	number(len(t.Columns))
	for _, c := range t.Columns {
		text(c.Name)
		number(int(c.Type))
	}
	numbers(t.PrimaryKey)
	number(len(t.Indexes))
	for _, ix := range t.Indexes {
		number(int(ix.ID))
		text(ix.Name)
		numbers(ix.Columns)
	}
	return tuple.Append(nil, out...)
}

// definitionReader takes values off the front of a tuple. After a failure it
// returns zero values and keeps failed set.
type definitionReader struct {
	values []tuple.Value
	failed bool
}

func (r *definitionReader) take(want tuple.Type) tuple.Value {
	if r.failed || len(r.values) == 0 || r.values[0].Type() != want {
		r.failed = true
		return tuple.Value{}
	}
	v := r.values[0]
	r.values = r.values[1:]
	return v
}

func (r *definitionReader) number() int  { return int(r.take(tuple.Int).Int()) }
func (r *definitionReader) text() string { return r.take(tuple.Text).Text() }

// count reads a list length. Each item needs at least one value, which bounds
// the length that a damaged definition can claim.
func (r *definitionReader) count() int {
	n := r.number()
	if n < 0 || n > len(r.values) {
		r.failed = true
		return 0
	}
	return n
}

func (r *definitionReader) numbers() []int {
	out := make([]int, r.count())
	for i := range out {
		out[i] = r.number()
	}
	return out
}

func decode(data []byte) (*Table, error) {
	values, err := tuple.Decode(data)
	if err != nil {
		return nil, fmt.Errorf("table definition: %w", err)
	}
	r := &definitionReader{values: values}
	t := &Table{ID: uint32(r.number()), Name: r.text()}
	t.Columns = make([]Column, r.count())
	for i := range t.Columns {
		t.Columns[i] = Column{Name: r.text(), Type: tuple.Type(r.number())}
	}
	t.PrimaryKey = r.numbers()
	for range r.count() {
		t.Indexes = append(t.Indexes, Index{ID: uint32(r.number()), Name: r.text(), Columns: r.numbers()})
	}
	if r.failed || len(r.values) > 0 {
		return nil, fmt.Errorf("table definition: %w", tuple.ErrInvalid)
	}
	if err := t.validate(); err != nil {
		return nil, fmt.Errorf("table definition: %w", err)
	}
	for _, ix := range t.Indexes {
		if err := t.validateKey(ix.Columns); err != nil {
			return nil, fmt.Errorf("table definition: index %s: %w", ix.Name, err)
		}
	}
	return t, nil
}
