package sql

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"strings"
	"testing"

	"github.com/luckybaraka/hazinadb/internal/kv"
	"github.com/luckybaraka/hazinadb/internal/table"
	"github.com/luckybaraka/hazinadb/internal/tuple"
)

type session struct {
	t  *testing.T
	tx *kv.Tx
}

func newSession(t *testing.T) session {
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
	return session{t, tx}
}

func (s session) try(query string, args ...tuple.Value) (*Result, error) {
	stmts, err := Parse(query)
	if err != nil {
		return nil, err
	}
	var last *Result
	for _, stmt := range stmts {
		if last, err = Execute(s.tx, stmt.Statement, args); err != nil {
			return nil, err
		}
	}
	return last, nil
}

// run returns the rows as text: values joined by commas, rows by spaces.
func (s session) run(query string, args ...tuple.Value) string {
	s.t.Helper()
	r, err := s.try(query, args...)
	if err != nil {
		s.t.Fatalf("%s: %v", query, err)
	}
	var rows []string
	for _, row := range r.Rows {
		var values []string
		for _, v := range row {
			values = append(values, v.String())
		}
		rows = append(rows, strings.Join(values, ","))
	}
	return strings.Join(rows, " ")
}

func (s session) expect(query, want string, args ...tuple.Value) {
	s.t.Helper()
	if got := s.run(query, args...); got != want {
		s.t.Errorf("%s\n got %s\nwant %s", query, got, want)
	}
}

const fruit = `
	create table fruit (id int primary key, name text, price int, ripe bool);
	insert into fruit values
		(1, 'apple', 30, true), (2, 'banana', 10, false),
		(3, 'cherry', 50, true), (4, 'date', 30, false);`

func TestSelect(t *testing.T) {
	s := newSession(t)
	s.run(fruit)
	s.expect("select * from fruit where id = 3", "3,cherry,50,true")
	s.expect("select name from fruit where price = 30 and not ripe", "date")
	s.expect("select id, price * 2 + 1 as p from fruit where id < 3", "1,61 2,21")
	s.expect("select id from fruit order by price desc, name", "3 1 4 2")
	s.expect("select id from fruit order by id desc limit 2 offset 1", "3 2")
	s.expect("select id from fruit order by price limit 2 offset 1", "1 4")
	s.expect("select id from fruit order by price offset 9", "")
	s.expect("select id from fruit limit 0", "")
	s.expect("select id from fruit where name = ? or id = ?", "1 2", tuple.NewText("apple"), tuple.NewInt(2))
	s.expect("select id from fruit where 2 >= id", "1 2")
	s.expect("select id from fruit where id = 1 and id = 2", "")
}

func TestUpdateAndDelete(t *testing.T) {
	s := newSession(t)
	s.run(fruit)
	s.run("create index by_price on fruit (price)")
	s.run("update fruit set price = price + 5, ripe = true where price <= 30")
	s.expect("select id, price from fruit where price > 0 order by price, id", "2,15 1,35 4,35 3,50")
	// Moving every primary key by one passes through occupied keys.
	s.run("update fruit set id = id + 1")
	s.expect("select id, name from fruit", "2,apple 3,banana 4,cherry 5,date")
	s.run("delete from fruit where price = 35")
	s.expect("select name from fruit where price >= 0 order by price", "banana cherry")
	r, err := s.try("delete from fruit")
	if err != nil || r.Affected != 2 {
		t.Fatalf("delete affected %+v, %v; want 2 rows", r, err)
	}
	s.expect("select * from fruit", "")
}

func TestPlans(t *testing.T) {
	s := newSession(t)
	s.run(`create table t (a int, b int, c text, primary key (a, b));
		create index by_c on t (c); create index by_bc on t (b, c)`)
	for query, want := range map[string]string{
		"select * from t":                                 "scan on t using primary key",
		"select * from t where a = 1 and b = 2":           "lookup on t using primary key (a = 1, b = 2), filter",
		"select * from t where a = 1 and b > 2 and b < 9": "range on t using primary key (a = 1, b > 2, b < 9), filter",
		"select * from t where c = 'x'":                   "range on t using index by_c (c = 'x'), filter",
		"select * from t where c >= 'x' and b = 1":        "range on t using index by_bc (b = 1, c >= 'x'), filter",
		"select * from t where a = 1 or b = 2":            "scan on t using primary key, filter",
		"select * from t where c != 'x'":                  "scan on t using primary key, filter",
		"select * from t order by a desc, b desc":         "scan on t using primary key, descending",
		"select * from t order by a desc, b":              "scan on t using primary key, sort",
		"select * from t where a = 1 order by b":          "range on t using primary key (a = 1), filter",
		"select * from t where c = 'x' order by a, b, c":  "range on t using index by_c (c = 'x'), filter",
		"select * from t where c = 'x' order by b":        "range on t using index by_c (c = 'x'), filter, sort",
	} {
		s.expect("explain "+query, want)
	}
}

