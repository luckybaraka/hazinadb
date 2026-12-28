package sql

import (
	"errors"
	"slices"
	"strconv"

	"github.com/luckybaraka/hazinadb/internal/table"
	"github.com/luckybaraka/hazinadb/internal/tuple"
)

// maxNesting limits the depth of nested expressions, because the parser is
// recursive and must not exhaust the stack on hostile input.
const maxNesting = 200

// maxOperators limits the binary operators in one statement. A chain such as
// 1+1+1 needs no recursion to parse, but its tree is evaluated recursively.
const maxOperators = 10_000

// reserved words cannot be used as identifiers unless they are quoted.
var reserved = []string{
	"and", "as", "asc", "by", "create", "delete", "desc", "drop", "false", "from", "index",
	"insert", "into", "limit", "not", "offset", "on", "or", "order", "primary", "select",
	"set", "table", "true", "update", "values", "where",
}

// Query is a statement with the number of ? placeholders in it.
type Query struct {
	Statement Statement
	Params    int
}

// Parse parses a sequence of statements separated by semicolons.
func Parse(src string) ([]Query, error) {
	tokens, err := tokenize(src)
	if err != nil {
		return nil, err
	}
	p := &parser{src: src, tokens: tokens}
	var out []Query
	for {
		for p.symbol(";") {
		}
		if p.peek().kind == tokenEnd {
			return out, nil
		}
		p.params, p.ops = 0, 0
		stmt := p.statement()
		if p.err == nil && p.peek().kind != tokenEnd {
			p.expectSymbol(";")
		}
		if p.err != nil {
			return nil, p.err
		}
		out = append(out, Query{stmt, p.params})
	}
}

// Complete reports whether src ends with a semicolon that closes a statement,
// rather than one inside quoted text or a comment. Text with any other error
// counts as complete, because more input cannot repair it.
func Complete(src string) bool {
	tokens, err := tokenize(src)
	if err != nil {
		return !errors.Is(err, ErrIncomplete)
	}
	return len(tokens) > 1 && tokens[len(tokens)-2].text == ";" && tokens[len(tokens)-2].kind == tokenSymbol
}

// parser is a recursive descent parser. The first error is kept in err, and
// from then on the parser only sees the end of the input, so callers do not
// have to check for errors after each step.
type parser struct {
	src    string
	tokens []token
	pos    int
	params int
	depth  int
	ops    int
	err    error
}

func (p *parser) peek() token { return p.tokens[p.pos] }

func (p *parser) next() token {
	t := p.tokens[p.pos]
	if t.kind != tokenEnd {
		p.pos++
	}
	return t
}

func (p *parser) fail(t token, format string, args ...any) {
	if p.err == nil {
		p.err = syntaxError(t.pos, format, args...)
		p.pos = len(p.tokens) - 1
	}
}

// word consumes a keyword if it is next.
func (p *parser) word(w string) bool {
	if t := p.peek(); t.kind == tokenWord && t.text == w {
		p.next()
		return true
	}
	return false
}

func (p *parser) symbol(s string) bool {
	if t := p.peek(); t.kind == tokenSymbol && t.text == s {
		p.next()
		return true
	}
	return false
}

func (p *parser) expectWord(words ...string) {
	for _, w := range words {
		if !p.word(w) {
			p.fail(p.peek(), "expected %s, found %s", w, p.peek())
		}
	}
}

func (p *parser) expectSymbol(s string) {
	if !p.symbol(s) {
		p.fail(p.peek(), "expected %q, found %s", s, p.peek())
	}
}

func (p *parser) name() string {
	t := p.peek()
	if t.kind == tokenQuoted && t.text != "" || t.kind == tokenWord && !slices.Contains(reserved, t.text) {
		return p.next().text
	}
	p.fail(t, "expected a name, found %s", t)
	return ""
}

// list parses item, item, ....
func list[T any](p *parser, item func() T) []T {
	out := []T{item()}
	for p.symbol(",") {
		out = append(out, item())
	}
	return out
}

