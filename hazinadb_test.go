package hazinadb_test

import (
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"sync"
	"testing"

	"github.com/luckybaraka/hazinadb"
)

func open(t testing.TB, path string) *hazinadb.DB {
	t.Helper()
	db, err := hazinadb.Open(path, &hazinadb.Options{NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil && !errors.Is(err, hazinadb.ErrClosed) {
			t.Error(err)
		}
	})
	return db
}

func openTemp(t testing.TB) *hazinadb.DB { return open(t, filepath.Join(t.TempDir(), "test.db")) }

func exec(t testing.TB, db *hazinadb.DB, query string, args ...any) *hazinadb.Result {
	t.Helper()
	r, err := db.Exec(query, args...)
	if err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return r
}

func TestExecAndReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	db := open(t, path)
	exec(t, db, "CREATE TABLE users (id INT PRIMARY KEY, name TEXT, admin BOOL)")
	exec(t, db, "CREATE INDEX by_name ON users (name)")
	if r := exec(t, db, "INSERT INTO users VALUES (?, ?, ?), (2, 'Baraka', false)", 1, "Amina", true); r.RowsAffected != 2 {
		t.Fatalf("RowsAffected = %d, want 2", r.RowsAffected)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db = open(t, path)
	r := exec(t, db, "SELECT id, name, admin FROM users WHERE name >= ? ORDER BY name", "A")
	want := &hazinadb.Result{
		Columns: []string{"id", "name", "admin"},
		Rows:    [][]any{{int64(1), "Amina", true}, {int64(2), "Baraka", false}},
	}
	if !reflect.DeepEqual(r, want) {
		t.Fatalf("got %+v, want %+v", r, want)
	}
	if _, err := db.Check(); err != nil {
		t.Fatal(err)
	}
}

func TestFailedStatementAbortsTransaction(t *testing.T) {
	db := openTemp(t)
	exec(t, db, "CREATE TABLE t (id INT PRIMARY KEY)")
	err := db.Update(func(tx *hazinadb.Tx) error {
		// The first row of this statement is buffered before the second fails.
		if _, err := tx.Exec("INSERT INTO t VALUES (1), (1)"); !errors.Is(err, hazinadb.ErrDuplicateKey) {
			t.Errorf("got %v, want ErrDuplicateKey", err)
		}
		if _, err := tx.Exec("SELECT * FROM t"); !errors.Is(err, hazinadb.ErrTxAborted) {
			t.Errorf("got %v, want ErrTxAborted", err)
		}
		return nil // Ignoring the error must not commit half a statement.
	})
	if !errors.Is(err, hazinadb.ErrTxAborted) {
		t.Fatalf("got %v, want ErrTxAborted", err)
	}
	if r := exec(t, db, "SELECT * FROM t"); len(r.Rows) != 0 {
		t.Fatalf("found %d rows after an aborted transaction", len(r.Rows))
	}
}

func TestExecRejectsBadCalls(t *testing.T) {
	db := openTemp(t)
	exec(t, db, "CREATE TABLE t (id INT PRIMARY KEY)")
	for _, call := range []func() (*hazinadb.Result, error){
		func() (*hazinadb.Result, error) { return db.Exec("") },
		func() (*hazinadb.Result, error) { return db.Exec("BEGIN") },
		func() (*hazinadb.Result, error) { return db.Exec("DROP TABLE a; DROP TABLE b") },
		func() (*hazinadb.Result, error) { return db.Exec("SELECT ? FROM t", 1.5) },
		func() (*hazinadb.Result, error) { return db.Exec("DELETE FROM t WHERE id = ?", 1, 2) },
		func() (*hazinadb.Result, error) { return db.Exec("DELETE FROM t WHERE id = ?") },
	} {
		if r, err := call(); err == nil {
			t.Errorf("got %+v, want an error", r)
		}
	}
}

func TestViewIsReadOnly(t *testing.T) {
	db := openTemp(t)
	err := db.View(func(tx *hazinadb.Tx) error {
		_, err := tx.Exec("CREATE TABLE t (id INT PRIMARY KEY)")
		return err
	})
	if !errors.Is(err, hazinadb.ErrReadOnly) {
		t.Fatalf("got %v, want ErrReadOnly", err)
	}
}

// Transfers move money between accounts while readers check that the total
// never changes.
func TestConcurrentTransfersKeepTheTotal(t *testing.T) {
	const accounts, initial = 10, 100
	db := openTemp(t)
	exec(t, db, "CREATE TABLE accounts (id INT PRIMARY KEY, balance INT)")
	for i := range accounts {
		exec(t, db, "INSERT INTO accounts VALUES (?, ?)", i, initial)
	}
	total := func() (sum int64, err error) {
		r, err := db.Exec("SELECT balance FROM accounts")
		if err != nil {
			return 0, err
		}
		for _, row := range r.Rows {
			sum += row[0].(int64)
		}
		return sum, nil
	}
	var wg sync.WaitGroup
	for w := range 4 {
		wg.Go(func() {
			for i := range 40 {
				from, to := (w+i)%accounts, (w*3+i*7+1)%accounts
				err := db.Update(func(tx *hazinadb.Tx) error {
					if _, err := tx.Exec("UPDATE accounts SET balance = balance - 5 WHERE id = ?", from); err != nil {
						return err
					}
					_, err := tx.Exec("UPDATE accounts SET balance = balance + 5 WHERE id = ?", to)
					return err
				})
				if err != nil {
					t.Error(err)
				}
			}
		})
		wg.Go(func() {
			for range 40 {
				if sum, err := total(); err != nil || sum != accounts*initial {
					t.Errorf("total is %d, %v; want %d", sum, err, accounts*initial)
				}
			}
		})
	}
	wg.Wait()
	if sum, err := total(); err != nil || sum != accounts*initial {
		t.Fatalf("total is %d, %v; want %d", sum, err, accounts*initial)
	}
}

func TestSession(t *testing.T) {
	db := openTemp(t)
	s := db.Session()
	defer s.Close()
	ignore := func(*hazinadb.Result) error { return nil }
	must := func(script string, want error) {
		t.Helper()
		if err := s.Run(script, ignore); !errors.Is(err, want) {
			t.Fatalf("%s: got %v, want %v", script, err, want)
		}
	}
	must("create table t (id int primary key); insert into t values (1)", nil)
	must("begin; insert into t values (2); rollback", nil)
	must("begin; insert into t values (3); commit", nil)
	must("begin; insert into t values (3)", hazinadb.ErrDuplicateKey)
	if !s.InTx() {
		t.Fatal("a failed statement must leave the transaction open for ROLLBACK")
	}
	must("commit", hazinadb.ErrTxAborted)
	must("commit", hazinadb.ErrNoTx)
	must("begin; begin", hazinadb.ErrTxOpen)
	s.Close()
	if r := exec(t, db, "select * from t"); fmt.Sprint(r.Rows) != "[[1] [3]]" {
		t.Fatalf("got %v, want [[1] [3]]", r.Rows)
	}
	for script, want := range map[string]bool{
		"select 1;": true, "select 1; -- done": true, "select #": true,
		"select 1": false, "select ';": false, "select 1 -- a;": false, "": false,
	} {
		if got := hazinadb.Complete(script); got != want {
			t.Errorf("Complete(%q) = %v, want %v", script, got, want)
		}
	}
}
