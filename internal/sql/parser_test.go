package sql

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

// format writes an expression with explicit parentheses.
func format(e Expr) string {
	switch e := e.(type) {
	case Literal:
		return describe(e.Value)
	case Param:
		return fmt.Sprintf("?%d", e.Index)
	case Column:
		return e.Name
	case Unary:
		return "(" + e.Op + " " + format(e.X) + ")"
	case Binary:
		return "(" + format(e.L) + " " + e.Op + " " + format(e.R) + ")"
	}
	return "?"
}

func TestExpressionPrecedence(t *testing.T) {
	for src, want := range map[string]string{
		"1 + 2 * 3 - 4":               "((1 + (2 * 3)) - 4)",
		"a or b and c":                "(a or (b and c))",
		"not a = 1 and b":             "((not (a = 1)) and b)",
		"a and not b or not not c":    "((a and (not b)) or (not (not c)))",
		"a + 1 <> -b":                 "((a + 1) != (- b))",
		"(a or b) and c":              "((a or b) and c)",
		"-9223372036854775808":        "-9223372036854775808",
		"? + ? * 2":                   "(?0 + (?1 * 2))",
		"'it''s' = \"Weird Name\"":    "('it''s' = Weird Name)",
		"TRUE and A -- comment\n":     "(true and a)",
		"a >= 1 and a<=2 and a % 2=0": "(((a >= 1) and (a <= 2)) and ((a % 2) = 0))",
	} {
		stmts, err := Parse("select * from t where " + src)
		if err != nil {
			t.Errorf("%s: %v", src, err)
			continue
		}
		if got := format(stmts[0].Statement.(*Select).Where); got != want {
			t.Errorf("%s parses as %s, want %s", src, got, want)
		}
	}
}

func TestSyntaxErrors(t *testing.T) {
	for src, want := range map[string]string{
		"selec * from t":                                        "position 1: expected a statement",
		"select from t":                                         "position 8: expected an expression",
		"select * from t where":                                 "found end of query",
		"select * from t where a < b < c":                       `position 29: expected ";"`,
		"select * from select":                                  "expected a name",
		"select 12ab from t":                                    "position 8: invalid number",
		"select 9223372036854775808 from t":                     "out of range",
		"select # from t":                                       "unexpected character",
		"create table t (a int)":                                "needs a primary key",
		"create table t (a blob)":                               "expected a column type",
		"create table t (a int primary key, b int primary key)": "defined twice",
		"insert into t values 1":                                `expected "("`,
		"delete t":                                              "expected from",
		"select * from t where a = 'open":                       "unterminated",
	} {
		_, err := Parse(src)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want an error containing %q", src, err, want)
		}
	}
	if _, err := Parse("select 'abc"); !errors.Is(err, ErrIncomplete) {
		t.Errorf("got %v, want ErrIncomplete", err)
	}
}

func TestHostileInputIsRejected(t *testing.T) {
	for name, open := range map[string]string{"parentheses": "(", "minus": "- ", "not": "not "} {
		_, err := Parse("select * from t where " + strings.Repeat(open, 100_000) + "1")
		if err == nil || !strings.Contains(err.Error(), "too deeply") {
			t.Errorf("%s: got %.100v, want a nesting error", name, err)
		}
	}
	chain := "select * from t where 1" + strings.Repeat("+1", maxOperators)
	if _, err := Parse(chain); err != nil {
		t.Errorf("a chain at the limit was rejected: %v", err)
	}
	if _, err := Parse(chain + "+1"); err == nil {
		t.Error("a chain above the limit was accepted")
	}
	if _, err := Parse(strings.Repeat(" ", MaxQuerySize+1)); err == nil {
		t.Error("an oversized query was accepted")
	}
}

func TestMultipleStatements(t *testing.T) {
	stmts, err := Parse(";begin; select ? from t; select ?, a + 'x''y' from t;; commit")
	if err != nil {
		t.Fatal(err)
	}
	if len(stmts) != 4 {
		t.Fatalf("got %d statements, want 4", len(stmts))
	}
	second := stmts[2].Statement.(*Select)
	if p := second.Items[0].Expr.(Param); p.Index != 0 {
		t.Errorf("parameters are numbered across statements: got %d", p.Index)
	}
	if stmts[2].Params != 1 || stmts[0].Params != 0 {
		t.Errorf("placeholder counts are %d and %d, want 0 and 1", stmts[0].Params, stmts[2].Params)
	}
	if name := second.Items[1].Name; name != "a + 'x''y'" {
		t.Errorf("default column name is %q", name)
	}
}

func FuzzParse(f *testing.F) {
	for _, s := range []string{
		"create table t (a int, b text, primary key (a, b))", "insert into t (a) values (1), (?)",
		"explain select a, b as c from t where not a = 1 order by a desc limit 1 offset 2",
		"update t set a = a + 1 where b = 'x'", "create index i on t (a); drop index i on t",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, src string) {
		if stmts, err := Parse(src); err != nil && stmts != nil {
			t.Fatalf("%q returned both statements and an error", src)
		}
	})
}
