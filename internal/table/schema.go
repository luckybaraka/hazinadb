// Package table stores typed rows, secondary indexes and the table catalog in
// a key-value transaction.
package table

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/luckybaraka/hazinadb/internal/kv"
	"github.com/luckybaraka/hazinadb/internal/tuple"
)

// Errors returned by table operations.
var (
	ErrTableExists   = errors.New("table already exists")
	ErrNoTable       = errors.New("table does not exist")
	ErrIndexExists   = errors.New("index already exists")
	ErrNoIndex       = errors.New("index does not exist")
	ErrInvalidSchema = errors.New("invalid schema")
	ErrInvalidRow    = errors.New("invalid row")
	ErrDuplicateKey  = errors.New("duplicate primary key")
)

// Every key starts with a 4-byte big-endian keyspace number. Tables and
// indexes get their own numbers, starting at firstID.
const (
	spaceNextID  = 1 // one key holding the next unused number
	spaceCatalog = 2 // table name -> definition as JSON
	firstID      = 100
)

func spaceKey(id uint32, values ...tuple.Value) []byte {
	return tuple.Append(binary.BigEndian.AppendUint32(nil, id), values...)
}

// Row holds one value per column, in column order.
type Row []tuple.Value

// Column describes a table column.
type Column struct {
	Name string     `json:"name"`
	Type tuple.Type `json:"type"`
}

// Index describes a secondary index. Columns are positions in Table.Columns.
type Index struct {
	ID      uint32 `json:"id"`
	Name    string `json:"name"`
	Columns []int  `json:"columns"`
}

// Table is a table definition.
type Table struct {
	ID         uint32   `json:"id"`
	Name       string   `json:"name"`
	Columns    []Column `json:"columns"`
	PrimaryKey []int    `json:"primary_key"`
	Indexes    []Index  `json:"indexes,omitempty"`
}

// ColumnIndex returns the position of the named column, or -1.
func (t *Table) ColumnIndex(name string) int {
	return slices.IndexFunc(t.Columns, func(c Column) bool { return c.Name == name })
}

func (t *Table) validate() error {
	if t.Name == "" || len(t.Columns) == 0 {
		return fmt.Errorf("%w: a table needs a name and at least one column", ErrInvalidSchema)
	}
	for i, c := range t.Columns {
		if t.ColumnIndex(c.Name) != i {
			return fmt.Errorf("%w: column %q is defined twice", ErrInvalidSchema, c.Name)
		}
		if c.Type != tuple.Int && c.Type != tuple.Text && c.Type != tuple.Bool {
			return fmt.Errorf("%w: column %q has an unknown type", ErrInvalidSchema, c.Name)
		}
	}
	if err := t.validateKey(t.PrimaryKey); err != nil {
		return fmt.Errorf("primary key: %w", err)
	}
	return nil
}

func (t *Table) validateKey(columns []int) error {
	if len(columns) == 0 {
		return fmt.Errorf("%w: a key needs at least one column", ErrInvalidSchema)
	}
	for i, c := range columns {
		if c < 0 || c >= len(t.Columns) {
			return fmt.Errorf("%w: a key uses an unknown column", ErrInvalidSchema)
		}
		if slices.Index(columns, c) != i {
			return fmt.Errorf("%w: a key uses column %q twice", ErrInvalidSchema, t.Columns[c].Name)
		}
	}
	return nil
}

// checkRow verifies that a row has a value of the right type for each column.
func (t *Table) checkRow(row Row) error {
	if len(row) != len(t.Columns) {
		return fmt.Errorf("%w: %d values for %d columns", ErrInvalidRow, len(row), len(t.Columns))
	}
	for i, c := range t.Columns {
		if row[i].Type() != c.Type {
			return fmt.Errorf("%w: column %q is %s, got %s", ErrInvalidRow, c.Name, c.Type, row[i].Type())
		}
	}
	return nil
}

// Load reads the definition of the named table.
func Load(tx *kv.Tx, name string) (*Table, error) {
	data, found, err := tx.Get(spaceKey(spaceCatalog, tuple.NewText(name)))
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, fmt.Errorf("%w: %s", ErrNoTable, name)
	}
	return decode(data)
}

func decode(data []byte) (*Table, error) {
	t := &Table{}
	if err := json.Unmarshal(data, t); err != nil {
		return nil, fmt.Errorf("table definition: %w", err)
	}
	return t, nil
}

// List returns every table definition, ordered by name.
func List(tx *kv.Tx) ([]*Table, error) {
	prefix := spaceKey(spaceCatalog)
	it := tx.Scan(prefix, tuple.PrefixEnd(prefix), false)
	var out []*Table
	for it.Next() {
		t, err := decode(it.Value())
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, it.Err()
}

func (t *Table) save(tx *kv.Tx) error {
	data, err := json.Marshal(t)
	if err != nil {
		return err
	}
	if err := tx.Set(spaceKey(spaceCatalog, tuple.NewText(t.Name)), data); err != nil {
		return fmt.Errorf("store definition of table %s: %w", t.Name, err)
	}
	return nil
}

// Create adds a table to the catalog and assigns its ID.
func Create(tx *kv.Tx, t *Table) error {
	if err := t.validate(); err != nil {
		return err
	}
	switch _, err := Load(tx, t.Name); {
	case err == nil:
		return fmt.Errorf("%w: %s", ErrTableExists, t.Name)
	case !errors.Is(err, ErrNoTable):
		return err
	}
	id, err := nextID(tx)
	if err != nil {
		return err
	}
	t.ID = id
	return t.save(tx)
}

// nextID reserves a keyspace number. Numbers are never reused.
func nextID(tx *kv.Tx) (uint32, error) {
	key := spaceKey(spaceNextID)
	data, found, err := tx.Get(key)
	if err != nil {
		return 0, err
	}
	id := uint32(firstID)
	if found {
		if len(data) != 4 {
			return 0, errors.New("catalog: damaged keyspace counter")
		}
		id = binary.BigEndian.Uint32(data)
	}
	return id, tx.Set(key, binary.BigEndian.AppendUint32(nil, id+1))
}

// Drop removes the table with its rows and indexes.
func (t *Table) Drop(tx *kv.Tx) error {
	for _, ix := range t.Indexes {
		if err := clearSpace(tx, ix.ID); err != nil {
			return err
		}
	}
	if err := clearSpace(tx, t.ID); err != nil {
		return err
	}
	return tx.Delete(spaceKey(spaceCatalog, tuple.NewText(t.Name)))
}

func clearSpace(tx *kv.Tx, id uint32) error {
	prefix := spaceKey(id)
	it := tx.Scan(prefix, tuple.PrefixEnd(prefix), false)
	for it.Next() {
		if err := tx.Delete(it.Key()); err != nil {
			return err
		}
	}
	return it.Err()
}
