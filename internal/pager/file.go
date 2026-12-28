package pager

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// chunkSize is the length of each memory mapping. Mappings are added as the
// file grows and never move, so slices handed to readers stay valid.
const chunkSize = 64 << 20

const pagesPerChunk = chunkSize / PageSize

// ErrLocked reports that another process has the database open.
var ErrLocked = errors.New("pager: database is in use by another process")

// writeFile is the part of os.File used to change the database. Tests replace
// it to record writes and to inject failures.
type writeFile interface {
	WriteAt(p []byte, off int64) (int, error)
	Truncate(size int64) error
	Sync() error
}

// openFile opens and locks the database at path, creating it if needed.
func openFile(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if errors.Is(err, os.ErrNotExist) {
		if err := createFile(path); err != nil {
			return nil, err
		}
		f, err = os.OpenFile(path, os.O_RDWR, 0)
	}
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			err = ErrLocked
		}
		return nil, errors.Join(fmt.Errorf("lock %s: %w", path, err), f.Close())
	}
	return f, nil
}

// createFile writes an empty database to a temporary file and links it into
// place, so a crash never leaves a half-initialised database at path.
func createFile(path string) (err error) {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	defer func() {
		err = errors.Join(err, tmp.Close(), os.Remove(tmp.Name()))
	}()
	if err := writeEmpty(tmp); err != nil {
		return err
	}
	// Link never replaces a file. If another process created the database
	// first, the caller opens that one.
	switch err := os.Link(tmp.Name(), path); {
	case err == nil, errors.Is(err, os.ErrExist):
	default:
		if err := createInPlace(path); err != nil {
			return err
		}
	}
	return syncDir(dir)
}

// createInPlace is used on filesystems without hard links, such as exFAT. A
// crash here can leave an incomplete file, which Open reports as corrupt. It
// holds no data yet and can be deleted.
func createInPlace(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, os.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := errors.Join(writeEmpty(f), f.Close()); err != nil {
		return errors.Join(err, os.Remove(path))
	}
	return nil
}

// writeEmpty writes and syncs the first version of a database: the meta slots
// and one free list page.
func writeEmpty(f *os.File) error {
	m := meta{
		version:   1,
		pageCount: metaSlots + 1,
		free:      freeList{headPage: metaSlots, tailPage: metaSlots},
	}
	image := make([]byte, m.pageCount*PageSize)
	copy(image[m.version%metaSlots*PageSize:], m.encode())
	copy(image[metaSlots*PageSize:], newListPage())
	if _, err := f.Write(image); err != nil {
		return err
	}
	return f.Sync()
}

// syncDir makes a new directory entry durable.
func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}

// mapChunks returns chunks extended so that they cover pageCount pages. The
// input slice is not modified, because open snapshots may share it.
func mapChunks(f *os.File, chunks [][]byte, pageCount uint64) ([][]byte, error) {
	need := int((pageCount + pagesPerChunk - 1) / pagesPerChunk)
	if need <= len(chunks) {
		return chunks, nil
	}
	out := append(make([][]byte, 0, need), chunks...)
	for len(out) < need {
		// Mapping past the end of the file is allowed. Pages there become
		// readable once the file grows to cover them.
		m, err := syscall.Mmap(int(f.Fd()), int64(len(out))*chunkSize, chunkSize,
			syscall.PROT_READ, syscall.MAP_SHARED)
		if err != nil {
			return nil, errors.Join(fmt.Errorf("pager: mmap: %w", err), unmapChunks(out[len(chunks):]))
		}
		out = append(out, m)
	}
	return out, nil
}

func unmapChunks(chunks [][]byte) error {
	var errs []error
	for _, m := range chunks {
		errs = append(errs, syscall.Munmap(m))
	}
	return errors.Join(errs...)
}
