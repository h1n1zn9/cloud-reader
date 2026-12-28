package reader

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestContentLimits(t *testing.T) {
	for _, v := range []string{"abc", "abcd"} {
		b, err := ReadAllWithLimit(strings.NewReader(v), 3)
		stream, streamErr := io.ReadAll(&boundedEntry{strings.NewReader(v), 3})
		if len(v) == 3 {
			if err != nil || streamErr != nil || string(b) != v || string(stream) != v {
				t.Fatal(b, stream, err, streamErr)
			}
		} else if !errors.Is(err, ErrTooLarge) || b != nil || !errors.Is(streamErr, ErrTooLarge) {
			t.Fatal(b, err, streamErr)
		}
	}
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	w, err := z.Create("chapter.xhtml")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = w.Write([]byte("abcd")); err != nil {
		t.Fatal(err)
	}
	if err = z.Close(); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	if b, _, err := ReadZipFileBytes(zr.File[0], 3); b != nil || !errors.Is(err, ErrTooLarge) {
		t.Fatal(b, err)
	}
}
