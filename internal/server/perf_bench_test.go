package server

import (
	"bytes"
	"cloud-reader/internal/config"
	"cloud-reader/internal/library"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math/rand"
	"net/http/httptest"
	"testing"
)

func benchmarkThumbnail(b *testing.B, mime string) {
	img := image.NewNRGBA(image.Rect(0, 0, 1200, 1600))
	rand.New(rand.NewSource(42)).Read(img.Pix)
	var buf bytes.Buffer
	var err error
	if mime == "image/png" {
		err = png.Encode(&buf, img)
	} else {
		err = jpeg.Encode(&buf, img, nil)
	}
	if err != nil {
		b.Fatal(err)
	}
	for b.Loop() {
		out, kind := makeCoverThumbnail(buf.Bytes(), mime)
		if kind != "image/jpeg" || len(out) >= buf.Len() {
			b.Fatal("thumbnail skipped")
		}
	}
}
func BenchmarkMakeCoverThumbnailYCbCr(b *testing.B) { benchmarkThumbnail(b, "image/jpeg") }
func BenchmarkMakeCoverThumbnailRGBA(b *testing.B)  { benchmarkThumbnail(b, "image/png") }

func bookFixture(t testing.TB) *Server {
	dir := t.TempDir()
	st, err := library.NewStore(dir, dir+"/cache", 32)
	if err != nil {
		t.Fatal(err)
	}
	books := make([]library.Book, 100)
	for i := range books {
		books[i] = library.Book{ID: fmt.Sprint(i), Title: fmt.Sprintf("Example %d", i)}
	}
	if err = st.SetBooks(books); err != nil {
		t.Fatal(err)
	}
	if err = st.SaveUserProgress("reader01", library.Progress{BookID: "1"}); err != nil {
		t.Fatal(err)
	}
	return New(&config.Config{}, nil, st, nil, nil)
}
func benchmarkBooks(b *testing.B, bootstrap, cached bool) {
	s := bookFixture(b)
	r := httptest.NewRequest("GET", "/api/books", nil)
	r.Header.Set("Cookie", "cr_uid=reader01")
	handle := s.handleBooks
	if bootstrap {
		handle = s.handleBootstrap
	}
	want := 200
	if cached {
		w := httptest.NewRecorder()
		handle(w, r)
		r.Header.Set("If-None-Match", w.Header().Get("ETag"))
		want = 304
	}
	for b.Loop() {
		w := httptest.NewRecorder()
		handle(w, r)
		if w.Code != want || cached && w.Body.Len() != 0 {
			b.Fatal(w.Code)
		}
	}
}
func BenchmarkHandleBooks(b *testing.B) {
	b.Run("200", func(b *testing.B) { benchmarkBooks(b, false, false) })
	b.Run("304", func(b *testing.B) { benchmarkBooks(b, false, true) })
}
func BenchmarkHandleBootstrap(b *testing.B) { benchmarkBooks(b, true, false) }

func TestBooksSnapshotRevalidation(t *testing.T) {
	s := bookFixture(t)
	r := httptest.NewRequest("GET", "/api/books", nil)
	r.Header.Set("Cookie", "cr_uid=reader01")
	request := func(code int) {
		w := httptest.NewRecorder()
		s.handleBooks(w, r)
		tag := w.Header().Get("ETag")
		if w.Code != code || tag == "" || code == 304 && w.Body.Len() != 0 || code == 200 && !json.Valid(w.Body.Bytes()) {
			t.Fatalf("status %d, tag %q", w.Code, tag)
		}
		r.Header.Set("If-None-Match", tag)
	}
	s.store.GetSlimBooksSnapshot().JSON()[0] = '!'
	w := httptest.NewRecorder()
	s.handleBootstrap(w, r)
	var payload struct{ Books []library.Book }
	if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil || len(payload.Books) != 100 {
		t.Fatalf("bootstrap: %v, books=%d", err, len(payload.Books))
	}
	request(200)
	request(304)
	if err := s.store.SaveUserProgress("reader01", library.Progress{BookID: "2"}); err != nil {
		t.Fatal(err)
	}
	request(200)
	if err := s.store.SetBooks(nil); err != nil {
		t.Fatal(err)
	}
	request(200)
	r.Header.Set("Cookie", "cr_uid=reader02")
	request(200)
}

func TestThumbnailSubsampleOffsets(t *testing.T) {
	for ratio := image.YCbCrSubsampleRatio444; ratio <= image.YCbCrSubsampleRatio410; ratio++ {
		src := image.NewYCbCr(image.Rect(0, 0, 19, 23), ratio)
		rng := rand.New(rand.NewSource(7))
		for _, plane := range [][]byte{src.Y, src.Cb, src.Cr} {
			rng.Read(plane)
		}
		rect := image.Rect(3, 5, 18, 22)
		dst := image.NewRGBA(rect.Sub(rect.Min))
		scaleBilinearYCbCr(dst, src, rect, 15, 17, 15, 17)
		for x := range 15 {
			for y := range 17 {
				pt := image.Pt(x, y)
				c := color.RGBAModel.Convert(src.At(x+3, y+5))
				if dst.RGBAAt(pt.X, pt.Y) != c {
					t.Fatal(ratio, pt)
				}
			}
		}
	}
}
