package archiver

import (
	"archive/zip"
	"context"
	"io"
	"testing"
)

func TestArchiveLimits(t *testing.T) {
	_, err := new(Manager).buildMangaCBZ(context.Background(), nil, StartRequest{}, "", 0, make([]mangaPageSpec, maxMangaPagesPerChapter+1))
	if err == nil {
		t.Fatal("accepted oversized chapter")
	}
	w := &archiveWriter{io.Discard, 3}
	if _, err = w.Write([]byte("123")); err != nil {
		t.Fatal(err)
	}
	if _, err = w.Write([]byte("4")); err == nil {
		t.Fatal("overflow")
	}
	if zip.NewWriter(w).Close() == nil {
		t.Fatal("ignored ZIP trailer")
	}
}

func TestEPUBImageBudget(t *testing.T) {
	var count imageBudget
	for i := 0; i < maxEPUBImages; i++ {
		if err := count.reserve(); err != nil {
			t.Fatal(err)
		}
	}
	if count.reserve() == nil {
		t.Fatal("accepted excess illustration")
	}
}
