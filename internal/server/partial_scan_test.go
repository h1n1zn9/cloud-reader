package server

import (
	"cloud-reader/internal/config"
	"cloud-reader/internal/gdrive"
	"cloud-reader/internal/library"
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestScanRetainsUnavailableDrive(t *testing.T) {
	dir := t.TempDir()
	store, err := library.NewStore(t.TempDir(), t.TempDir(), 5)
	if err != nil {
		t.Fatal(err)
	}
	if err = store.SetBooks([]library.Book{{Source: "gdrive", ID: "keep"}, {Source: "local", ID: "remove"}}); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "new.txt"), []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	s := New(&config.Config{GDriveFolderID: "root", LocalLibraryDir: dir}, &gdrive.Client{}, store, nil, nil)
	defer s.bgCancel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	n, err := s.ScanLibrary(ctx)
	if err == nil || s.lastErr == "" || n != 2 {
		t.Fatal(n, err)
	}
	ids := map[string]bool{}
	for _, b := range store.GetIndex().Books {
		ids[b.ID] = true
	}
	if !ids["keep"] || !ids[library.MakeBookID("local", filepath.Join(dir, "new.txt"))] {
		t.Fatal(ids)
	}
}
func TestOversizedCoverNotCached(t *testing.T) {
	store, err := library.NewStore(t.TempDir(), t.TempDir(), 5)
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.CreateTemp(t.TempDir(), "cover")
	if err != nil {
		t.Fatal(err)
	}
	err = f.Truncate((10 << 20) + 1)
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	s := New(&config.Config{}, nil, store, nil, nil)
	defer s.bgCancel()
	b := library.Book{ID: "big", Source: "local", Format: "folder", ImageFiles: []library.ImageRef{{Name: "cover.jpg", ID: f.Name()}}}
	w := httptest.NewRecorder()
	s.serveCover(w, httptest.NewRequest("GET", "/", nil), b)
	if w.Code != 413 {
		t.Fatal(w.Code)
	}
	if _, _, ok := store.ReadCoverCache(coverKey(b)); ok {
		t.Fatal("cached oversized cover")
	}
}