func parens[T any](p *parser, item func() T) []T {
	p.expectSymbol("(")
	out := list(p, item)
	p.expectSymbol(")")
	return out
}

func (p *parser) statement() Statement {
	t := p.next()
	if t.kind == tokenWord {
		switch t.text {
		case "create":
			if p.word("index") {
				return p.createIndex()
			}
			p.expectWord("table")
			return p.createTable()
		case "drop":
			if p.word("index") {
				s := &DropIndex{Name: p.name()}
				p.expectWord("on")
				s.Table = p.name()
				return s
			}
			p.expectWord("table")
			return &DropTable{Name: p.name()}
		case "insert":
			return p.insert()
		case "explain":
			p.expectWord("select")
			s := p.selectBody()
			s.Explain = true
			return s
		case "select":
			return p.selectBody()
		case "update":
			return p.update()
		case "delete":
			p.expectWord("from")
			return &Delete{Table: p.name(), Where: p.where()}
		case "begin":
			return &Begin{}
		case "commit":
			return &Commit{}
		case "rollback":
			return &Rollback{}
		}
	}
	p.fail(t, "expected a statement, found %s", t)
	return nil
}

func (p *parser) createTable() Statement {
	s := &CreateTable{Name: p.name()}
	p.expectSymbol("(")
	for {
		if t := p.peek(); p.word("primary") {
			p.expectWord("key")
			if s.PrimaryKey != nil {
				p.fail(t, "the primary key is defined twice")
			}
			s.PrimaryKey = parens(p, p.name)
		} else {
			c := table.Column{Name: p.name(), Type: p.columnType()}
			s.Columns = append(s.Columns, c)
			if t := p.peek(); p.word("primary") {
				p.expectWord("key")
				if s.PrimaryKey != nil {
					p.fail(t, "the primary key is defined twice")
				}
				s.PrimaryKey = []string{c.Name}
			}
		}
		if !p.symbol(",") {
			break
		}
	}
	end := p.peek()
	p.expectSymbol(")")
	if s.PrimaryKey == nil {
		p.fail(end, "a table needs a primary key")
	}
	return s
}

func (p *parser) columnType() tuple.Type {
	t := p.next()
	if t.kind == tokenWord {
		switch t.text {
		case "int", "integer", "bigint":
			return tuple.Int
		case "text", "varchar":
			return tuple.Text
		case "bool", "boolean":
			return tuple.Bool
		}
	}
	p.fail(t, "expected a column type, found %s", t)
	return 0
}

func (p *parser) createIndex() Statement {
	s := &CreateIndex{Name: p.name()}
	p.expectWord("on")
	s.Table = p.name()
	s.Columns = parens(p, p.name)
	return s
}

func (p *parser) insert() Statement {
	p.expectWord("into")
	s := &Insert{Table: p.name()}
	if t := p.peek(); t.kind == tokenSymbol && t.text == "(" {
		s.Columns = parens(p, p.name)
	}
	p.expectWord("values")
	s.Rows = list(p, func() []Expr { return parens(p, p.expr) })
	return s
}

func (p *parser) selectBody() *Select {
	s := &Select{}
	if !p.symbol("*") {
		s.Items = list(p, p.item)
	}
	p.expectWord("from")
	s.Table = p.name()
	s.Where = p.where()
	if p.word("order") {
		p.expectWord("by")
		s.OrderBy = list(p, func() Order {
			o := Order{Column: p.name()}
			if !p.word("asc") {
				o.Descending = p.word("desc")
			}
			return o
		})
	}
	if p.word("limit") {
		s.Limit = p.expr()
	}
	if p.word("offset") {
		s.Offset = p.expr()
	}
	return s
}

