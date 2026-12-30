package server

import (
	"cloud-reader/internal/config"
	"cloud-reader/internal/gdrive"
	"cloud-reader/internal/library"
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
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

func TestNilDriveScan(t *testing.T) {
	for _, tc := range []struct {
		folder string
		init   error
		keep   bool
	}{{"root", nil, true}, {"", os.ErrPermission, true}, {"", nil, false}} {
		store, err := library.NewStore(t.TempDir(), t.TempDir(), 5)
		if err != nil {
			t.Fatal(err)
		}
		if err = store.SetBooks([]library.Book{{ID: "drive", Source: "gdrive"}, {ID: "old", Source: "local"}}); err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		if err = os.WriteFile(filepath.Join(dir, "new.txt"), []byte("book"), 0600); err != nil {
			t.Fatal(err)
		}
		s := New(&config.Config{LocalLibraryDir: dir, GDriveFolderID: tc.folder}, nil, store, nil, nil)
		s.SetDriveInitError(tc.init)
		_, err = s.ScanLibrary(context.Background())
		s.bgCancel()
		ids := map[string]bool{}
		for _, b := range store.GetIndex().Books {
			ids[b.ID] = true
		}
		if ids["drive"] != tc.keep || ids["old"] || !ids[library.MakeBookID("local", filepath.Join(dir, "new.txt"))] || (err != nil) != tc.keep || (s.lastErr != "") != tc.keep {
			t.Fatal(tc, ids, err, s.lastErr)
		}
	}
}

// Signal when the waiter evaluates its select on the in-flight call.
type coverWaitContext struct {
	context.Context
	once    sync.Once
	waiting chan struct{}
}

func (c *coverWaitContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.waiting) })
	return c.Context.Done()
}

func TestCoverRetryAndMissing(t *testing.T) {
	store, err := library.NewStore(t.TempDir(), t.TempDir(), 5)
	if err != nil {
		t.Fatal(err)
	}
	s := New(&config.Config{}, nil, store, nil, nil)
	defer s.bgCancel()
	ctx := context.Background()
	b := library.Book{ID: "book", Format: "folder", Source: "gdrive"}
	key := coverKey(b)
	if _, _, err = s.loadAndCacheCover(ctx, b); err != nil || !s.coverMissing(key) {
		t.Fatal(err)
	}
	b.ID = "retry"
	path := filepath.Join(t.TempDir(), "cover.jpg")
	b.ImageFiles = []library.ImageRef{{Name: "cover.jpg", ID: path}}
	key = coverKey(b)
	if _, _, err = s.loadAndCacheCover(ctx, b); err == nil || s.coverMissing(key) {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, []byte("cover"), 0600); err != nil {
		t.Fatal(err)
	}
	b.Source = "local"
	key = coverKey(b)
	call := &coverFlightCall{done: make(chan struct{})}
	s.coverFlight[key] = call
	waiter := &coverWaitContext{Context: ctx, waiting: make(chan struct{})}
	go func() {
		select {
		case <-waiter.waiting:
		case <-s.bgCtx.Done():
			return
		}
		s.coverMu.Lock()
		delete(s.coverFlight, key)
		call.err = context.Canceled
		close(call.done)
		s.coverMu.Unlock()
	}()
	data, _, err := s.loadAndCacheCover(waiter, b)
	if err != nil || len(data) == 0 {
		t.Fatal(err)
	}
}

func TestScanAsyncAndSync(t *testing.T) {
	store, err := library.NewStore(t.TempDir(), t.TempDir(), 5)
	if err != nil {
		t.Fatal(err)
	}
	s := New(&config.Config{LocalLibraryDir: t.TempDir()}, nil, store, nil, nil)
	defer s.bgCancel()
	request := func(path string, status int) map[string]any {
		t.Helper()
		w := httptest.NewRecorder()
		s.handleScan(w, httptest.NewRequest("POST", path, nil))
		var body map[string]any
		if w.Code != status || json.Unmarshal(w.Body.Bytes(), &body) != nil || body["ok"] != true {
			t.Fatal(w.Code, w.Body)
		}
		return body
	}
	if !s.beginScan(false) {
		t.Fatal("unexpected active scan")
	}
	busy := request("/api/scan?async=1", 200)
	if busy["started"] != false || busy["scanning"] != true || s.rescanPending.Load() {
		t.Fatal(busy)
	}
	if _, err := s.runScan(t.Context()); err != nil {
		t.Fatal(err)
	}
	started := request("/api/scan?async=1", 202)
	if started["started"] != true || started["scanning"] != true {
		t.Fatal(started)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		s.scanMu.Lock()
		active := s.scanning
		s.scanMu.Unlock()
		if !active {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("scan did not finish")
		}
		time.Sleep(time.Millisecond)
	}
	if got := request("/api/scan", 200); got["count"] != float64(0) {
		t.Fatal(got)
	}
}
