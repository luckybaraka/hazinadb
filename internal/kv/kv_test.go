package kv

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"testing"
)

func openTest(t *testing.T) *DB {
	t.Helper()
	db, err := Open(filepath.Join(t.TempDir(), "test.db"), Options{NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := db.Check(); err != nil {
			t.Error(err)
		}
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	return db
}

func begin(t *testing.T, db *DB) *Tx {
	t.Helper()
	tx, err := db.Begin(true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tx.Rollback)
	return tx
}

func set(t *testing.T, tx *Tx, key, value string) {
	t.Helper()
	if err := tx.Set([]byte(key), []byte(value)); err != nil {
		t.Fatal(err)
	}
}

func get(t *testing.T, tx *Tx, key string) string {
	t.Helper()
	v, _, err := tx.Get([]byte(key))
	if err != nil {
		t.Fatal(err)
	}
	return string(v)
}

func commit(t *testing.T, tx *Tx, want error) {
	t.Helper()
	if err := tx.Commit(); !errors.Is(err, want) {
		t.Fatalf("Commit = %v, want %v", err, want)
	}
}

func TestTransactionSeesItsOwnWritesOnly(t *testing.T) {
	db := openTest(t)
	a, b := begin(t, db), begin(t, db)
	set(t, a, "k", "a")
	if got := get(t, a, "k"); got != "a" {
		t.Fatalf("own write reads as %q", got)
	}
	if got := get(t, b, "k"); got != "" {
		t.Fatalf("uncommitted write is visible as %q", got)
	}
	commit(t, a, nil)
	if got := get(t, b, "k"); got != "" {
		t.Fatalf("later commit is visible in an older snapshot as %q", got)
	}
	if got := get(t, begin(t, db), "k"); got != "a" {
		t.Fatalf("committed value reads as %q", got)
	}
}

func TestConflicts(t *testing.T) {
	scan := func(start, end string) func(*testing.T, *Tx) {
		return func(t *testing.T, tx *Tx) {
			it := tx.Scan([]byte(start), []byte(end), false)
			for it.Next() {
			}
			if it.Err() != nil {
				t.Fatal(it.Err())
			}
		}
	}
	read := func(key string) func(*testing.T, *Tx) {
		return func(t *testing.T, tx *Tx) { get(t, tx, key) }
	}
	for name, tc := range map[string]struct {
		read  func(*testing.T, *Tx)
		other string // key written by the concurrent transaction
		want  error
	}{
		"read key was changed":          {read("m"), "m", ErrConflict},
		"read absent key was created":   {read("new"), "new", ErrConflict},
		"neighbouring key was changed":  {read("m"), "m0", nil},
		"insert into scanned range":     {scan("a", "f"), "c", ErrConflict},
		"insert at start of range":      {scan("a", "f"), "a", ErrConflict},
		"insert at exclusive range end": {scan("a", "f"), "f", nil},
		"blind write to the same key":   {func(*testing.T, *Tx) {}, "out", nil},
	} {
		t.Run(name, func(t *testing.T) {
			db := openTest(t)
			setup := begin(t, db)
			set(t, setup, "m", "0")
			commit(t, setup, nil)

			tx, other := begin(t, db), begin(t, db)
			tc.read(t, tx)
			set(t, tx, "out", "x")
			set(t, other, tc.other, "y")
			commit(t, other, nil)
			commit(t, tx, tc.want)
		})
	}
}

// Two transactions that each read what the other writes must not both commit.
func TestWriteSkewIsPrevented(t *testing.T) {
	db := openTest(t)
	a, b := begin(t, db), begin(t, db)
	get(t, a, "x")
	set(t, a, "y", "1")
	get(t, b, "y")
	set(t, b, "x", "1")
	commit(t, a, nil)
	commit(t, b, ErrConflict)
}

func TestReadOnlyTransactionNeverConflicts(t *testing.T) {
	db := openTest(t)
	r, err := db.Begin(false)
	if err != nil {
		t.Fatal(err)
	}
	get(t, r, "k")
	if err := r.Set([]byte("k"), nil); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("got %v, want ErrReadOnly", err)
	}
	w := begin(t, db)
	set(t, w, "k", "v")
	commit(t, w, nil)
	commit(t, r, nil)
}

func TestFinishedTransactionIsUnusable(t *testing.T) {
	tx := begin(t, openTest(t))
	it := tx.Scan(nil, nil, false)
	tx.Rollback()
	if _, _, err := tx.Get([]byte("k")); !errors.Is(err, ErrTxDone) {
		t.Errorf("Get: %v", err)
	}
	if err := tx.Set([]byte("k"), nil); !errors.Is(err, ErrTxDone) {
		t.Errorf("Set: %v", err)
	}
	if it.Next() || !errors.Is(it.Err(), ErrTxDone) {
		t.Errorf("Next: %v", it.Err())
	}
	commit(t, tx, ErrTxDone)
}

func TestHistoryIsPruned(t *testing.T) {
	db := openTest(t)
	old := begin(t, db)
	for i := range 10 {
		tx := begin(t, db)
		set(t, tx, "k", fmt.Sprint(i))
		commit(t, tx, nil)
	}
	if len(db.history) != 10 {
		t.Fatalf("history has %d records while an old transaction is open", len(db.history))
	}
	old.Rollback()
	tx := begin(t, db)
	set(t, tx, "k", "last")
	commit(t, tx, nil)
	if len(db.history) != 0 {
		t.Fatalf("history has %d records without open transactions", len(db.history))
	}
}

func TestScanMergesSnapshotAndWrites(t *testing.T) {
	db := openTest(t)
	rng := rand.New(rand.NewPCG(3, 3))
	model := map[string]string{}
	change := func(tx *Tx, n int) {
		for range n {
			k := fmt.Sprintf("%03d", rng.IntN(500))
			if rng.IntN(3) == 0 {
				delete(model, k)
				if err := tx.Delete([]byte(k)); err != nil {
					t.Fatal(err)
				}
			} else {
				model[k] = fmt.Sprint(rng.Int())
				set(t, tx, k, model[k])
			}
		}
	}
	base := begin(t, db)
	change(base, 600)
	commit(t, base, nil)
	tx := begin(t, db)
	change(tx, 300)

	for range 200 {
		var start, end []byte
		if rng.IntN(4) > 0 {
			start = fmt.Appendf(nil, "%03d", rng.IntN(500))
		}
		if rng.IntN(4) > 0 {
			end = fmt.Appendf(nil, "%03d", rng.IntN(500))
		}
		var want []string
		for k := range model {
			if bytes.Compare([]byte(k), start) >= 0 && (end == nil || k < string(end)) {
				want = append(want, k)
			}
		}
		slices.Sort(want)
		for _, reverse := range []bool{false, true} {
			var got []string
			it := tx.Scan(start, end, reverse)
			for it.Next() {
				got = append(got, string(it.Key()))
				if model[string(it.Key())] != string(it.Value()) {
					t.Fatalf("wrong value for %s", it.Key())
				}
			}
			if it.Err() != nil || !slices.Equal(got, want) {
				t.Fatalf("Scan(%q, %q, %v) = %v (%v), want %v", start, end, reverse, got, it.Err(), want)
			}
			slices.Reverse(want)
		}
	}
}

func TestWritesDuringScan(t *testing.T) {
	tx := begin(t, openTest(t))
	set(t, tx, "a", "")
	set(t, tx, "c", "")
	var got []string
	it := tx.Scan(nil, nil, false)
	for it.Next() {
		got = append(got, string(it.Key()))
		if string(it.Key()) == "a" {
			set(t, tx, "b", "")
			if err := tx.Delete([]byte("c")); err != nil {
				t.Fatal(err)
			}
		}
	}
	if !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("got %v, want [a b]", got)
	}
}

