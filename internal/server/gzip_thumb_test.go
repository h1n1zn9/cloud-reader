package server

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"cloud-reader/internal/config"
	"cloud-reader/internal/library"
)

func TestGzipMiddlewareCompressesJSONAndSkipsImages(t *testing.T) {
	payload := strings.Repeat(`{"hello":"world","title":"CloudReader v2"}`, 40)
	h := withGzip(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/img" {
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write([]byte("fake-jpeg-bytes"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(payload))
	}))

	// 1. JSON with Accept-Encoding: gzip should be compressed cleanly
	req := httptest.NewRequest(http.MethodGet, "/api/test", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("expected gzip header, got %q", rec.Header().Get("Content-Encoding"))
	}
	if rec.Body.Len() >= len(payload)/2 {
		t.Fatalf("expected strong compression, raw=%d gz=%d", len(payload), rec.Body.Len())
	}
	gr, err := gzip.NewReader(rec.Body)
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	plain, _ := io.ReadAll(gr)
	gr.Close()
	if string(plain) != payload {
		t.Fatalf("decompressed mismatch")
	}

	// 2. Image must NOT be gzipped
	reqImg := httptest.NewRequest(http.MethodGet, "/img", nil)
	reqImg.Header.Set("Accept-Encoding", "gzip")
	recImg := httptest.NewRecorder()
	h.ServeHTTP(recImg, reqImg)
	if recImg.Header().Get("Content-Encoding") != "" {
		t.Fatalf("image should not be gzipped")
	}
}

func TestMakeCoverThumbnailShrinksLargeJPEG(t *testing.T) {
	// Generate a 1000x1400 noisy JPEG (> 60KB)
	img := image.NewRGBA(image.Rect(0, 0, 1000, 1400))
	for y := 0; y < 1400; y++ {
		for x := 0; x < 1000; x++ {
			img.SetRGBA(x, y, color.RGBA{R: uint8((x * 7) ^ y), G: uint8((y * 3) ^ x), B: uint8((x + y) % 251), A: 255})
		}
	}
	var raw bytes.Buffer
	if err := jpeg.Encode(&raw, img, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatalf("encode src jpeg: %v", err)
	}
	thumb, ct := makeCoverThumbnail(raw.Bytes(), "image/jpeg")
	if ct != "image/jpeg" {
		t.Fatalf("unexpected ct: %s", ct)
	}
	if len(thumb) >= len(raw.Bytes())/2 {
		t.Fatalf("expected thumbnail significantly smaller: raw=%d thumb=%d", raw.Len(), len(thumb))
	}
	dec, _, err := image.Decode(bytes.NewReader(thumb))
	if err != nil {
		t.Fatalf("decode thumb: %v", err)
	}
	if dec.Bounds().Dx() != 360 {
		t.Fatalf("expected width 360, got %d", dec.Bounds().Dx())
	}
}

func TestEmbeddedStaticServerPreGzipAndETag304(t *testing.T) {
	webSub, err := webFiles.ReadFile("web/app.js")
	if err != nil || len(webSub) == 0 {
		t.Fatalf("embedded app.js missing: %v", err)
	}
	sub, err := fsSubWeb()
	if err != nil {
		t.Fatal(err)
	}
	srv := newEmbeddedStaticServer(sub)

	// First request with gzip -> should return pre-compressed gzip + ETag
	req1 := httptest.NewRequest(http.MethodGet, "/app.js?v=19", nil)
	req1.Header.Set("Accept-Encoding", "gzip")
	rec1 := httptest.NewRecorder()
	srv.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec1.Code)
	}
	if rec1.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("expected pre-gzip encoding, got %q", rec1.Header().Get("Content-Encoding"))
	}
	etag := rec1.Header().Get("ETag")
	if etag == "" {
		t.Fatalf("expected non-empty ETag")
	}

	// Second request with If-None-Match -> 304 Not Modified with 0 body bytes
	req2 := httptest.NewRequest(http.MethodGet, "/app.js?v=19", nil)
	req2.Header.Set("Accept-Encoding", "gzip")
	req2.Header.Set("If-None-Match", etag)
	rec2 := httptest.NewRecorder()
	srv.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusNotModified {
		t.Fatalf("expected 304 Not Modified, got %d", rec2.Code)
	}
	if rec2.Body.Len() != 0 {
		t.Fatalf("expected 0 body bytes on 304, got %d", rec2.Body.Len())
	}
}

