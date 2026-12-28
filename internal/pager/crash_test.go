package pager

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/luckybaraka/hazinadb/internal/btree"
)

// operation is one recorded change to the file.
type operation struct {
	kind string // "write", "truncate" or "sync"
	off  int64
	data []byte
}

// recorder passes operations to the real file and keeps a log of them.
type recorder struct {
	file *os.File
	log  []operation
}

func (r *recorder) WriteAt(p []byte, off int64) (int, error) {
	r.log = append(r.log, operation{"write", off, append([]byte(nil), p...)})
	return r.file.WriteAt(p, off)
}

func (r *recorder) Truncate(size int64) error {
	r.log = append(r.log, operation{"truncate", size, nil})
	return r.file.Truncate(size)
}

func (r *recorder) Sync() error {
	r.log = append(r.log, operation{"sync", 0, nil})
	return nil
}

func apply(image []byte, op operation) []byte {
	end := op.off + int64(len(op.data))
	if grow := end - int64(len(image)); grow > 0 {
		image = append(image, make([]byte, grow)...)
	}
	copy(image[op.off:], op.data)
	return image
}

// TestCrashAtEveryOperation cuts the power after each file operation. Synced
// operations survive. Each unsynced one is kept, lost, or torn at random. The
// database must open to a complete version, and never to one older than the
// last commit that returned.
func TestCrashAtEveryOperation(t *testing.T) {
	t.Parallel()
	const commits = 25
	dir := t.TempDir()
	path := filepath.Join(dir, "live.db")
	p, err := Open(path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	base, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	rec := &recorder{file: p.file}
	p.out = rec

	// Every commit rewrites the "commit" key and a varying set of others, so
	// the workload both grows the file and recycles pages.
	rng := rand.New(rand.NewPCG(42, 0))
	contents := []map[string]string{{}}
	durable := []int{0} // log length at which each commit had returned
	for c := 1; c <= commits; c++ {
		state := map[string]string{}
		for k, v := range contents[c-1] {
			state[k] = v
		}
		mustUpdate(t, p, func(tree *btree.Tree) error {
			state["commit"] = fmt.Sprint(c)
			if err := tree.Set([]byte("commit"), []byte(state["commit"])); err != nil {
				return err
			}
			for range 40 {
				k, v := fmt.Sprintf("%04d", rng.IntN(400)), fmt.Sprintf("%d-%0200d", c, 0)
				if rng.IntN(3) == 0 {
					delete(state, k)
					if _, err := tree.Delete([]byte(k)); err != nil {
						return err
					}
					continue
				}
				state[k] = v
				if err := tree.Set([]byte(k), []byte(v)); err != nil {
					return err
				}
			}
			return nil
		})
		contents = append(contents, state)
		durable = append(durable, len(rec.log))
	}

	for round := range uint64(4) {
		t.Run(fmt.Sprint(round), func(t *testing.T) {
			t.Parallel()
			replayCrashes(t, rand.New(rand.NewPCG(round, 1)), base, rec.log, durable, contents)
		})
	}
}

// replayCrashes builds and verifies one possible disk image per crash point.
func replayCrashes(t *testing.T, rng *rand.Rand, base []byte, log []operation, durable []int, contents []map[string]string) {
	path := filepath.Join(t.TempDir(), "crashed.db")
	synced, syncedAt := append([]byte(nil), base...), 0
	oldest := 0
	for cut := 0; cut <= len(log); cut++ {
		if cut > 0 && log[cut-1].kind == "sync" {
			for _, op := range log[syncedAt:cut] {
				synced = apply(synced, op)
			}
			syncedAt = cut
		}
		for oldest+1 < len(durable) && durable[oldest+1] <= cut {
			oldest++
		}
		image := append([]byte(nil), synced...)
		for _, op := range log[syncedAt:cut] {
			switch rng.IntN(3) {
			case 0: // lost
			case 1:
				image = apply(image, op)
			case 2: // torn: only a prefix reached the disk
				if len(op.data) > 0 {
					op.data = op.data[:rng.IntN(len(op.data))]
				}
				image = apply(image, op)
			}
		}
		if err := os.WriteFile(path, image, 0o600); err != nil {
			t.Fatal(err)
		}
		verifyCrashed(t, path, cut, oldest, contents)
		// Reusing the file by truncating it would make ext4 flush it each time.
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
}

func verifyCrashed(t *testing.T, path string, cut, oldest int, contents []map[string]string) {
	t.Helper()
	p, err := Open(path, Options{NoSync: true})
	if err != nil {
		t.Fatalf("crash after operation %d: %v", cut, err)
	}
	defer p.Close()
	mustCheck(t, p)
	s, err := p.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Release()
	commit := 0
	if v := get(t, s, "commit"); v != "" {
		if commit, err = strconv.Atoi(v); err != nil {
			t.Fatal(err)
		}
	}
	if commit < oldest || commit > oldest+1 {
		t.Fatalf("crash after operation %d: recovered commit %d, want %d or %d", cut, commit, oldest, oldest+1)
	}
	count := 0
	c := btree.NewCursor(s, s.Root())
	for err = c.SeekGE(nil); err == nil && c.Valid(); err = c.Next() {
		if contents[commit][string(c.Key())] != string(c.Value()) {
			t.Fatalf("crash after operation %d: key %s has the wrong value", cut, c.Key())
		}
		count++
	}
	if err != nil || count != len(contents[commit]) {
		t.Fatalf("crash after operation %d: %d keys, want %d, err %v", cut, count, len(contents[commit]), err)
	}
}

// failing returns an error from the nth operation onwards.
type failing struct {
	writeFile
	remaining int
}

var errDisk = errors.New("disk error")

func (f *failing) step() error {
	if f.remaining == 0 {
		return errDisk
	}
	f.remaining--
	return nil
}

func (f *failing) WriteAt(p []byte, off int64) (int, error) {
	if err := f.step(); err != nil {
		return 0, err
	}
	return f.writeFile.WriteAt(p, off)
}

func (f *failing) Sync() error {
	if err := f.step(); err != nil {
		return err
	}
	return f.writeFile.Sync()
}

func TestFailedCommitStopsWritesButNotReads(t *testing.T) {
	t.Parallel()
	for n := range 5 {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "test.db")
			p, err := Open(path, Options{})
			if err != nil {
				t.Fatal(err)
			}
			mustUpdate(t, p, setRange(0, 10, "old"))
			p.out = &failing{p.file, n}
			if err := update(p, setRange(0, 10, "new")); !errors.Is(err, errDisk) {
				t.Fatalf("got %v, want the disk error", err)
			}
			p.out = p.file
			if err := update(p, setRange(0, 10, "new")); !errors.Is(err, ErrFailed) {
				t.Fatalf("got %v, want ErrFailed", err)
			}
			s, err := p.Snapshot()
			if err != nil {
				t.Fatal(err)
			}
			if v := get(t, s, "000003"); v != "old" {
				t.Fatalf("read %q after a failed commit, want old", v)
			}
			s.Release()
			if err := p.Close(); err != nil {
				t.Fatal(err)
			}
			mustCheck(t, openTest(t, path))
		})
	}
}
