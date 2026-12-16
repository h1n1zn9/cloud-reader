package server

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"cloud-reader/internal/library"
)

func TestAudioHeadAndTiming(t *testing.T) {
	s := &Server{}
	b := library.Book{Type: "audiobook", Source: "gdrive", AudioFiles: []library.ImageRef{{Name: "a.mp3", ID: "file", Size: 123}}}
	w := httptest.NewRecorder()
	s.handleAudioStream(w, httptest.NewRequest("HEAD", "/", nil), b, "0")
	if w.Code != 200 || w.Header().Get("Content-Length") != "123" || w.Header().Get("ETag") == "" {
		t.Fatal(w)
	}
	p := filepath.Join(t.TempDir(), "a.json")
	if err := os.WriteFile(p, []byte("[]"), 0600); err != nil {
		t.Fatal(err)
	}
	b.Source = "local"
	b.AssetFiles = map[string]string{"A.timing.json": p}
	w = httptest.NewRecorder()
	s.handleAudioTiming(w, httptest.NewRequest("HEAD", "/", nil), b, "0")
	if w.Code != 200 || w.Body.Len() != 0 {
		t.Fatal(w)
	}
	r := httptest.NewRequest("GET", "/", nil)
	r.Header.Set("If-None-Match", w.Header().Get("ETag"))
	w = httptest.NewRecorder()
	s.handleAudioTiming(w, r, b, "0")
	if w.Code != 304 {
		t.Fatal(w)
	}
}
