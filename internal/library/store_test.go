package library

import (
	"strings"
	"testing"
)

func TestPerUserProgressIsolationAndChapterPositions(t *testing.T) {
	dir := t.TempDir()
	st, err := NewStore(dir, dir+"/cache", 64)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	// User A reads chapter 2 to 45%, then chapter 3 to 72%
	if err := st.SaveUserProgress("user_alpha_01", Progress{
		BookID:           "book-1",
		Chapter:          2,
		Total:            20,
		ScrollPct:        0.45,
		ChapterPositions: map[string]float64{"2": 0.45},
	}); err != nil {
		t.Fatalf("SaveUserProgress A ch2: %v", err)
	}
	if err := st.SaveUserProgress("user_alpha_01", Progress{
		BookID:           "book-1",
		Chapter:          3,
		Total:            20,
		ScrollPct:        0.72,
		ChapterPositions: map[string]float64{"3": 0.72},
	}); err != nil {
		t.Fatalf("SaveUserProgress A ch3: %v", err)
	}

	// User B reads same book, chapter 1 to 15%
	if err := st.SaveUserProgress("user_beta_02", Progress{
		BookID:           "book-1",
		Chapter:          1,
		Total:            20,
		ScrollPct:        0.15,
		ChapterPositions: map[string]float64{"1": 0.15},
	}); err != nil {
		t.Fatalf("SaveUserProgress B ch1: %v", err)
	}

	// Reload fresh store from disk to ensure persistence & strict isolation
	st2, err := NewStore(dir, dir+"/cache", 64)
	if err != nil {
		t.Fatalf("NewStore reload: %v", err)
	}
	pA := st2.GetUserProgress("user_alpha_01")["book-1"]
	pB := st2.GetUserProgress("user_beta_02")["book-1"]

	if pA.Chapter != 3 || len(pA.ChapterPositions) != 1 || pA.ChapterPositions["3"] != 0.72 {
		t.Fatalf("user A positions not preserved: %+v", pA)
	}
	if pB.Chapter != 1 || pB.ChapterPositions["1"] != 0.15 || pB.ChapterPositions["3"] != 0 {
		t.Fatalf("user B leaked user A data: %+v", pB)
	}
}

func TestGroupChunkFolderPath(t *testing.T) {
	got1 := groupChunkFolderPath("輕小說-EPUB/嗶哩輕小說（繁體）", "女主角們都想殺掉我_ch1-30")
	if got1 != "輕小說-EPUB/嗶哩輕小說（繁體）/女主角們都想殺掉我" {
		t.Fatalf("unexpected grouped path: %q", got1)
	}
	// Already inside per-book folder: must NOT double-nest!
	got2 := groupChunkFolderPath("輕小說-EPUB/嗶哩輕小說（繁體）/女主角們都想殺掉我", "女主角們都想殺掉我_ch031-060")
	if got2 != "輕小說-EPUB/嗶哩輕小說（繁體）/女主角們都想殺掉我" {
		t.Fatalf("must not double-nest: %q", got2)
	}
	// Non-chunked standalone book: stays in parent folder
	got3 := groupChunkFolderPath("輕小說-EPUB/嗶哩輕小說（繁體）", "Silent Witch")
	if got3 != "輕小說-EPUB/嗶哩輕小說（繁體）" {
		t.Fatalf("standalone book changed unexpectedly: %q", got3)
	}
}

func TestNaturalLessZeroAllocEdgeCases(t *testing.T) {
	cases := [][2]string{
		{"ch2.jpg", "ch10.jpg"},
		{"001_序章.md", "002_第一章.md"},
		{"Book_ch9-10.epub", "Book_ch10-20.epub"},
		{"a2", "A10"},
		{"page01.png", "page2.png"},
	}
	for _, tc := range cases {
		if !NaturalLess(tc[0], tc[1]) {
			t.Fatalf("expected NaturalLess(%q, %q) == true", tc[0], tc[1])
		}
		if NaturalLess(tc[1], tc[0]) {
			t.Fatalf("expected NaturalLess(%q, %q) == false", tc[1], tc[0])
		}
	}
	if NaturalLess("same10", "same10") {
		t.Fatalf("equal strings must return false")
	}
}

func TestCacheBudgetEvictsCoverMemAndTracksBytes(t *testing.T) {
	dir := t.TempDir()
	st, err := NewStore(dir, dir+"/cache", 1) // 1 MB budget
	if err != nil {
		t.Fatal(err)
	}
	payload := make([]byte, 200*1024)
	for i := 0; i < 6; i++ {
		st.WriteCoverCache(string(rune('a'+i)), payload, "image/jpeg")
	}
	st.enforceCacheBudget()
	if got := st.CacheSizeBytes(); got > 1024*1024 {
		t.Fatalf("expected cache bytes <= 1MB after eviction, got %d", got)
	}
	st.coverMemMu.Lock()
	memCount := len(st.coverMem)
	st.coverMemMu.Unlock()
	if memCount >= 6 {
		t.Fatalf("expected coverMem eviction when disk covers evicted, got %d", memCount)
	}
}

func BenchmarkNaturalLess(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = NaturalLess("輕小說-EPUB/嗶哩輕小說/第009卷_ch001-030.epub", "輕小說-EPUB/嗶哩輕小說/第010卷_ch031-060.epub")
	}
}

func TestImportLatestChapter(t *testing.T) {
	st, err := NewStore(t.TempDir(), t.TempDir(), 0)
	if err != nil {
		t.Fatal(err)
	}
	const uid = "user_alpha_01"
	for _, id := range []string{"old", "new"} {
		if err := st.SaveUserProgress(uid, Progress{BookID: id, Chapter: 4, ChapterPositions: map[string]float64{"4": 1, "3": 0.8}}); err != nil {
			t.Fatal(err)
		}
		p := st.GetUserProgress(uid)[id]
		if len(p.ChapterPositions) != 1 {
			t.Fatal(p)
		}
		if id == "old" {
			p.UpdatedAt = p.UpdatedAt.Add(-1)
		} else {
			p.UpdatedAt = p.UpdatedAt.Add(1)
		}
		p.Chapter = 3
		p.ChapterPositions = map[string]float64{"3": 0, "4": 1}
		st.state.Progress[id] = p
	}
	if _, err := st.ImportLegacyProgress(uid); err != nil {
		t.Fatal(err)
	}
	got := st.GetUserProgress(uid)
	if got["old"].Chapter != 4 || got["new"].Chapter != 3 || len(got["new"].ChapterPositions) != 1 {
		t.Fatal(got)
	}
}

func TestDescriptions(t *testing.T) {
	st, err := NewStore(t.TempDir(), t.TempDir(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetDescription("x", "a\x00\n\tb"); err != nil {
		t.Fatal(err)
	}
	st.ReloadUserData()
	delete(st.GetDescriptions(), "x")
	if st.GetDescriptions()["x"] != "a\n\tb" || st.SetDescription("x", strings.Repeat("書", 4001)) == nil || st.SetDescription(strings.Repeat("書", 67), "x") == nil {
		t.Fatal("validation")
	}
	if err := st.SetDescription("x", ""); err != nil {
		t.Fatal(err)
	}
	st.ReloadUserData()
	if len(st.GetDescriptions()) != 0 {
		t.Fatal("delete")
	}
}
