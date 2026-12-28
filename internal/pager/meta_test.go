package pager

import (
	"errors"
	"math"
	"testing"
)

func validMeta(version uint64) meta {
	return meta{version: version, root: 3, pageCount: 4, free: freeList{headPage: 2, tailPage: 2}}
}

func TestMetaRejectsImpossibleValues(t *testing.T) {
	for name, change := range map[string]func(*meta){
		"version zero":       func(m *meta) { m.version = 0 },
		"version at maximum": func(m *meta) { m.version = math.MaxUint64 },
		"root in meta slot":  func(m *meta) { m.root = 1 },
		"root past the end":  func(m *meta) { m.root = 4 },
		"no free list":       func(m *meta) { m.free.headPage = 0 },
		"tail before head":   func(m *meta) { m.free.headSeq = 1 },
	} {
		m := validMeta(1)
		change(&m)
		if _, err := decodeMeta(m.encode()); !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s: got %v, want ErrCorrupt", name, err)
		}
	}
}

func TestMetaRoundTrip(t *testing.T) {
	in := meta{version: 9, root: 4, pageCount: 100, free: freeList{2, 10, 3, 400}}
	buf := in.encode()
	if len(buf) != metaSize {
		t.Fatalf("encoded size %d, want %d", len(buf), metaSize)
	}
	out, err := decodeMeta(buf)
	if err != nil || out != in {
		t.Fatalf("decodeMeta = %+v, %v; want %+v", out, err, in)
	}
}

func TestMetaDetectsEverySingleByteChange(t *testing.T) {
	good := validMeta(1).encode()
	for i := range good {
		bad := append([]byte(nil), good...)
		bad[i] ^= 0x40
		if _, err := decodeMeta(bad); !errors.Is(err, ErrCorrupt) {
			t.Fatalf("change at byte %d was not detected: %v", i, err)
		}
	}
}

func TestLatestMetaSkipsDamagedSlot(t *testing.T) {
	older, newer := validMeta(6).encode(), validMeta(7).encode()
	if m, err := latestMeta([2][]byte{older, newer}); err != nil || m.version != 7 {
		t.Fatalf("got version %d, %v; want 7", m.version, err)
	}
	newer[40]++
	if m, err := latestMeta([2][]byte{older, newer}); err != nil || m.version != 6 {
		t.Fatalf("got version %d, %v; want 6", m.version, err)
	}
	older[0] = 0
	if _, err := latestMeta([2][]byte{older, newer}); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("got %v, want ErrCorrupt", err)
	}
}