// item parses expr [AS name]. Without AS, the source text is the name.
func (p *parser) item() Item {
	from := p.peek().pos
	it := Item{Expr: p.expr()}
	if p.err != nil {
		return it
	}
	if p.word("as") {
		it.Name = p.name()
		return it
	}
	if c, ok := it.Expr.(Column); ok {
		it.Name = c.Name
		return it
	}
	last := p.tokens[p.pos-1]
	it.Name = p.src[from : last.pos+p.sourceLen(last)]
	return it
}

// sourceLen is the length of a token in the source. Quoted text can be longer
// there than its contents, so it is measured again.
func (p *parser) sourceLen(t token) int {
	if t.kind == tokenString || t.kind == tokenQuoted {
		_, size, _ := quoted(p.src[t.pos:])
		return size
	}
	return len(t.text)
}

func (p *parser) update() Statement {
	s := &Update{Table: p.name()}
	p.expectWord("set")
	s.Set = list(p, func() Assignment {
		a := Assignment{Column: p.name()}
		p.expectSymbol("=")
		a.Expr = p.expr()
		return a
	})
	s.Where = p.where()
	return s
}

func (p *parser) where() Expr {
	if p.word("where") {
		return p.expr()
	}
	return nil
}

// levels lists the binary operators from loosest to tightest. NOT sits between
// AND and the comparisons and is handled in binary.
var levels = [][]string{
	{"or"},
	{"and"},
	{"=", "!=", "<>", "<", "<=", ">", ">="},
	{"+", "-"},
	{"*", "/", "%"},
}

const comparisonLevel = 2

func (p *parser) expr() Expr { return p.binary(0) }

func (p *parser) binary(level int) Expr {
	if level == len(levels) {
		return p.unary()
	}
	if level == comparisonLevel && p.word("not") {
		return p.nested(func() Expr { return Unary{"not", p.binary(level)} })
	}
	left := p.binary(level + 1)
	for {
		t := p.peek()
		if t.kind != tokenWord && t.kind != tokenSymbol || !slices.Contains(levels[level], t.text) {
			return left
		}
		if p.ops++; p.ops > maxOperators {
			p.fail(t, "more than %d operators in one statement", maxOperators)
			return left
		}
		p.next()
		op := t.text
		if op == "<>" {
			op = "!="
		}
		if level == comparisonLevel {
			// Comparisons do not chain: a < b < c is an error.
			return Binary{op, left, p.binary(level + 1)}
		}
		left = Binary{op, left, p.binary(level + 1)}
	}
}

// nested runs parse one level deeper and fails when the limit is reached.
func (p *parser) nested(parse func() Expr) Expr {
	if p.depth == maxNesting {
		p.fail(p.peek(), "expression is nested too deeply")
		return nil
	}
	p.depth++
	defer func() { p.depth-- }()
	return parse()
}

func (p *parser) unary() Expr {
	t := p.next()
	switch t.kind {
	case tokenNumber:
		return p.number(t, t.text)
	case tokenString:
		return Literal{tuple.NewText(t.text)}
	case tokenQuoted:
		return Column{Name: t.text}
	case tokenWord:
		if t.text == "true" || t.text == "false" {
			return Literal{tuple.NewBool(t.text == "true")}
		}
		if !slices.Contains(reserved, t.text) {
			return Column{Name: t.text}
		}
	case tokenSymbol:
		switch t.text {
		case "?":
			p.params++
			return Param{p.params - 1}
		case "-":
			// The smallest integer has no positive counterpart, so the sign
			// must be part of the literal.
			if n := p.peek(); n.kind == tokenNumber {
				p.next()
				return p.number(n, "-"+n.text)
			}
			return p.nested(func() Expr { return Unary{"-", p.unary()} })
		case "(":
			e := p.nested(p.expr)
			p.expectSymbol(")")
			return e
		}
	}
	p.fail(t, "expected an expression, found %s", t)
	return nil
}

func (p *parser) number(t token, text string) Expr {
	n, err := strconv.ParseInt(text, 10, 64)
	if err != nil {
		p.fail(t, "number %s is out of range", text)
	}
	return Literal{tuple.NewInt(n)}
}
