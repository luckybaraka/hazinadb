package hazinadb

import (
	"errors"

	"github.com/luckybaraka/hazinadb/internal/sql"
)

// Errors returned for misplaced transaction statements.
var (
	ErrTxOpen = errors.New("hazinadb: a transaction is already open")
	ErrNoTx   = errors.New("hazinadb: no transaction is open")
)

// Session runs scripts that may contain BEGIN, COMMIT and ROLLBACK. Statements
// outside a transaction are committed one by one. It is meant for interactive
// use and must not be shared between goroutines.
type Session struct {
	db *DB
	tx *Tx
}

// Session returns a new session.
func (db *DB) Session() *Session { return &Session{db: db} }

// InTx reports whether a transaction is open.
func (s *Session) InTx() bool { return s.tx != nil }

// Close rolls back the open transaction, if any.
func (s *Session) Close() {
	if s.tx != nil {
		s.tx.Rollback()
		s.tx = nil
	}
}

// Run executes the statements of a script in order and stops at the first
// error. It calls visit with the result of each statement.
func (s *Session) Run(script string, visit func(*Result) error) error {
	stmts, err := sql.Parse(script)
	if err != nil {
		return err
	}
	for _, stmt := range stmts {
		r, err := s.run(stmt.Statement)
		if err != nil {
			return err
		}
		if err := visit(r); err != nil {
			return err
		}
	}
	return nil
}

func (s *Session) run(stmt sql.Statement) (*Result, error) {
	switch stmt.(type) {
	case *sql.Begin:
		if s.tx != nil {
			return nil, ErrTxOpen
		}
		tx, err := s.db.Begin(true)
		if err != nil {
			return nil, err
		}
		s.tx = tx
		return &Result{}, nil
	case *sql.Commit, *sql.Rollback:
		if s.tx == nil {
			return nil, ErrNoTx
		}
		tx := s.tx
		s.tx = nil
		if _, ok := stmt.(*sql.Commit); ok {
			return &Result{}, tx.Commit()
		}
		tx.Rollback()
		return &Result{}, nil
	}
	if s.tx != nil {
		return s.tx.run(stmt, nil)
	}
	return s.db.run(stmt, nil)
}

// Complete reports whether a script ends with a semicolon outside quoted text
// and comments, so that it can be run without waiting for more input.
func Complete(script string) bool { return sql.Complete(script) }
