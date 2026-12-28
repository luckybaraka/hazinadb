package sql

import (
	"errors"
	"fmt"
	"math"

	"github.com/luckybaraka/hazinadb/internal/table"
	"github.com/luckybaraka/hazinadb/internal/tuple"
)

// Errors raised while computing an expression.
var (
	ErrOverflow       = errors.New("integer overflow")
	ErrDivisionByZero = errors.New("division by zero")
)

// binder resolves names and parameters and checks types before a statement
// runs, so that type errors do not depend on which rows exist.
type binder struct {
	table *table.Table // nil if columns are not allowed
	args  []tuple.Value
}

// bind returns a resolved copy of e and its type. Constant parts are computed.
func (b binder) bind(e Expr) (Expr, tuple.Type, error) {
	switch e := e.(type) {
	case Literal:
		return e, e.Value.Type(), nil
	case Param:
		if e.Index >= len(b.args) {
			return nil, 0, fmt.Errorf("no value for parameter %d", e.Index+1)
		}
		v := b.args[e.Index]
		return Literal{v}, v.Type(), nil
	case Column:
		if b.table == nil {
			return nil, 0, fmt.Errorf("column %q is not allowed here", e.Name)
		}
		i := b.table.ColumnIndex(e.Name)
		if i < 0 {
			return nil, 0, fmt.Errorf("table %s has no column %q", b.table.Name, e.Name)
		}
		return Column{e.Name, i}, b.table.Columns[i].Type, nil
	case Unary:
		return b.bindUnary(e)
	case Binary:
		return b.bindBinary(e)
	}
	return nil, 0, fmt.Errorf("unknown expression %T", e)
}

func (b binder) bindUnary(e Unary) (Expr, tuple.Type, error) {
	x, t, err := b.bind(e.X)
	if err != nil {
		return nil, 0, err
	}
	want := tuple.Int
	if e.Op == "not" {
		want = tuple.Bool
	}
	if t != want {
		return nil, 0, fmt.Errorf("operator %s needs %s, got %s", e.Op, want, t)
	}
	return fold(Unary{e.Op, x}, t, x)
}

func (b binder) bindBinary(e Binary) (Expr, tuple.Type, error) {
	l, lt, err := b.bind(e.L)
	if err != nil {
		return nil, 0, err
	}
	r, rt, err := b.bind(e.R)
	if err != nil {
		return nil, 0, err
	}
	if lt != rt {
		return nil, 0, fmt.Errorf("operator %s cannot combine %s and %s", e.Op, lt, rt)
	}
	result := tuple.Bool
	switch e.Op {
	case "and", "or":
		if lt != tuple.Bool {
			return nil, 0, fmt.Errorf("operator %s needs BOOL, got %s", e.Op, lt)
		}
	case "+", "-", "*", "/", "%":
		if lt != tuple.Int {
			return nil, 0, fmt.Errorf("operator %s needs INT, got %s", e.Op, lt)
		}
		result = tuple.Int
	}
	return fold(Binary{e.Op, l, r}, result, l, r)
}

// fold replaces e by its value if all its operands are constant.
func fold(e Expr, t tuple.Type, operands ...Expr) (Expr, tuple.Type, error) {
	for _, x := range operands {
		if _, ok := x.(Literal); !ok {
			return e, t, nil
		}
	}
	v, err := eval(e, nil)
	return Literal{v}, t, err
}

// bindAs is bind for a place that requires a certain type.
func (b binder) bindAs(e Expr, want tuple.Type, place string) (Expr, error) {
	bound, got, err := b.bind(e)
	if err != nil {
		return nil, err
	}
	if got != want {
		return nil, fmt.Errorf("%s needs %s, got %s", place, want, got)
	}
	return bound, nil
}

// eval computes a bound expression for a row.
func eval(e Expr, row table.Row) (tuple.Value, error) {
	switch e := e.(type) {
	case Literal:
		return e.Value, nil
	case Column:
		return row[e.Index], nil
	case Unary:
		x, err := eval(e.X, row)
		if err != nil {
			return tuple.Value{}, err
		}
		if e.Op == "not" {
			return tuple.NewBool(!x.Bool()), nil
		}
		return arithmetic("-", 0, x.Int())
	case Binary:
		l, err := eval(e.L, row)
		if err != nil {
			return tuple.Value{}, err
		}
		if e.Op == "and" && !l.Bool() || e.Op == "or" && l.Bool() {
			return l, nil
		}
		r, err := eval(e.R, row)
		if err != nil {
			return tuple.Value{}, err
		}
		return apply(e.Op, l, r)
	}
	return tuple.Value{}, fmt.Errorf("cannot evaluate %T", e)
}

func apply(op string, l, r tuple.Value) (tuple.Value, error) {
	c := tuple.Compare(l, r)
	switch op {
	case "and", "or":
		return r, nil // The left side did not decide the result.
	case "=":
		return tuple.NewBool(c == 0), nil
	case "!=":
		return tuple.NewBool(c != 0), nil
	case "<":
		return tuple.NewBool(c < 0), nil
	case "<=":
		return tuple.NewBool(c <= 0), nil
	case ">":
		return tuple.NewBool(c > 0), nil
	case ">=":
		return tuple.NewBool(c >= 0), nil
	}
	return arithmetic(op, l.Int(), r.Int())
}

func arithmetic(op string, a, b int64) (tuple.Value, error) {
	var n int64
	overflow := false
	switch op {
	case "+":
		n = a + b
		overflow = (n > a) != (b > 0)
	case "-":
		n = a - b
		overflow = (n < a) != (b > 0)
	case "*":
		n = a * b
		overflow = a != 0 && (n/a != b || a == -1 && b == math.MinInt64)
	case "/", "%":
		if b == 0 {
			return tuple.Value{}, ErrDivisionByZero
		}
		if op == "%" {
			n = a % b
		} else {
			n = a / b
			overflow = a == math.MinInt64 && b == -1
		}
	default:
		return tuple.Value{}, fmt.Errorf("unknown operator %q", op)
	}
	if overflow {
		return tuple.Value{}, ErrOverflow
	}
	return tuple.NewInt(n), nil
}
