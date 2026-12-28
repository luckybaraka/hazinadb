// Package kv is an ordered key-value store with serializable transactions.
//
// Each transaction reads from the snapshot that was current when it began and
// keeps its writes in memory. At commit, the keys it read are compared with
// the keys written by transactions that committed in the meantime. Any overlap
// means the result could depend on stale data, so the commit is refused.
package kv

import (
	"bytes"
	"errors"
	"slices"
	"sync"

	"github.com/luckybaraka/hazinadb/internal/btree"
	"github.com/luckybaraka/hazinadb/internal/pager"
)

// Size limits for keys and values in bytes.
const (
	MaxKeySize   = btree.MaxKeySize
	MaxValueSize = 3000
)

// Errors returned by transactions.
var (
	ErrConflict      = errors.New("kv: transaction conflicts with a concurrent commit")
	ErrReadOnly      = errors.New("kv: transaction is read-only")
	ErrTxDone        = errors.New("kv: transaction has already finished")
	ErrValueTooLarge = errors.New("kv: value exceeds the size limit")
)

// Options configures Open.
type Options = pager.Options

// DB is an open key-value store. It is safe for concurrent use.
type DB struct {
	pager *pager.Pager

	commit  sync.Mutex // serialises commits and guards history
	history []commitRecord
}

// commitRecord lists the keys written by one commit, in order. Records are
// kept only while an open transaction started before that commit.
type commitRecord struct {
	version uint64
	keys    [][]byte
}

// Open opens the store at path, creating it if it does not exist.
func Open(path string, opts Options) (*DB, error) {
	p, err := pager.Open(path, opts)
	if err != nil {
		return nil, err
	}
	return &DB{pager: p}, nil
}

// Close closes the store. It fails while transactions are open.
func (db *DB) Close() error { return db.pager.Close() }

// Check verifies the integrity of the whole file.
func (db *DB) Check() (pager.Usage, error) {
	s, err := db.pager.Snapshot()
	if err != nil {
		return pager.Usage{}, err
	}
	defer s.Release()
	return s.Check()
}

// Begin starts a transaction. The caller must finish it with Commit or
// Rollback, because an open transaction keeps old pages from being reused.
func (db *DB) Begin(writable bool) (*Tx, error) {
	s, err := db.pager.Snapshot()
	if err != nil {
		return nil, err
	}
	return &Tx{db: db, snap: s, writable: writable, writes: btree.New(btree.NewMemory(), 0)}, nil
}

// keyRange is a set of keys that a transaction depends on: start <= key < end.
// A nil end means there is no upper bound.
type keyRange struct{ start, end []byte }

func (r keyRange) containsAny(sorted [][]byte) bool {
	i, _ := slices.BinarySearchFunc(sorted, r.start, bytes.Compare)
	return i < len(sorted) && (r.end == nil || bytes.Compare(sorted[i], r.end) < 0)
}

// conflicts reports whether a commit after version wrote a key in reads.
// The caller holds db.commit.
func (db *DB) conflicts(version uint64, reads []keyRange) bool {
	for _, record := range db.history {
		if record.version <= version {
			continue
		}
		for _, r := range reads {
			if r.containsAny(record.keys) {
				return true
			}
		}
	}
	return false
}

// remember adds a commit to the history and drops the records that no open
// transaction can conflict with. The caller holds db.commit.
func (db *DB) remember(record commitRecord) {
	oldest := db.pager.OldestReader()
	db.history = slices.DeleteFunc(append(db.history, record), func(r commitRecord) bool {
		return r.version <= oldest
	})
}
