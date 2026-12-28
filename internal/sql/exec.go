package sql

import (
	"fmt"
	"slices"

	"github.com/luckybaraka/hazinadb/internal/kv"
	"github.com/luckybaraka/hazinadb/internal/table"
	"github.com/luckybaraka/hazinadb/internal/tuple"
)

// Result is the outcome of a statement.
type Result struct {
	Columns  []string // nil if the statement does not return rows
	Rows     [][]tuple.Value
	Affected int // rows inserted, updated or deleted
}

// ReadOnly reports whether a statement never writes.
func ReadOnly(stmt Statement) bool {
	_, ok := stmt.(*Select)
	return ok
}

// Execute runs a statement in tx. If it fails, tx may hold part of its changes
// and must be rolled back. Transaction statements are not handled here.
func Execute(tx *kv.Tx, stmt Statement, args []tuple.Value) (*Result, error) {
	switch s := stmt.(type) {
	case *CreateTable:
		return &Result{}, createTable(tx, s)
	case *DropTable:
		t, err := table.Load(tx, s.Name)
		if err != nil {
			return nil, err
		}
		return &Result{}, t.Drop(tx)
	case *CreateIndex:
		t, err := table.Load(tx, s.Table)
		if err != nil {
			return nil, err
		}
		columns, err := positions(t, s.Columns)
		if err != nil {
			return nil, err
		}
		return &Result{}, t.AddIndex(tx, s.Name, columns)
	case *DropIndex:
		t, err := table.Load(tx, s.Table)
		if err != nil {
			return nil, err
		}
		return &Result{}, t.RemoveIndex(tx, s.Name)
	case *Insert:
		return insertRows(tx, s, args)
	case *Select:
		return selectRows(tx, s, args)
	case *Update:
		return updateRows(tx, s, args)
	case *Delete:
		return deleteRows(tx, s, args)
	}
	return nil, fmt.Errorf("statement %T cannot run here", stmt)
}

// positions resolves column names.
func positions(t *table.Table, names []string) ([]int, error) {
	out := make([]int, len(names))
	for i, name := range names {
		if out[i] = t.ColumnIndex(name); out[i] < 0 {
			return nil, fmt.Errorf("table %s has no column %q", t.Name, name)
		}
	}
	return out, nil
}

func createTable(tx *kv.Tx, s *CreateTable) error {
	t := &table.Table{Name: s.Name, Columns: s.Columns}
	var err error
	if t.PrimaryKey, err = positions(t, s.PrimaryKey); err != nil {
		return err
	}
	return table.Create(tx, t)
}

func insertRows(tx *kv.Tx, s *Insert, args []tuple.Value) (*Result, error) {
	t, err := table.Load(tx, s.Table)
	if err != nil {
		return nil, err
	}
	names := s.Columns
	if len(names) == 0 {
		for _, c := range t.Columns {
			names = append(names, c.Name)
		}
	}
	columns, err := positions(t, names)
	if err != nil {
		return nil, err
	}
	for i := range t.Columns {
		// There are no NULLs or defaults, so every column needs a value.
		if !slices.Contains(columns, i) {
			return nil, fmt.Errorf("column %q needs a value", t.Columns[i].Name)
		}
	}
	if len(columns) != len(t.Columns) {
		return nil, fmt.Errorf("a column is listed twice")
	}
	b := binder{args: args}
	for _, exprs := range s.Rows {
		if len(exprs) != len(columns) {
			return nil, fmt.Errorf("%d values for %d columns", len(exprs), len(columns))
		}
		row := make(table.Row, len(columns))
		for i, e := range exprs {
			c := t.Columns[columns[i]]
			bound, err := b.bindAs(e, c.Type, "column "+c.Name)
			if err != nil {
				return nil, err
			}
			if row[columns[i]], err = eval(bound, nil); err != nil {
				return nil, err
			}
		}
		if err := t.Insert(tx, row); err != nil {
			return nil, err
		}
	}
	return &Result{Affected: len(s.Rows)}, nil
}

// find runs a plan and calls visit for each matching row until it returns false.
func (p plan) find(tx *kv.Tx, visit func(table.Row) (bool, error)) error {
	it := p.table.Scan(tx, p.access)
	for it.Next() {
		if p.filter != nil {
			ok, err := eval(p.filter, it.Row())
			if err != nil {
				return err
			}
			if !ok.Bool() {
				continue
			}
		}
		if more, err := visit(it.Row()); err != nil || !more {
			return err
		}
	}
	return it.Err()
}

func (b binder) where(e Expr) (Expr, error) {
	if e == nil {
		return nil, nil
	}
	return b.bindAs(e, tuple.Bool, "WHERE")
}

// count binds LIMIT or OFFSET, which must be a constant that is not negative.
func (b binder) count(e Expr, place string, absent int64) (int64, error) {
	if e == nil {
		return absent, nil
	}
	b.table = nil
	bound, err := b.bindAs(e, tuple.Int, place)
	if err != nil {
		return 0, err
	}
	v, err := eval(bound, nil)
	if err == nil && v.Int() < 0 {
		err = fmt.Errorf("%s must not be negative", place)
	}
	return v.Int(), err
}

