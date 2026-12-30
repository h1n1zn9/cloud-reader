package library

import (
	"os"
	"strconv"
	"testing"
	"time"
)

func TestKeepChapterPositions(t *testing.T) {
	m := map[string]float64{}
	for i := 0; i < 400; i++ {
		m[strconv.Itoa(i)] = 0.5
	}
	got := mergeProgress(Progress{ChapterPositions: m}, Progress{Chapter: 2, ChapterPositions: map[string]float64{"399": 1}}).ChapterPositions
	if got != nil {
		t.Fatal(got)
	}
	got = mergeProgress(Progress{}, Progress{Chapter: 2, ChapterPositions: m}).ChapterPositions
	if len(got) != 1 || got["2"] != 0.5 {
		t.Fatal(got)
	}
}
func TestDiskCoverTouch(t *testing.T) {
	s, err := NewStore(t.TempDir(), t.TempDir(), 0)
	if err != nil {
		t.Fatal(err)
	}
	p := s.CoverCachePath("test")
	if err := os.WriteFile(p, []byte("image"), 0600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(p, old, old); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := s.ReadCoverCache("test"); !ok {
		t.Fatal("miss")
	}
	if info, err := os.Stat(p); err != nil || info.ModTime().Before(old.Add(time.Minute)) {
		t.Fatal("mtime")
	}
}
