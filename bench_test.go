package hazinadb_test

import (
	"path/filepath"
	"testing"

	"github.com/luckybaraka/hazinadb"
)

const benchRows = 10_000

func benchTable(b *testing.B) *hazinadb.DB {
	b.Helper()
	db := openTemp(b)
	err := db.Update(func(tx *hazinadb.Tx) error {
		for _, q := range []string{
			"CREATE TABLE t (id INT PRIMARY KEY, grp INT, note TEXT)", "CREATE INDEX by_grp ON t (grp)",
		} {
			if _, err := tx.Exec(q); err != nil {
				return err
			}
		}
		for i := range benchRows {
			if _, err := tx.Exec("INSERT INTO t VALUES (?, ?, 'some short text')", i, i%100); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		b.Fatal(err)
	}
	return db
}

func BenchmarkSelectByPrimaryKey(b *testing.B) {
	db := benchTable(b)
	for i := 0; b.Loop(); i++ {
		exec(b, db, "SELECT note FROM t WHERE id = ?", i*7919%benchRows)
	}
}

func BenchmarkSelectByPrimaryKeyParallel(b *testing.B) {
	db := benchTable(b)
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for i := 0; pb.Next(); i++ {
			if _, err := db.Exec("SELECT note FROM t WHERE id = ?", i*7919%benchRows); err != nil {
				b.Error(err)
			}
		}
	})
}

func BenchmarkSelectByIndex100Rows(b *testing.B) {
	db := benchTable(b)
	for i := 0; b.Loop(); i++ {
		exec(b, db, "SELECT note FROM t WHERE grp = ?", i%100)
	}
}

func BenchmarkFullScan10000Rows(b *testing.B) {
	db := benchTable(b)
	for b.Loop() {
		exec(b, db, "SELECT id FROM t WHERE note = 'none'")
	}
}

// BenchmarkInsertDurable measures one row per transaction with fsync on, so it
// mostly shows the speed of the disk.
func BenchmarkInsertDurable(b *testing.B) {
	db, err := hazinadb.Open(filepath.Join(b.TempDir(), "bench.db"), nil)
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()
	exec(b, db, "CREATE TABLE t (id INT PRIMARY KEY, note TEXT)")
	for i := 0; b.Loop(); i++ {
		exec(b, db, "INSERT INTO t VALUES (?, 'some short text')", i)
	}
}

func BenchmarkInsertBatch1000(b *testing.B) {
	db := openTemp(b)
	exec(b, db, "CREATE TABLE t (id INT PRIMARY KEY, note TEXT)")
	id := 0
	for b.Loop() {
		err := db.Update(func(tx *hazinadb.Tx) error {
			for range 1000 {
				if _, err := tx.Exec("INSERT INTO t VALUES (?, 'some short text')", id); err != nil {
					return err
				}
				id++
			}
			return nil
		})
		if err != nil {
			b.Fatal(err)
		}
	}
}
