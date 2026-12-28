// Package hazinadb is an embedded relational database stored in a single file.
//
//	db, err := hazinadb.Open("app.db", nil)
//	if err != nil { ... }
//	defer db.Close()
//
//	_, err = db.Exec("CREATE TABLE users (id INT PRIMARY KEY, name TEXT)")
//	_, err = db.Exec("INSERT INTO users VALUES (?, ?)", 1, "Amina")
//	res, err := db.Exec("SELECT name FROM users WHERE id = ?", 1)
//	fmt.Println(res.Rows[0][0])
//
// Transactions are serializable. Readers never block writers and writers never
// block readers. A transaction that read data changed by a concurrent commit
// fails with ErrConflict, and Update runs it again.
package hazinadb

import (
	"errors"
	"fmt"

	"github.com/luckybaraka/hazinadb/internal/kv"
	"github.com/luckybaraka/hazinadb/internal/pager"
	"github.com/luckybaraka/hazinadb/internal/sql"
	"github.com/luckybaraka/hazinadb/internal/table"
	"github.com/luckybaraka/hazinadb/internal/tuple"
)

// Errors that callers may want to test for with errors.Is.
var (
	ErrConflict     = kv.ErrConflict
	ErrReadOnly     = kv.ErrReadOnly
	ErrTxDone       = kv.ErrTxDone
	ErrClosed       = pager.ErrClosed
	ErrLocked       = pager.ErrLocked
	ErrBusy         = pager.ErrBusy
	ErrFailed       = pager.ErrFailed
	ErrDuplicateKey = table.ErrDuplicateKey
	ErrNoTable      = table.ErrNoTable

	// ErrTxAborted is returned after a statement failed inside a transaction.
	// The transaction may hold part of its changes and can only be rolled back.
	ErrTxAborted = errors.New("hazinadb: transaction aborted by an earlier error, roll it back")
)

// Options configures Open.
type Options struct {
	// NoSync skips fsync. A crash can then lose or corrupt data, so use it
	// only for tests and for loads that can be repeated.
	NoSync bool
}

// DB is an open database. It is safe for concurrent use.
type DB struct{ kv *kv.DB }

// Open opens the database file at path, creating it if it does not exist.
// A nil opts selects the defaults. Only one process can open a file at a time.
func Open(path string, opts *Options) (*DB, error) {
	if opts == nil {
		opts = &Options{}
	}
	store, err := kv.Open(path, kv.Options{NoSync: opts.NoSync})
	if err != nil {
		return nil, err
	}
	return &DB{store}, nil
}

// Close closes the database. It returns ErrBusy while transactions are open.
func (db *DB) Close() error { return db.kv.Close() }

// Stats counts the pages of the file by purpose.
type Stats = pager.Usage

// Check verifies the whole file: checksums, tree structure, page ownership,
// every row, and that each index matches its table.
func (db *DB) Check() (Stats, error) {
	stats, err := db.kv.Check()
	if err != nil {
		return stats, err
	}
	return stats, db.View(func(tx *Tx) error {
		tables, err := table.List(tx.kv)
		if err != nil {
			return err
		}
		for _, t := range tables {
			if err := t.Verify(tx.kv); err != nil {
				return err
			}
		}
		return nil
	})
}

// Result is the outcome of a statement. Values in Rows are int64, string or
// bool. Columns is nil if the statement does not return rows.
type Result struct {
	Columns      []string
	Rows         [][]any
	RowsAffected int
}

// Tx is a transaction. It must not be used by several goroutines at once.
type Tx struct {
	kv      *kv.Tx
	aborted bool
}

// Begin starts a transaction. The caller must finish it with Commit or
// Rollback. Prefer Update and View, which do that and retry conflicts.
func (db *DB) Begin(writable bool) (*Tx, error) {
	tx, err := db.kv.Begin(writable)
	if err != nil {
		return nil, err
	}
	return &Tx{kv: tx}, nil
}

