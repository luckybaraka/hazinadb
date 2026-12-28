package pager

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/luckybaraka/hazinadb/internal/btree"
)

func openTest(t *testing.T, path string) *Pager {
	t.Helper()
	p, err := Open(path, Options{NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := p.Close(); err != nil && !errors.Is(err, ErrClosed) {
			t.Error(err)
		}
	})
	return p
}

// update applies fn to the tree in one commit.
func update(p *Pager, fn func(*btree.Tree) error) error {
	w, err := p.Begin()
	if err != nil {
		return err
	}
	defer w.Rollback()
	tree := btree.New(w, w.Root())
	if err := fn(tree); err != nil {
		return err
	}
	_, err = w.Commit(tree.Root())
	return err
}

func setRange(from, to int, value string) func(*btree.Tree) error {
	return func(tree *btree.Tree) error {
		for i := from; i < to; i++ {
			if err := tree.Set(fmt.Appendf(nil, "%06d", i), []byte(value)); err != nil {
				return err
			}
		}
		return nil
	}
}

func mustUpdate(t *testing.T, p *Pager, fn func(*btree.Tree) error) {
	t.Helper()
	if err := update(p, fn); err != nil {
		t.Fatal(err)
	}
}

func mustCheck(t *testing.T, p *Pager) Usage {
	t.Helper()
	s, err := p.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Release()
	use, err := s.Check()
	if err != nil {
		t.Fatal(err)
	}
	return use
}

func get(t *testing.T, s *Snapshot, key string) string {
	t.Helper()
	v, _, err := btree.Get(s, s.Root(), []byte(key))
	if err != nil {
		t.Fatal(err)
	}
	return string(v)
}

func TestDataSurvivesReopen(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "test.db")
	p := openTest(t, path)
	mustUpdate(t, p, setRange(0, 5000, "v1"))
	mustUpdate(t, p, setRange(1000, 2000, "v2"))
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	p = openTest(t, path)
	mustCheck(t, p)
	s, err := p.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Release()
	if a, b := get(t, s, "000999"), get(t, s, "001000"); a != "v1" || b != "v2" {
		t.Fatalf("got %q and %q, want v1 and v2", a, b)
	}
}

func TestSnapshotIsStableWhilePagesAreRecycled(t *testing.T) {
	t.Parallel()
	p := openTest(t, filepath.Join(t.TempDir(), "test.db"))
	mustUpdate(t, p, setRange(0, 300, "old"))
	s, err := p.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	for range 50 {
		mustUpdate(t, p, setRange(0, 300, "new"))
	}
	for i := range 300 {
		if v := get(t, s, fmt.Sprintf("%06d", i)); v != "old" {
			t.Fatalf("snapshot changed: key %d is %q", i, v)
		}
	}
	s.Release()
	s.Release() // A second release must not unpin another reader.
	mustCheck(t, p)
}

func TestFileStopsGrowingWhenPagesAreReused(t *testing.T) {
	t.Parallel()
	value := string(make([]byte, 1000))
	p := openTest(t, filepath.Join(t.TempDir(), "test.db"))
	mustUpdate(t, p, setRange(0, 600, value))
	for range 10 {
		mustUpdate(t, p, setRange(0, 600, value))
	}
	// The workload must be large enough to use up whole free list pages.
	before := mustCheck(t, p).Total
	for range 30 {
		mustUpdate(t, p, setRange(0, 600, value))
	}
	if after := mustCheck(t, p).Total; after > before+before/10 {
		t.Fatalf("file grew from %d to %d pages under a constant workload", before, after)
	}
}

func TestRollbackLeavesNoTrace(t *testing.T) {
	t.Parallel()
	p := openTest(t, filepath.Join(t.TempDir(), "test.db"))
	mustUpdate(t, p, setRange(0, 100, "keep"))
	before := mustCheck(t, p)
	wantErr := errors.New("stop")
	err := update(p, func(tree *btree.Tree) error {
		if err := setRange(0, 5000, "discard")(tree); err != nil {
			return err
		}
		return wantErr
	})
	if !errors.Is(err, wantErr) {
		t.Fatal(err)
	}
	if after := mustCheck(t, p); after != before {
		t.Fatalf("usage changed from %+v to %+v", before, after)
	}
}

func TestSecondOpenIsRejected(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "test.db")
	openTest(t, path)
	if _, err := Open(path, Options{}); !errors.Is(err, ErrLocked) {
		t.Fatalf("got %v, want ErrLocked", err)
	}
}

func TestCloseWaitsForReaders(t *testing.T) {
	t.Parallel()
	p := openTest(t, filepath.Join(t.TempDir(), "test.db"))
	s, err := p.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Close(); !errors.Is(err, ErrBusy) {
		t.Fatalf("got %v, want ErrBusy", err)
	}
	s.Release()
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Begin(); !errors.Is(err, ErrClosed) {
		t.Fatalf("got %v, want ErrClosed", err)
	}
}

func TestDamagedPageIsReported(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "test.db")
	p := openTest(t, path)
	mustUpdate(t, p, setRange(0, 10, "value"))
	s, _ := p.Snapshot()
	root := s.Root()
	s.Release()
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}

	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt([]byte{0xff}, int64(root*PageSize)+100); err != nil {
		t.Fatal(err)
	}
	f.Close()

	p = openTest(t, path)
	s, err = p.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Release()
	if _, _, err := btree.Get(s, s.Root(), []byte("000001")); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("got %v, want ErrCorrupt", err)
	}
}

func TestOpenRejectsOtherFiles(t *testing.T) {
	t.Parallel()
	for name, data := range map[string][]byte{
		"empty": nil, "text": []byte("hello"), "zeros": make([]byte, 5*PageSize),
	} {
		path := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Open(path, Options{}); !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s: got %v, want ErrCorrupt", name, err)
		}
	}
}

func TestCreateInPlace(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "test.db")
	if err := createInPlace(path); err != nil {
		t.Fatal(err)
	}
	p := openTest(t, path)
	mustUpdate(t, p, setRange(0, 10, "value"))
	if err := createInPlace(path); err != nil {
		t.Fatal(err)
	}
	if use := mustCheck(t, p); use.Tree == 0 {
		t.Fatal("creating an existing database replaced its contents")
	}
}

func TestDamagedFreeListEntryStopsWrites(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "test.db")
	p := openTest(t, path)
	for range 5 {
		mustUpdate(t, p, setRange(0, 10, "value"))
	}
	free := p.current.meta.free
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	at := int64(free.headPage*PageSize + listHeader + free.headSeq%listCapacity*listEntrySize)
	if _, err := f.WriteAt([]byte{0xee}, at); err != nil {
		t.Fatal(err)
	}
	f.Close()

	p = openTest(t, path)
	if err := update(p, setRange(0, 10, "new")); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("got %v, want ErrCorrupt", err)
	}
}