func TestBootstrapAndOneRTTNovelOpen(t *testing.T) {
	tmp := t.TempDir()
	// Create synthetic EPUB
	epubPath := filepath.Join(tmp, "fast_open.epub")
	{
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		files := map[string]string{
			"META-INF/container.xml": `<?xml version="1.0"?><container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles></container>`,
			"OEBPS/content.opf":      `<?xml version="1.0" encoding="utf-8"?><package xmlns="http://www.idpf.org/opf" version="3.0"><metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>極速測試小說</dc:title></metadata><manifest><item id="ncx" href="toc.ncx" media-type="application/x-dtbncx+xml"/><item id="ch1" href="Text/ch1.xhtml" media-type="application/xhtml+xml"/><item id="ch2" href="Text/ch2.xhtml" media-type="application/xhtml+xml"/></manifest><spine toc="ncx"><itemref idref="ch1"/><itemref idref="ch2"/></spine></package>`,
			"OEBPS/toc.ncx":          `<?xml version="1.0"?><ncx><navMap><navPoint id="p1"><navLabel><text>第一章</text></navLabel><content src="Text/ch1.xhtml"/></navPoint><navPoint id="p2"><navLabel><text>第二章</text></navLabel><content src="Text/ch2.xhtml"/></navPoint></navMap></ncx>`,
			"OEBPS/Text/ch1.xhtml":   `<html><body><p>第一章內容</p></body></html>`,
			"OEBPS/Text/ch2.xhtml":   `<html><body><p>第二章內容</p></body></html>`,
		}
		for name, body := range files {
			w, _ := zw.Create(name)
			_, _ = w.Write([]byte(body))
		}
		_ = zw.Close()
		if err := os.WriteFile(epubPath, buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	store, err := library.NewStore(tmp, filepath.Join(tmp, "cache"), 64)
	if err != nil {
		t.Fatal(err)
	}
	book := library.Book{
		ID:           "fastbook1",
		Title:        "極速測試小說",
		Type:         "novel",
		Format:       "epub",
		Source:       "local",
		SourceID:     epubPath,
		ModifiedTime: "2026-12-12T00:00:00Z",
	}
	if err := store.SetBooks([]library.Book{book}); err != nil {
		t.Fatal(err)
	}

	cfg := &config.Config{DataDir: tmp, CacheDir: filepath.Join(tmp, "cache"), AppTitle: "CloudReader"}
	srv := New(cfg, nil, store, nil, nil)
	defer func() {
		time.Sleep(60 * time.Millisecond)
		srv.zipCache.CloseAll()
	}()
	h := srv.Handler()

	// 1. /api/bootstrap returns combined payload + ETag -> 304 on repeat
	reqB1 := httptest.NewRequest(http.MethodGet, "/api/bootstrap", nil)
	recB1 := httptest.NewRecorder()
	h.ServeHTTP(recB1, reqB1)
	if recB1.Code != http.StatusOK {
		t.Fatalf("bootstrap status=%d", recB1.Code)
	}
	var boot struct {
		Authenticated bool           `json:"authenticated"`
		Books         []library.Book `json:"books"`
	}
	if err := json.Unmarshal(recB1.Body.Bytes(), &boot); err != nil || !boot.Authenticated || len(boot.Books) != 1 {
		t.Fatalf("unexpected bootstrap payload: %+v err=%v", boot, err)
	}
	bootETag := recB1.Header().Get("ETag")
	if bootETag == "" {
		t.Fatalf("expected ETag on /api/bootstrap")
	}
	// Repeat with same cookie + If-None-Match -> 304 Not Modified!
	reqB2 := httptest.NewRequest(http.MethodGet, "/api/bootstrap", nil)
	for _, c := range recB1.Result().Cookies() {
		reqB2.AddCookie(c)
	}
	reqB2.Header.Set("If-None-Match", bootETag)
	recB2 := httptest.NewRecorder()
	h.ServeHTTP(recB2, reqB2)
	if recB2.Code != http.StatusNotModified {
		t.Fatalf("expected bootstrap 304, got %d", recB2.Code)
	}

	// 2. /api/books/{id}/novel/open returns TOC + chapter HTML in 1 RTT!
	reqO := httptest.NewRequest(http.MethodGet, "/api/books/fastbook1/novel/open?chapter=0", nil)
	recO := httptest.NewRecorder()
	h.ServeHTTP(recO, reqO)
	if recO.Code != http.StatusOK {
		t.Fatalf("novel/open status=%d body=%s", recO.Code, recO.Body.String())
	}
	var opened struct {
		Title    string `json:"title"`
		Chapters []any  `json:"chapters"`
		Chapter  struct {
			Index int    `json:"index"`
			HTML  string `json:"html"`
		} `json:"chapter"`
	}
	if err := json.Unmarshal(recO.Body.Bytes(), &opened); err != nil {
		t.Fatalf("decode novel/open: %v", err)
	}
	if opened.Title != "極速測試小說" || len(opened.Chapters) != 2 || !strings.Contains(opened.Chapter.HTML, "第一章內容") {
		t.Fatalf("unexpected novel/open payload: %+v", opened)
	}
	// Verify persistent EPUB meta disk cache was created
	if _, ok := store.ReadMetaCache("epub_fastbook1:2026-12-12T00:00:00Z"); !ok {
		t.Fatalf("expected EPUB metadata persisted to disk cache")
	}
}

func fsSubWeb() (fs.FS, error) {
	return fs.Sub(webFiles, "web")
}

func BenchmarkMakeCoverThumbnail(b *testing.B) {
	img := image.NewRGBA(image.Rect(0, 0, 1000, 1400))
	for y := 0; y < 1400; y++ {
		for x := 0; x < 1000; x++ {
			img.SetRGBA(x, y, color.RGBA{R: uint8((x * 7) ^ y), G: uint8((y * 3) ^ x), B: uint8((x + y) % 251), A: 255})
		}
	}
	var raw bytes.Buffer
	_ = jpeg.Encode(&raw, img, &jpeg.Options{Quality: 92})
	src := raw.Bytes()

	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		out, _ := makeCoverThumbnail(src, "image/jpeg")
		if len(out) == 0 {
			b.Fatal("empty thumb")
		}
	}
}
