package pager

import (
	"errors"
	"testing"
)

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
	good := meta{version: 1, pageCount: 3}.encode()
	for i := range good {
		bad := append([]byte(nil), good...)
		bad[i] ^= 0x40
		if _, err := decodeMeta(bad); !errors.Is(err, ErrCorrupt) {
			t.Fatalf("change at byte %d was not detected: %v", i, err)
		}
	}
}

func TestLatestMetaSkipsDamagedSlot(t *testing.T) {
	older, newer := meta{version: 6}.encode(), meta{version: 7}.encode()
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
