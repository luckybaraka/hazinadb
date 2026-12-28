package table

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/luckybaraka/hazinadb/internal/kv"
	"github.com/luckybaraka/hazinadb/internal/tuple"
)

func beginTest(t *testing.T) *kv.Tx {
	t.Helper()
	db, err := kv.Open(filepath.Join(t.TempDir(), "test.db"), kv.Options{NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin(true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		tx.Rollback()
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	return tx
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// people has a primary key that is not the first column, to catch code that
// confuses key order with column order.
func people(t *testing.T, tx *kv.Tx) *Table {
	t.Helper()
	tab := &Table{
		Name:       "people",
		Columns:    []Column{{"name", tuple.Text}, {"id", tuple.Int}, {"age", tuple.Int}},
		PrimaryKey: []int{1},
	}
	must(t, Create(tx, tab))
	for i := range 20 {
		must(t, tab.Insert(tx, person(i)))
	}
	return tab
}

func person(i int) Row {
	return Row{tuple.NewText(fmt.Sprintf("p%02d", i)), tuple.NewInt(int64(i)), tuple.NewInt(int64(i % 5))}
}

func scanIDs(t *testing.T, tx *kv.Tx, tab *Table, r Range) []int {
	t.Helper()
	var ids []int
	it := tab.Scan(tx, r)
	for it.Next() {
		id := int(it.Row()[1].Int())
		if !slices.Equal(it.Row(), person(id)) {
			t.Fatalf("row %d reads as %v", id, it.Row())
		}
		ids = append(ids, id)
	}
	must(t, it.Err())
	return ids
}

func bound(v int64, inclusive bool) *Bound { return &Bound{tuple.NewInt(v), inclusive} }

func TestPrimaryKeyRanges(t *testing.T) {
	tx := beginTest(t)
	tab := people(t, tx)
	for _, tc := range []struct {
		r    Range
		want []int
	}{
		{Range{Equal: []tuple.Value{tuple.NewInt(7)}}, []int{7}},
		{Range{Equal: []tuple.Value{tuple.NewInt(70)}}, nil},
		{Range{Low: bound(17, true)}, []int{17, 18, 19}},
		{Range{Low: bound(17, false)}, []int{18, 19}},
		{Range{High: bound(2, true)}, []int{0, 1, 2}},
		{Range{High: bound(2, false), Reverse: true}, []int{1, 0}},
		{Range{Low: bound(5, false), High: bound(8, true)}, []int{6, 7, 8}},
		{Range{Low: bound(8, true), High: bound(5, true)}, nil},
	} {
		if got := scanIDs(t, tx, tab, tc.r); !slices.Equal(got, tc.want) {
			t.Errorf("Scan(%+v) = %v, want %v", tc.r, got, tc.want)
		}
	}
}

func TestIndexFollowsRows(t *testing.T) {
	tx := beginTest(t)
	tab := people(t, tx)
	must(t, tab.AddIndex(tx, "by_age", []int{2}))
	byAge := func(age int64) []int {
		return scanIDs(t, tx, tab, Range{Index: &tab.Indexes[0], Equal: []tuple.Value{tuple.NewInt(age)}})
	}
	if got := byAge(3); !slices.Equal(got, []int{3, 8, 13, 18}) {
		t.Fatalf("backfilled index returns %v", got)
	}
	must(t, tab.Delete(tx, person(8)))
	must(t, tab.Insert(tx, person(23)))
	if got := byAge(3); !slices.Equal(got, []int{3, 13, 18, 23}) {
		t.Fatalf("index returns %v after changes", got)
	}
	got := scanIDs(t, tx, tab, Range{Index: &tab.Indexes[0], Low: bound(4, true), Reverse: true})
	if !slices.Equal(got, []int{19, 14, 9, 4}) {
		t.Fatalf("reverse index range returns %v", got)
	}
}

func TestInsertRejectsBadRows(t *testing.T) {
	tx := beginTest(t)
	tab := people(t, tx)
	if err := tab.Insert(tx, person(3)); !errors.Is(err, ErrDuplicateKey) {
		t.Errorf("duplicate: %v", err)
	}
	if err := tab.Insert(tx, person(30)[:2]); !errors.Is(err, ErrInvalidRow) {
		t.Errorf("short row: %v", err)
	}
	wrong := Row{tuple.NewInt(1), tuple.NewInt(30), tuple.NewInt(1)}
	if err := tab.Insert(tx, wrong); !errors.Is(err, ErrInvalidRow) {
		t.Errorf("wrong type: %v", err)
	}
	long := Row{tuple.NewText(strings.Repeat("x", kv.MaxValueSize)), tuple.NewInt(30), tuple.NewInt(1)}
	if err := tab.Insert(tx, long); !errors.Is(err, kv.ErrValueTooLarge) {
		t.Errorf("long row: %v", err)
	}
}

func TestCatalog(t *testing.T) {
	tx := beginTest(t)
	tab := people(t, tx)
	must(t, tab.AddIndex(tx, "by_age", []int{2, 0}))
	loaded, err := Load(tx, "people")
	must(t, err)
	if fmt.Sprint(loaded) != fmt.Sprint(tab) {
		t.Fatalf("loaded %+v, want %+v", loaded, tab)
	}
	if err := Create(tx, &Table{Name: "people", Columns: tab.Columns, PrimaryKey: []int{0}}); !errors.Is(err, ErrTableExists) {
		t.Errorf("second create: %v", err)
	}
	if err := tab.AddIndex(tx, "by_age", []int{0}); !errors.Is(err, ErrIndexExists) {
		t.Errorf("second index: %v", err)
	}
	must(t, tab.RemoveIndex(tx, "by_age"))
	if err := tab.RemoveIndex(tx, "by_age"); !errors.Is(err, ErrNoIndex) {
		t.Errorf("second removal: %v", err)
	}
	must(t, tab.Drop(tx))
	if _, err := Load(tx, "people"); !errors.Is(err, ErrNoTable) {
		t.Errorf("load after drop: %v", err)
	}

	// Only the ID counter is left, so nothing of the table was leaked.
	keys := 0
	for it := tx.Scan(nil, nil, false); it.Next(); {
		keys++
	}
	if keys != 1 {
		t.Errorf("%d keys left after dropping the only table, want 1", keys)
	}
}

func TestInvalidSchemas(t *testing.T) {
	tx := beginTest(t)
	col := func(names ...string) (out []Column) {
		for _, n := range names {
			out = append(out, Column{n, tuple.Int})
		}
		return out
	}
	for name, tab := range map[string]*Table{
		"no columns":            {Name: "t", PrimaryKey: []int{0}},
		"no primary key":        {Name: "t", Columns: col("a")},
		"duplicate column":      {Name: "t", Columns: col("a", "a"), PrimaryKey: []int{0}},
		"duplicate key column":  {Name: "t", Columns: col("a"), PrimaryKey: []int{0, 0}},
		"unknown key column":    {Name: "t", Columns: col("a"), PrimaryKey: []int{4}},
		"column without a type": {Name: "t", Columns: []Column{{Name: "a"}}, PrimaryKey: []int{0}},
	} {
		if err := Create(tx, tab); !errors.Is(err, ErrInvalidSchema) {
			t.Errorf("%s: got %v, want ErrInvalidSchema", name, err)
		}
	}
}

func TestVerifyFindsIndexDamage(t *testing.T) {
	tx := beginTest(t)
	tab := people(t, tx)
	must(t, tab.AddIndex(tx, "by_age", []int{2}))
	must(t, tab.Verify(tx))
	entry := tab.indexKey(tab.Indexes[0], person(4))

	must(t, tx.Delete(entry))
	if err := tab.Verify(tx); err == nil {
		t.Error("a missing index entry was not found")
	}
	wrong := person(4)
	wrong[2] = tuple.NewInt(99)
	must(t, tx.Set(tab.indexKey(tab.Indexes[0], wrong), nil))
	if err := tab.Verify(tx); err == nil {
		t.Error("an index entry with the wrong value was not found")
	}
}