func selectRows(tx *kv.Tx, s *Select, args []tuple.Value) (*Result, error) {
	t, err := table.Load(tx, s.Table)
	if err != nil {
		return nil, err
	}
	b := binder{table: t, args: args}
	result := &Result{Columns: []string{}}
	var items []Expr
	for _, item := range s.Items {
		bound, _, err := b.bind(item.Expr)
		if err != nil {
			return nil, err
		}
		items = append(items, bound)
		result.Columns = append(result.Columns, item.Name)
	}
	if len(s.Items) == 0 {
		for i, c := range t.Columns {
			items = append(items, Column{c.Name, i})
			result.Columns = append(result.Columns, c.Name)
		}
	}
	where, err := b.where(s.Where)
	if err != nil {
		return nil, err
	}
	const unlimited = -1
	limit, err := b.count(s.Limit, "LIMIT", unlimited)
	if err != nil {
		return nil, err
	}
	offset, err := b.count(s.Offset, "OFFSET", 0)
	if err != nil {
		return nil, err
	}
	var orderNames []string
	for _, o := range s.OrderBy {
		orderNames = append(orderNames, o.Column)
	}
	orderColumns, err := positions(t, orderNames)
	if err != nil {
		return nil, err
	}

	p := makePlan(t, where, s.OrderBy)
	if s.Explain {
		return &Result{Columns: []string{"plan"}, Rows: [][]tuple.Value{{tuple.NewText(p.String())}}}, nil
	}
	var rows []table.Row
	skip := offset
	if limit != 0 {
		err = p.find(tx, func(row table.Row) (bool, error) {
			if !p.sort && skip > 0 {
				skip--
				return true, nil
			}
			rows = append(rows, row)
			return p.sort || limit == unlimited || int64(len(rows)) < limit, nil
		})
		if err != nil {
			return nil, err
		}
	}
	if p.sort {
		slices.SortStableFunc(rows, func(x, y table.Row) int {
			for i, c := range orderColumns {
				if d := tuple.Compare(x[c], y[c]); d != 0 {
					if s.OrderBy[i].Descending {
						return -d
					}
					return d
				}
			}
			return 0
		})
		rows = rows[min(offset, int64(len(rows))):]
		if limit != unlimited {
			rows = rows[:min(limit, int64(len(rows)))]
		}
	}
	for _, row := range rows {
		out := make([]tuple.Value, len(items))
		for i, e := range items {
			if out[i], err = eval(e, row); err != nil {
				return nil, err
			}
		}
		result.Rows = append(result.Rows, out)
	}
	return result, nil
}

// matching returns all rows for a WHERE condition. They are collected before
// anything is changed, so a statement never sees its own changes.
func matching(tx *kv.Tx, b binder, where Expr) ([]table.Row, error) {
	bound, err := b.where(where)
	if err != nil {
		return nil, err
	}
	var rows []table.Row
	err = makePlan(b.table, bound, nil).find(tx, func(row table.Row) (bool, error) {
		rows = append(rows, row)
		return true, nil
	})
	return rows, err
}

func updateRows(tx *kv.Tx, s *Update, args []tuple.Value) (*Result, error) {
	t, err := table.Load(tx, s.Table)
	if err != nil {
		return nil, err
	}
	b := binder{table: t, args: args}
	values := map[int]Expr{}
	for _, a := range s.Set {
		i := t.ColumnIndex(a.Column)
		if i < 0 {
			return nil, fmt.Errorf("table %s has no column %q", t.Name, a.Column)
		}
		if values[i] != nil {
			return nil, fmt.Errorf("column %q is set twice", a.Column)
		}
		if values[i], err = b.bindAs(a.Expr, t.Columns[i].Type, "column "+a.Column); err != nil {
			return nil, err
		}
	}
	old, err := matching(tx, b, s.Where)
	if err != nil {
		return nil, err
	}
	updated := make([]table.Row, len(old))
	for i, row := range old {
		updated[i] = slices.Clone(row)
		for c, e := range values {
			if updated[i][c], err = eval(e, row); err != nil {
				return nil, err
			}
		}
	}
	// Remove every old row before adding the new ones. Otherwise an update
	// such as id = id + 1 would collide with rows it has yet to move.
	for _, row := range old {
		if err := t.Delete(tx, row); err != nil {
			return nil, err
		}
	}
	for _, row := range updated {
		if err := t.Insert(tx, row); err != nil {
			return nil, err
		}
	}
	return &Result{Affected: len(updated)}, nil
}

func deleteRows(tx *kv.Tx, s *Delete, args []tuple.Value) (*Result, error) {
	t, err := table.Load(tx, s.Table)
	if err != nil {
		return nil, err
	}
	rows, err := matching(tx, binder{table: t, args: args}, s.Where)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		if err := t.Delete(tx, row); err != nil {
			return nil, err
		}
	}
	return &Result{Affected: len(rows)}, nil
}