// TestPlansReturnTheSameRows runs random queries on an indexed table and on an
// identical table without indexes. The indexes must not change any result.
func TestPlansReturnTheSameRows(t *testing.T) {
	s := newSession(t)
	rng := rand.New(rand.NewPCG(11, 0))
	for _, name := range []string{"plain", "indexed"} {
		s.run("create table " + name + " (id int primary key, a int, b text, c bool)")
	}
	s.run("create index i1 on indexed (a); create index i2 on indexed (b, a); create index i3 on indexed (c, b)")
	randomValue := func(col string) string {
		switch col {
		case "b":
			return "'" + string(rune('a'+rng.IntN(6))) + "'"
		case "c":
			return fmt.Sprint(rng.IntN(2) == 0)
		}
		return fmt.Sprint(rng.IntN(12))
	}
	for id := range 200 {
		values := fmt.Sprintf("values (%d, %s, %s, %s)", id, randomValue("a"), randomValue("b"), randomValue("c"))
		s.run("insert into plain " + values + "; insert into indexed " + values)
	}
	columns := []string{"id", "a", "b", "c"}
	operators := []string{"=", "=", "<", "<=", ">", ">=", "!="}
	for i := range 1500 {
		var conditions []string
		for range 1 + rng.IntN(3) {
			c := columns[rng.IntN(4)]
			sides := []string{c, randomValue(c)}
			rng.Shuffle(2, func(i, j int) { sides[i], sides[j] = sides[j], sides[i] })
			conditions = append(conditions, sides[0]+" "+operators[rng.IntN(len(operators))]+" "+sides[1])
		}
		where := " where " + strings.Join(conditions, []string{" and ", " and ", " or "}[rng.IntN(3)])
		direction := []string{"", " desc"}
		tail := where + fmt.Sprintf(" order by %s%s, id%s", columns[1+rng.IntN(3)], direction[rng.IntN(2)], direction[rng.IntN(2)])
		if rng.IntN(2) == 0 {
			tail += fmt.Sprintf(" limit %d offset %d", rng.IntN(20), rng.IntN(5))
		}
		want, got := s.run("select * from plain"+tail), s.run("select * from indexed"+tail)
		if got != want {
			t.Fatalf("query %d: select * from indexed%s\nplan %s\n got %s\nwant %s",
				i, tail, s.run("explain select * from indexed"+tail), got, want)
		}
	}
}

func TestStatementErrors(t *testing.T) {
	s := newSession(t)
	s.run(fruit)
	for query, want := range map[string]string{
		"select * from nothing":                                                     "table does not exist",
		"select colour from fruit":                                                  `no column "colour"`,
		"select * from fruit where name = 3":                                        "cannot combine TEXT and INT",
		"select * from fruit where price":                                           "WHERE needs BOOL",
		"select * from fruit where not price":                                       "operator not needs BOOL",
		"select * from fruit where name + name = 'x'":                               "operator + needs INT",
		"select * from fruit where id = ?":                                          "no value for parameter 1",
		"select * from fruit limit id":                                              "not allowed here",
		"select * from fruit limit -1":                                              "must not be negative",
		"select * from fruit order by colour":                                       `no column "colour"`,
		"insert into fruit (id, name) values (9, 'x')":                              `column "price" needs a value`,
		"insert into fruit values (9, 'x', 1)":                                      "3 values for 4 columns",
		"insert into fruit values (9, 'x', 'y', true)":                              "column price needs INT, got TEXT",
		"insert into fruit values (1, 'x', 1, true)":                                "duplicate primary key",
		"insert into fruit (id, id, name, price, ripe) values (1, 1, 'x', 1, true)": "listed twice",
		"update fruit set id = 1":                                                   "duplicate primary key",
		"update fruit set price = 1, price = 2":                                     "set twice",
		"create table fruit (a int primary key)":                                    "table already exists",
		"create index i on fruit (colour)":                                          `no column "colour"`,
		"drop index i on fruit":                                                     "index does not exist",
		"begin":                                                                     "cannot run here",
	} {
		if _, err := s.try(query); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want an error containing %q", query, err, want)
		}
	}
}

func TestArithmeticErrors(t *testing.T) {
	s := newSession(t)
	s.run("create table n (id int primary key, v int); insert into n values (1, 9223372036854775807), (2, -9223372036854775808)")
	for query, want := range map[string]error{
		"select v + 1 from n where id = 1":       ErrOverflow,
		"select v - 1 from n where id = 2":       ErrOverflow,
		"select -v from n where id = 2":          ErrOverflow,
		"select v * -1 from n where id = 2":      ErrOverflow,
		"select -1 * v from n where id = 2":      ErrOverflow,
		"select v * 2 from n where id = 1":       ErrOverflow,
		"select v / -1 from n where id = 2":      ErrOverflow,
		"select v / 0 from n":                    ErrDivisionByZero,
		"select v % (id - id) from n":            ErrDivisionByZero,
		"select v - 1 + 1, -v from n where id=1": nil,
		"select v % -1 from n where id = 2":      nil,
	} {
		if _, err := s.try(query); !errors.Is(err, want) {
			t.Errorf("%s: got %v, want %v", query, err, want)
		}
	}
}

func TestLongKeyIsRejected(t *testing.T) {
	s := newSession(t)
	s.run("create table t (k text primary key)")
	if _, err := s.try("insert into t values (?)", tuple.NewText(strings.Repeat("k", 2000))); err == nil {
		t.Fatal("a key above the size limit was accepted")
	}
	if _, err := s.try("select * from t where k = ?", tuple.NewText(strings.Repeat("k", 2000))); err != nil {
		t.Fatalf("looking up a long key must find nothing, got %v", err)
	}
	if _, err := table.Load(s.tx, "t"); err != nil {
		t.Fatal(err)
	}
}
