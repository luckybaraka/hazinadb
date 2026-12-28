package kv

import (
	"slices"

	"github.com/luckybaraka/hazinadb/internal/btree"
	"github.com/luckybaraka/hazinadb/internal/pager"
)

// Tx is a transaction. It must not be used by several goroutines at once.
type Tx struct {
	db       *DB
	snap     *pager.Snapshot
	writable bool
	done     bool

	writes *btree.Tree // buffered changes, each value prefixed with an op byte
	reads  []keyRange  // recorded for writable transactions only
}

// Op bytes in front of buffered values.
const (
	opDelete = 0
	opSet    = 1
)

// Get returns a copy of the value stored under key.
func (tx *Tx) Get(key []byte) ([]byte, bool, error) {
	if tx.done {
		return nil, false, ErrTxDone
	}
	if v, found, err := tx.writes.Get(key); err != nil || found {
		if err != nil || v[0] == opDelete {
			return nil, false, err
		}
		return slices.Clone(v[1:]), true, nil
	}
	tx.dependOn(slices.Clone(key), append(slices.Clone(key), 0))
	v, found, err := btree.Get(tx.snap, tx.snap.Root(), key)
	return slices.Clone(v), found, err
}

func (tx *Tx) dependOn(start, end []byte) {
	if tx.writable {
		tx.reads = append(tx.reads, keyRange{start, end})
	}
}

// Set stores value under key.
func (tx *Tx) Set(key, value []byte) error {
	if len(value) > MaxValueSize {
		return ErrValueTooLarge
	}
	return tx.buffer(key, append([]byte{opSet}, value...))
}

// Delete removes key. Deleting an absent key is not an error.
func (tx *Tx) Delete(key []byte) error {
	return tx.buffer(key, []byte{opDelete})
}

func (tx *Tx) buffer(key, value []byte) error {
	switch {
	case tx.done:
		return ErrTxDone
	case !tx.writable:
		return ErrReadOnly
	}
	return tx.writes.Set(key, value)
}

// Rollback discards the transaction. It has no effect after Commit.
func (tx *Tx) Rollback() {
	if !tx.done {
		tx.done = true
		tx.snap.Release()
	}
}

// Commit makes the writes durable and visible to new transactions. The
// transaction is finished afterwards even if Commit fails. ErrConflict means
// nothing was written and the caller may run the whole transaction again.
func (tx *Tx) Commit() error {
	if tx.done {
		return ErrTxDone
	}
	defer tx.Rollback()
	if tx.writes.Root() == 0 {
		// Everything was read from one snapshot, so there is nothing to check.
		return nil
	}

	db := tx.db
	db.commit.Lock()
	defer db.commit.Unlock()
	if db.conflicts(tx.snap.Version(), tx.reads) {
		return ErrConflict
	}
	w, err := db.pager.Begin()
	if err != nil {
		return err
	}
	defer w.Rollback()
	keys, root, err := tx.apply(w)
	if err != nil {
		return err
	}
	version, err := w.Commit(root)
	if err != nil {
		return err
	}
	tx.Rollback() // Release the snapshot before looking for the oldest reader.
	db.remember(commitRecord{version, keys})
	return nil
}

// apply replays the buffered writes on the current version of the tree.
func (tx *Tx) apply(w *pager.Writer) (keys [][]byte, root uint64, err error) {
	tree := btree.New(w, w.Root())
	c := tx.writes.Cursor()
	for err = c.SeekGE(nil); err == nil && c.Valid(); err = c.Next() {
		keys = append(keys, slices.Clone(c.Key()))
		if v := c.Value(); v[0] == opSet {
			err = tree.Set(c.Key(), v[1:])
		} else {
			_, err = tree.Delete(c.Key())
		}
		if err != nil {
			return nil, 0, err
		}
	}
	return keys, tree.Root(), err
}
