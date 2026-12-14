package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"cloud-reader/internal/library"
)

func audioTestHandler(t *testing.T) (http.Handler, library.Book) {
	t.Helper()
	dir := t.TempDir()
	p0 := filepath.Join(dir, "001_序章.m4a")
	p1 := filepath.Join(dir, "v01_c002_啟程.mp3")
	if err := os.WriteFile(p0, []byte("0123456789"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p1, []byte("abcdef"), 0o644); err != nil {
		t.Fatal(err)
	}
	book := library.Book{ID: "book-audio-1", Title: "無職轉生", Type: "audiobook", Format: "audio-folder", Source: "local", SourceID: dir, PageCount: 2,
		AudioFiles: []library.ImageRef{{ID: p0, Name: "001_序章.m4a", Size: 10}, {ID: p1, Name: "v01_c002_啟程.mp3", Size: 6}}}
	books := map[string]library.Book{book.ID: book, "manga1": {ID: "manga1", Type: "manga", Format: "folder", Source: "local"}}
	s := &Server{}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/books/", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		rest := strings.TrimPrefix(r.URL.Path, "/api/books/")
		slash := strings.IndexByte(rest, '/')
		if slash <= 0 {
			http.NotFound(w, r)
			return
		}
		b, ok := books[rest[:slash]]
		if !ok {
			http.NotFound(w, r)
			return
		}
		sub := rest[slash+1:]
		switch {
		case sub == "audio/meta":
			s.handleAudioMeta(w, r, b)
		case strings.HasPrefix(sub, "audio/stream/"):
			s.handleAudioStream(w, r, b, strings.TrimPrefix(sub, "audio/stream/"))
		default:
			http.NotFound(w, r)
		}
	})
	return withGzip(mux), book
}

func audioReq(h http.Handler, method, path string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

var authHdr = map[string]string{"Authorization": "Bearer test-token"}

func TestAudioMeta(t *testing.T) {
	h, book := audioTestHandler(t)
	rec := audioReq(h, "GET", "/api/books/"+book.ID+"/audio/meta", authHdr)
	if rec.Code != 200 {
		t.Fatalf("status %d", rec.Code)
	}
	var got audioMetaResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Tracks) != 2 || got.Tracks[0].Title != "序章" || got.Tracks[0].MIME != "audio/mp4" || got.Tracks[1].Title != "啟程" || got.Tracks[1].MIME != "audio/mpeg" {
		t.Fatalf("tracks %+v", got.Tracks)
	}
}

func TestAudioStreamRange206NoGzip(t *testing.T) {
	h, book := audioTestHandler(t)
	hdr := map[string]string{"Authorization": "Bearer test-token", "Range": "bytes=0-1", "Accept-Encoding": "gzip"}
	rec := audioReq(h, "GET", "/api/books/"+book.ID+"/audio/stream/0", hdr)
	if rec.Code != 206 || rec.Header().Get("Content-Range") != "bytes 0-1/10" || rec.Header().Get("Content-Length") != "2" ||
		rec.Header().Get("Content-Type") != "audio/mp4" || rec.Header().Get("Content-Encoding") != "" || rec.Body.String() != "01" {
		t.Fatalf("code=%d headers=%v body=%q", rec.Code, rec.Header(), rec.Body.String())
	}
}

func TestAudioStreamHEADAnd401And404(t *testing.T) {
	h, book := audioTestHandler(t)
	rec := audioReq(h, "HEAD", "/api/books/"+book.ID+"/audio/stream/0", authHdr)
	if rec.Code != 200 || rec.Body.Len() != 0 || rec.Header().Get("Content-Length") != "10" {
		t.Fatalf("HEAD code=%d len=%d cl=%s", rec.Code, rec.Body.Len(), rec.Header().Get("Content-Length"))
	}
	if rec := audioReq(h, "GET", "/api/books/"+book.ID+"/audio/meta", nil); rec.Code != 401 {
		t.Fatalf("want 401 got %d", rec.Code)
	}
	for _, p := range []string{"/api/books/" + book.ID + "/audio/stream/99", "/api/books/manga1/audio/meta"} {
		if rec := audioReq(h, "GET", p, authHdr); rec.Code != 404 {
			t.Errorf("%s want 404 got %d", p, rec.Code)
		}
	}
}
