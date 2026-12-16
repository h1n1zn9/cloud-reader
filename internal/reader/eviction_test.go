package reader

import (
	"archive/zip"
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"cloud-reader/internal/library"
)

func TestZipEvictionDuringRead(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("test.jpg")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("page")); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(t.TempDir(), "test.zip")
	if err := os.WriteFile(name, buf.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	cache := NewZipCache(nil)
	defer cache.CloseAll()
	open := func(i int) *CachedArchive {
		a, err := cache.OpenArchive(library.Book{ID: fmt.Sprint(i), Source: "local", SourceID: name})
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	first := open(0)
	for i := 1; i <= maxOpenZips; i++ {
		open(i).Release()
	}
	b, _, err := ReadZipFileBytes(first.Reader.File[0], 32)
	first.Release()
	if err != nil || string(b) != "page" || first.closer != nil {
		t.Fatalf("%q %v", b, err)
	}
}
