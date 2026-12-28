package kv

import (
	"bytes"
	"slices"

	"github.com/luckybaraka/hazinadb/internal/btree"
)

// Iterator walks a key range in order, merging the snapshot with the writes of
// the transaction. Writes made during the walk are seen if they are ahead of
// the current position.
//
//	it := tx.Scan(start, end, false)
//	for it.Next() {
//		use(it.Key(), it.Value())
//	}
//	if err := it.Err(); err != nil { ... }
type Iterator struct {
	tx      *Tx
	start   []byte
	end     []byte
	reverse bool

	base        *btree.Cursor // over the snapshot
	basePending bool          // base is on a key that was not returned yet
	started     bool
	key, value  []byte
	err         error
}

// Scan returns an iterator over start <= key < end. A nil start or end leaves
// that side open. With reverse set, keys come in descending order.
func (tx *Tx) Scan(start, end []byte, reverse bool) *Iterator {
	it := &Iterator{
		tx: tx, start: slices.Clone(start), end: slices.Clone(end), reverse: reverse,
		base: btree.NewCursor(tx.snap, tx.snap.Root()),
	}
	// The whole range counts as read even if the caller stops early. That can
	// cause an unnecessary conflict but never misses a real one.
	tx.dependOn(it.start, it.end)
	return it
}

// Key returns the current key. It is valid until the next call to Next.
func (it *Iterator) Key() []byte { return it.key }

// Value returns the current value. It is valid until the next call to Next.
func (it *Iterator) Value() []byte { return it.value }

// Err returns the error that ended the iteration, if any.
func (it *Iterator) Err() error { return it.err }

// Next moves to the next key and reports whether there is one.
func (it *Iterator) Next() bool {
	for it.err == nil {
		if it.tx.done {
			it.err = ErrTxDone
			break
		}
		found, deleted, err := it.advance()
		if err != nil {
			it.err = err
			break
		}
		if !found {
			return false
		}
		if !deleted {
			return true
		}
	}
	return false
}

// advance moves to the next key in either source. A buffered write hides the
// snapshot's value for the same key.
func (it *Iterator) advance() (found, deleted bool, err error) {
	if !it.basePending {
		if err := it.move(it.base, !it.started); err != nil {
			return false, false, err
		}
		it.basePending = true
	}
	// The write buffer may have changed since the last call, so its position
	// is found again from the last key.
	buffered := it.tx.writes.Cursor()
	if err := it.move(buffered, true); err != nil {
		return false, false, err
	}
	it.started = true

	inBase, inBuffer := it.inRange(it.base), it.inRange(buffered)
	order := 0
	switch {
	case !inBase && !inBuffer:
		return false, false, nil
	case !inBuffer:
		order = -1
	case !inBase:
		order = 1
	default:
		order = bytes.Compare(it.base.Key(), buffered.Key())
		if it.reverse {
			order = -order
		}
	}
	if order <= 0 {
		it.basePending = false
	}
	if order < 0 {
		it.key = append(it.key[:0], it.base.Key()...)
		it.value = append(it.value[:0], it.base.Value()...)
		return true, false, nil
	}
	it.key = append(it.key[:0], buffered.Key()...)
	it.value = append(it.value[:0], buffered.Value()[1:]...)
	return true, buffered.Value()[0] == opDelete, nil
}

// move steps the cursor, or positions it just past the last returned key when
// seek is set.
func (it *Iterator) move(c *btree.Cursor, seek bool) error {
	if !seek {
		if !c.Valid() {
			return nil
		}
		if it.reverse {
			return c.Prev()
		}
		return c.Next()
	}
	if it.reverse {
		bound := it.end
		if it.started {
			bound = it.key
		}
		if err := c.SeekLE(bound); err != nil || !c.Valid() {
			return err
		}
		if bound != nil && bytes.Equal(c.Key(), bound) {
			return c.Prev()
		}
		return nil
	}
	if !it.started {
		return c.SeekGE(it.start)
	}
	if err := c.SeekGE(it.key); err != nil || !c.Valid() {
		return err
	}
	if bytes.Equal(c.Key(), it.key) {
		return c.Next()
	}
	return nil
}

func (it *Iterator) inRange(c *btree.Cursor) bool {
	return c.Valid() &&
		bytes.Compare(c.Key(), it.start) >= 0 &&
		(it.end == nil || bytes.Compare(c.Key(), it.end) < 0)
}