func TestLimits(t *testing.T) {
	tx := begin(t, openTest(t))
	if err := tx.Set(make([]byte, MaxKeySize), make([]byte, MaxValueSize)); err != nil {
		t.Fatal(err)
	}
	if err := tx.Set([]byte("k"), make([]byte, MaxValueSize+1)); !errors.Is(err, ErrValueTooLarge) {
		t.Fatalf("got %v, want ErrValueTooLarge", err)
	}
	commit(t, tx, nil)
}

// Concurrent increments must not lose updates.
func TestConcurrentCounters(t *testing.T) {
	db := openTest(t)
	const workers, rounds = 8, 50
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			for done := 0; done < rounds; {
				tx, err := db.Begin(true)
				if err != nil {
					t.Error(err)
					return
				}
				v, _, err := tx.Get([]byte("counter"))
				n, _ := strconv.Atoi(string(v))
				err = errors.Join(err, tx.Set([]byte("counter"), strconv.AppendInt(nil, int64(n+1), 10)))
				if err != nil {
					t.Error(err)
					tx.Rollback()
					return
				}
				switch err := tx.Commit(); {
				case err == nil:
					done++
				case !errors.Is(err, ErrConflict):
					t.Error(err)
					return
				}
			}
		})
	}
	wg.Wait()
	if got := get(t, begin(t, db), "counter"); got != fmt.Sprint(workers*rounds) {
		t.Fatalf("counter is %s, want %d", got, workers*rounds)
	}
}