// Exec runs one statement. Each ? in the query is replaced by the next value
// of args, which may be an integer, a string or a bool.
func (tx *Tx) Exec(query string, args ...any) (*Result, error) {
	stmt, values, err := prepare(query, args)
	if err != nil {
		return nil, err
	}
	return tx.run(stmt, values)
}

func (tx *Tx) run(stmt sql.Statement, args []tuple.Value) (*Result, error) {
	if tx.aborted {
		return nil, ErrTxAborted
	}
	r, err := sql.Execute(tx.kv, stmt, args)
	if err != nil {
		tx.aborted = !sql.ReadOnly(stmt)
		return nil, err
	}
	out := &Result{Columns: r.Columns, RowsAffected: r.Affected}
	for _, row := range r.Rows {
		values := make([]any, len(row))
		for i, v := range row {
			values[i] = fromValue(v)
		}
		out.Rows = append(out.Rows, values)
	}
	return out, nil
}

// Commit makes the changes durable. The transaction is finished afterwards
// even if Commit fails.
func (tx *Tx) Commit() error {
	if tx.aborted {
		tx.Rollback()
		return ErrTxAborted
	}
	return tx.kv.Commit()
}

// Rollback discards the changes. It has no effect on a finished transaction.
func (tx *Tx) Rollback() { tx.kv.Rollback() }

// View runs fn in a read-only transaction.
func (db *DB) View(fn func(*Tx) error) error {
	tx, err := db.Begin(false)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	return fn(tx)
}

// maxAttempts bounds how often Update runs a transaction that keeps losing.
const maxAttempts = 50

// Update runs fn in a transaction and commits it if fn returns nil. After a
// conflict it runs fn again on fresh data, so fn must not have side effects
// outside the transaction. It gives up with ErrConflict after many attempts.
func (db *DB) Update(fn func(*Tx) error) error {
	var err error
	for range maxAttempts {
		if err = db.attempt(fn); !errors.Is(err, ErrConflict) {
			return err
		}
	}
	return err
}

func (db *DB) attempt(fn func(*Tx) error) error {
	tx, err := db.Begin(true)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// Exec runs one statement in its own transaction.
func (db *DB) Exec(query string, args ...any) (*Result, error) {
	stmt, values, err := prepare(query, args)
	if err != nil {
		return nil, err
	}
	return db.run(stmt, values)
}

func (db *DB) run(stmt sql.Statement, args []tuple.Value) (result *Result, err error) {
	in := db.Update
	if sql.ReadOnly(stmt) {
		in = db.View
	}
	err = in(func(tx *Tx) error {
		result, err = tx.run(stmt, args)
		return err
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func prepare(query string, args []any) (sql.Statement, []tuple.Value, error) {
	stmts, err := sql.Parse(query)
	if err != nil {
		return nil, nil, err
	}
	if len(stmts) != 1 {
		return nil, nil, fmt.Errorf("hazinadb: expected one statement, found %d", len(stmts))
	}
	if want := stmts[0].Params; len(args) != want {
		return nil, nil, fmt.Errorf("hazinadb: query has %d placeholders, got %d values", want, len(args))
	}
	values := make([]tuple.Value, len(args))
	for i, a := range args {
		if values[i], err = toValue(a); err != nil {
			return nil, nil, fmt.Errorf("hazinadb: parameter %d: %w", i+1, err)
		}
	}
	return stmts[0].Statement, values, nil
}

func toValue(v any) (tuple.Value, error) {
	switch v := v.(type) {
	case int:
		return tuple.NewInt(int64(v)), nil
	case int32:
		return tuple.NewInt(int64(v)), nil
	case int64:
		return tuple.NewInt(v), nil
	case string:
		return tuple.NewText(v), nil
	case bool:
		return tuple.NewBool(v), nil
	}
	return tuple.Value{}, fmt.Errorf("unsupported type %T", v)
}

func fromValue(v tuple.Value) any {
	switch v.Type() {
	case tuple.Int:
		return v.Int()
	case tuple.Bool:
		return v.Bool()
	}
	return v.Text()
}
