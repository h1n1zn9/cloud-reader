package archiver

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"cloud-reader/internal/config"
	"cloud-reader/internal/sources"
)

// shrinkBackoffs makes chapter retries instant in tests.
func shrinkBackoffs(t *testing.T) {
	t.Helper()
	oldCh, oldRL := chapterBackoffs, rateLimitBackoffs
	chapterBackoffs = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}
	rateLimitBackoffs = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}
	t.Cleanup(func() { chapterBackoffs, rateLimitBackoffs = oldCh, oldRL })
}

func TestStartRejectsZeroChapters(t *testing.T) {
	m := &Manager{}
	if _, err := m.Start(StartRequest{SourceID: 1, BookName: "書"}); err == nil {
		t.Fatal("dispatching 0 chapters must be rejected")
	}
	// Stats boundary: 0 dispatched / 0 succeeded is not itself an error;
	// the rejection happens at dispatch (Start) and successCount==0.
	zero := newChapterStats(0)
	if !zero.Executed || zero.Expected != 0 || zero.err() != nil {
		t.Fatalf("zero stats: %+v err=%v", zero, zero.err())
	}
}

func TestChapterStatsSuccessLessThanDispatched(t *testing.T) {
	s := newChapterStats(17)
	s.Succeeded = 16
	s.addFailure("第十七章", "空內容")
	if err := s.err(); err == nil || !strings.Contains(err.Error(), "缺章 1/17") {
		t.Fatalf("16/17 must fail: %v", err)
	}
	// All succeeded but a recorded failure still fails closed.
	s2 := newChapterStats(2)
	s2.Succeeded = 2
	s2.addFailure("第一章", "曾失敗")
	if s2.err() == nil {
		t.Fatal("recorded failure must fail even when counts match")
	}
}

func TestValidateEPUBChaptersFewerThanDispatched(t *testing.T) {
	good := writeTestEPUB(t, "../Images/img_001.png", true) // 1 spine chapter
	for _, expected := range []int{0, 2, 17} {
		if err := ValidateEPUBChapters(good, 1, expected); err == nil {
			t.Fatalf("1 actual chapter vs %d dispatched must fail", expected)
		}
	}
	if err := ValidateEPUBChapters(good, 1, 1); err != nil {
		t.Fatalf("exact chapter count must pass: %v", err)
	}
}

func TestEmptyHTMLRetryCount(t *testing.T) {
	shrinkBackoffs(t)
	calls := 0
	m := &Manager{callChapterHTML: func(ctx context.Context, req StartRequest, ch ChapterInput) (string, error) {
		calls++
		return "<p></p>", nil // empty body every time
	}}
	j := &Job{ID: "job-empty"}
	stats := newChapterStats(1)
	_, _, err := m.fetchChapterHTML(context.Background(), j, StartRequest{}, ChapterInput{Name: "第一章"}, "", 0, 1, 0, &stats)
	if !errors.Is(err, ErrEmptyChapter) {
		t.Fatalf("empty HTML must surface ErrEmptyChapter: %v", err)
	}
	if calls != 4 || stats.Retries != 3 {
		t.Fatalf("empty HTML: calls=%d retries=%d, want 4 calls / 3 retries", calls, stats.Retries)
	}

	// Empty twice, then real content: succeeds on the third attempt.
	calls = 0
	m.callChapterHTML = func(ctx context.Context, req StartRequest, ch ChapterInput) (string, error) {
		calls++
		if calls < 3 {
			return "", nil
		}
		return "<p>這是正文內容啊</p>", nil
	}
	stats = newChapterStats(1)
	html, _, err := m.fetchChapterHTML(context.Background(), j, StartRequest{}, ChapterInput{Name: "第一章"}, "", 0, 1, 0, &stats)
	if err != nil || html == "" || calls != 3 || stats.Retries != 2 {
		t.Fatalf("recover after empty: html=%q calls=%d retries=%d err=%v", html, calls, stats.Retries, err)
	}
}

// A volume with a missing chapter must leave no residue: the existing
// destination file is byte-identical, no new files appear under the
// archive dir, the tmp EPUB is removed, and history is not written.
func TestArchiveEPUBMissingChapterLeavesNoResidue(t *testing.T) {
	shrinkBackoffs(t)
	archiveDir := t.TempDir()
	dataDir := t.TempDir()
	historyPath := filepath.Join(dataDir, "archive_history.json")
	historySentinel := []byte(`{"sentinel":true}`)
	if err := os.WriteFile(historyPath, historySentinel, 0o644); err != nil {
		t.Fatal(err)
	}
	// Destination the EPUB would land at (source name empty -> "book").
	dst := filepath.Join(archiveDir, "輕小說-EPUB", "book", "TestBook", "TestBook.epub")
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatal(err)
	}
	oldContent := []byte("OLD-COMPLETE-EPUB")
	if err := os.WriteFile(dst, oldContent, 0o644); err != nil {
		t.Fatal(err)
	}

	srcMgr, err := sources.NewManager(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	m := &Manager{
		cfg:         &config.Config{},
		srcMgr:      srcMgr,
		archive:     archiveDir,
		historyPath: historyPath,
		history:     map[string]BookArchiveRecord{},
		jobMap:      map[string]*Job{},
		callChapterHTML: func(ctx context.Context, req StartRequest, ch ChapterInput) (string, error) {
			if ch.Name == "第二章" {
				return "<p></p>", nil // permanently empty -> missing chapter
			}
			return "<p>這是" + ch.Name + "的正文內容，足夠長。</p>", nil
		},
	}
	j := &Job{ID: "job-boundary", Status: "queued"}
	req := StartRequest{
		SourceID: 999, ItemType: 2, Format: "epub", BookName: "TestBook",
		Chapters: []ChapterInput{
			{Index: 1, Name: "第一章", URL: "https://example.com/1"},
			{Index: 2, Name: "第二章", URL: "https://example.com/2"},
			{Index: 3, Name: "第三章", URL: "https://example.com/3"},
		},
	}
	_, done, err := m.archiveSingleNovelEPUB(context.Background(), j, req, 0, 3, 1, 1)
	if err == nil || !strings.Contains(err.Error(), "缺章 1/3") || !strings.Contains(err.Error(), "第二章") {
		t.Fatalf("missing chapter must fail loudly: done=%d err=%v", done, err)
	}
	if j.ChapterStats == nil || j.ChapterStats.Expected != 3 || j.ChapterStats.Succeeded != 2 || j.ChapterStats.Failed != 1 {
		t.Fatalf("chapter stats: %+v", j.ChapterStats)
	}
	// Old file untouched.
	b, err := os.ReadFile(dst)
	if err != nil || string(b) != string(oldContent) {
		t.Fatalf("old file changed: %q %v", b, err)
	}
	// No residue: dst is the only file under the archive dir.
	var files []string
	_ = filepath.Walk(archiveDir, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			files = append(files, p)
		}
		return nil
	})
	if len(files) != 1 || files[0] != dst {
		t.Fatalf("residue under archive: %v", files)
	}
	// Tmp EPUB removed.
	tmpPath := filepath.Join(os.TempDir(), "cr_epub_job-boundary_1.epub")
	if _, err := os.Stat(tmpPath); !os.IsNotExist(err) {
		t.Fatal("tmp epub residue")
	}
	// History not written.
	hb, err := os.ReadFile(historyPath)
	if err != nil || string(hb) != string(historySentinel) {
		t.Fatalf("history changed: %q %v", hb, err)
	}
	if len(m.history) != 0 {
		t.Fatalf("in-memory history recorded: %v", m.history)
	}
}
