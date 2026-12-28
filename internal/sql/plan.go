package sql

import (
	"fmt"
	"strings"

	"github.com/luckybaraka/hazinadb/internal/table"
	"github.com/luckybaraka/hazinadb/internal/tuple"
)

// plan describes how the rows of a statement are found.
type plan struct {
	table  *table.Table
	access table.Range
	key    []int // columns of the scanned key, in key order
	filter Expr  // full WHERE condition, nil if absent
	sort   bool  // rows must be sorted after the scan
}

// limits collects what a WHERE condition requires of one column.
type limits struct {
	equal     *tuple.Value
	low, high *table.Bound
}

// makePlan chooses the key that narrows the scan most: the one with the most
// leading columns fixed by equality, then one with a range on the next column.
// The primary key wins ties, because an index needs an extra lookup per row.
//
// The filter is still applied to every row, so the scan only has to return a
// superset of the matching rows.
func makePlan(t *table.Table, where Expr, order []Order) plan {
	columns := map[int]*limits{}
	collect(where, columns)

	best := plan{table: t, key: t.PrimaryKey, filter: where}
	bestScore := best.narrow(columns)
	for i := range t.Indexes {
		ix := &t.Indexes[i]
		p := plan{table: t, key: append(ix.Columns[:len(ix.Columns):len(ix.Columns)], t.PrimaryKey...), filter: where}
		p.access.Index = ix
		if score := p.narrow(columns); score > bestScore {
			best, bestScore = p, score
		}
	}
	best.arrange(order)
	return best
}

// collect finds comparisons between a column and a constant that must hold for
// the whole condition to be true.
func collect(e Expr, columns map[int]*limits) {
	b, ok := e.(Binary)
	if !ok {
		return
	}
	if b.Op == "and" {
		collect(b.L, columns)
		collect(b.R, columns)
		return
	}
	op := b.Op
	col, isCol := b.L.(Column)
	lit, isLit := b.R.(Literal)
	if !isCol {
		col, isCol = b.R.(Column)
		lit, isLit = b.L.(Literal)
		if mirrored, ok := map[string]string{"<": ">", "<=": ">=", ">": "<", ">=": "<="}[op]; ok {
			op = mirrored
		}
	}
	if !isCol || !isLit || op == "!=" || op == "or" {
		return
	}
	l := columns[col.Index]
	if l == nil {
		l = &limits{}
		columns[col.Index] = l
	}
	bound := &table.Bound{Value: lit.Value, Inclusive: op == "<=" || op == ">="}
	switch op {
	case "=":
		l.equal = &lit.Value
	case ">", ">=":
		l.low = bound
	case "<", "<=":
		l.high = bound
	}
}

// narrow sets the scan range from the column limits and returns its score.
func (p *plan) narrow(columns map[int]*limits) int {
	score := 0
	for _, c := range p.key {
		l := columns[c]
		if l == nil {
			break
		}
		if l.equal == nil {
			p.access.Low, p.access.High = l.low, l.high
			score++
			break
		}
		p.access.Equal = append(p.access.Equal, *l.equal)
		score += 2
	}
	return score
}

// arrange decides whether the scan already returns rows in the wanted order.
func (p *plan) arrange(order []Order) {
	fixed := map[int]bool{}
	for _, c := range p.key[:len(p.access.Equal)] {
		fixed[c] = true
	}
	rest := p.key[len(p.access.Equal):]
	directions := map[bool]bool{}
	for _, o := range order {
		c := p.table.ColumnIndex(o.Column)
		if fixed[c] {
			continue // All rows have the same value.
		}
		if len(rest) == 0 {
			break // The key is unique, so later columns cannot matter.
		}
		if rest[0] != c {
			p.sort = true
			return
		}
		fixed[c] = true
		rest = rest[1:]
		directions[o.Descending] = true
	}
	p.sort = len(directions) > 1
	p.access.Reverse = !p.sort && directions[true]
}

// String describes the plan for EXPLAIN.
func (p plan) String() string {
	var b strings.Builder
	r := p.access
	kind := "scan"
	if len(r.Equal) > 0 || r.Low != nil || r.High != nil {
		kind = "range"
	}
	if r.Index == nil && len(r.Equal) == len(p.key) {
		kind = "lookup"
	}
	source := "primary key"
	if r.Index != nil {
		source = "index " + r.Index.Name
	}
	fmt.Fprintf(&b, "%s on %s using %s", kind, p.table.Name, source)
	name := func(i int) string { return p.table.Columns[p.key[i]].Name }
	var conditions []string
	for i, v := range r.Equal {
		conditions = append(conditions, name(i)+" = "+describe(v))
	}
	next := len(r.Equal)
	if r.Low != nil {
		op := " > "
		if r.Low.Inclusive {
			op = " >= "
		}
		conditions = append(conditions, name(next)+op+describe(r.Low.Value))
	}
	if r.High != nil {
		op := " < "
		if r.High.Inclusive {
			op = " <= "
		}
		conditions = append(conditions, name(next)+op+describe(r.High.Value))
	}
	if len(conditions) > 0 {
		b.WriteString(" (" + strings.Join(conditions, ", ") + ")")
	}
	if r.Reverse {
		b.WriteString(", descending")
	}
	if p.filter != nil {
		b.WriteString(", filter")
	}
	if p.sort {
		b.WriteString(", sort")
	}
	return b.String()
}

func describe(v tuple.Value) string {
	if v.Type() == tuple.Text {
		return "'" + strings.ReplaceAll(v.Text(), "'", "''") + "'"
	}
	return v.String()
}
