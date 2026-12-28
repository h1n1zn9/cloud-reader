package server

import (
	"cloud-reader/internal/library"
	"cloud-reader/internal/reader"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

func TestCoverLimits(t *testing.T) {
	s := new(Server)
	s.missing.Store("a", time.Now().Add(time.Minute))
	if !s.coverMissing("a") {
		t.Fatal("negative cache miss")
	}
	s.missing.Store("a", time.Now().Add(-time.Minute))
	if s.coverMissing("a") {
		t.Fatal("stale cache")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	coverThumbSem <- struct{}{}
	defer func() { <-coverThumbSem }()
	if _, _, err := s.fetchCover(ctx, library.Book{}, ""); err != context.Canceled {
		t.Fatal(err)
	}
	path := t.TempDir() + "/large.jpg"
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(path, 10<<20+1); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.readImageRefBytes(context.Background(), "local", library.ImageRef{ID: path}); !errors.Is(err, reader.ErrTooLarge) {
		t.Fatal(err)
	}
}

func TestExpensiveRequestCanceled(t *testing.T) {
	for i := 0; i < cap(expensiveSlots); i++ {
		expensiveSlots <- struct{}{}
		defer func() { <-expensiveSlots }()
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	w := httptest.NewRecorder()
	limitExpensive(func(http.ResponseWriter, *http.Request) { t.Fatal("ran canceled handler") })(w, httptest.NewRequest("GET", "/", nil).WithContext(ctx))
	if w.Code != 503 {
		t.Fatal(w.Code)
	}
}
