package reader

import (
	"archive/zip"
	"context"
	"strings"
	"testing"
)

func TestZipLimits(t *testing.T) {
	if _, err := newCachedArchive("", &zip.Reader{File: make([]*zip.File, maxZipEntries+1)}, nil); err == nil || !strings.Contains(err.Error(), "10000") {
		t.Fatal(err)
	}
	f := &zip.File{}
	f.UncompressedSize64 = maxZipEntryBytes + 1
	if _, err := (&CachedArchive{}).openEntry(context.Background(), f); err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatal(err)
	}
	e := checkedEntry{left: f.UncompressedSize64}
	if _, err := e.Read(make([]byte, 1)); err == nil {
		t.Fatal("oversized stream")
	}
	e = checkedEntry{left: 1, src: strings.NewReader("ab")}
	buf := make([]byte, 4)
	if n, _ := e.Read(buf); n != 1 {
		t.Fatal(n)
	}
	if n, err := e.Read(buf); n != 0 || err != zip.ErrFormat {
		t.Fatal(n, err)
	}
}
