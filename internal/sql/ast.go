package sql

import (
	"github.com/luckybaraka/hazinadb/internal/table"
	"github.com/luckybaraka/hazinadb/internal/tuple"
)

// Statement is a parsed statement: one of the pointer types below.
type Statement interface{ statement() }

// Statement types.
type (
	// CreateTable is CREATE TABLE name (column type, ..., PRIMARY KEY (column, ...)).
	CreateTable struct {
		Name       string
		Columns    []table.Column
		PrimaryKey []string
	}
	// DropTable is DROP TABLE name.
	DropTable struct{ Name string }
	// CreateIndex is CREATE INDEX name ON table (column, ...).
	CreateIndex struct {
		Name, Table string
		Columns     []string
	}
	// DropIndex is DROP INDEX name ON table.
	DropIndex struct{ Name, Table string }
	// Insert is INSERT INTO table [(column, ...)] VALUES (expr, ...), ....
	Insert struct {
		Table   string
		Columns []string // empty means all columns in table order
		Rows    [][]Expr
	}
	// Select is [EXPLAIN] SELECT items FROM table [WHERE] [ORDER BY] [LIMIT] [OFFSET].
	Select struct {
		Explain       bool
		Table         string
		Items         []Item // empty means *
		Where         Expr   // nil if absent
		OrderBy       []Order
		Limit, Offset Expr // nil if absent
	}
	// Update is UPDATE table SET column = expr, ... [WHERE].
	Update struct {
		Table string
		Set   []Assignment
		Where Expr
	}
	// Delete is DELETE FROM table [WHERE].
	Delete struct {
		Table string
		Where Expr
	}
	// Begin, Commit and Rollback control the transaction of a session.
	Begin    struct{}
	Commit   struct{}
	Rollback struct{}
)

func (*CreateTable) statement() {}
func (*DropTable) statement()   {}
func (*CreateIndex) statement() {}
func (*DropIndex) statement()   {}
func (*Insert) statement()      {}
func (*Select) statement()      {}
func (*Update) statement()      {}
func (*Delete) statement()      {}
func (*Begin) statement()       {}
func (*Commit) statement()      {}
func (*Rollback) statement()    {}

// Item is one output column of a SELECT.
type Item struct {
	Expr Expr
	Name string
}

// Order is one ORDER BY column.
type Order struct {
	Column     string
	Descending bool
}

// Assignment is one column = expr of an UPDATE.
type Assignment struct {
	Column string
	Expr   Expr
}

// Expr is an expression: one of the types below.
type Expr interface{ expr() }

// Expression types.
type (
	// Literal is a constant.
	Literal struct{ Value tuple.Value }
	// Param is a ? placeholder, numbered from 0 within its statement.
	Param struct{ Index int }
	// Column refers to a column. Index is set by bind.
	Column struct {
		Name  string
		Index int
	}
	// Unary is "-" or "not".
	Unary struct {
		Op string
		X  Expr
	}
	// Binary is an arithmetic, comparison or logical operator.
	Binary struct {
		Op   string
		L, R Expr
	}
)

func (Literal) expr() {}
func (Param) expr()   {}
func (Column) expr()  {}
func (Unary) expr()   {}
func (Binary) expr()  {}
