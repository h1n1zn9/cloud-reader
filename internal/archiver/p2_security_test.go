package archiver

import (
	"archive/zip"
	"cloud-reader/internal/config"
	"cloud-reader/internal/guard"
	"cloud-reader/internal/sources"
	"context"
	"encoding/xml"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestArchiveSanitizedChapter(t *testing.T) {
	tmp := t.TempDir()
	for _, k := range []string{"TMP", "TEMP", "TMPDIR"} {
		t.Setenv(k, tmp)
	}
	sentinel := filepath.Join(tmp, "cr_epub_security_1.epub")
	if err := os.WriteFile(sentinel, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	src, err := sources.NewManager(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	defer src.ShutdownRunner()
	m := &Manager{cfg: &config.Config{}, srcMgr: src, archive: dir, historyPath: filepath.Join(dir, "history.json"), history: map[string]BookArchiveRecord{}, jobMap: map[string]*Job{},
		callChapterHTML: func(context.Context, StartRequest, ChapterInput) (string, error) {
			return `<p onerror="evil()">safe chapter text &amp; more<br><a href="javascript:evil()">link</a></p><style>evil</style><iframe>evil</iframe><script>evil()</script>`, nil
		}}
	req := StartRequest{SourceID: 999, ItemType: 2, Format: "epub", BookName: "TestBook", Chapters: []ChapterInput{{Index: 1, Name: "One", URL: "https://example.com/1"}}}
	if _, _, err := m.archiveSingleNovelEPUB(context.Background(), &Job{ID: "security"}, req, 0, 1, 1, 1); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(sentinel); err != nil || string(b) != "keep" {
		t.Fatal("predictable file changed", err)
	}
	paths, err := filepath.Glob(filepath.Join(dir, "*", "*", "*", "*.epub"))
	if err != nil || len(paths) != 1 {
		t.Fatal(paths, err)
	}
	z, err := zip.OpenReader(paths[0])
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	for _, f := range z.File {
		if f.Name == "OEBPS/Text/ch_0001.xhtml" {
			b, err := readZipFile(f, 1<<20)
			if err != nil {
				t.Fatal(err)
			}
			if err := xml.Unmarshal(b, new(struct{})); err != nil {
				t.Fatal(err)
			}
			for _, bad := range []string{"<script", "evil", "javascript:", "onerror", "<iframe", "<style"} {
				if strings.Contains(string(b), bad) {
					t.Fatal(string(b))
				}
			}
			if !strings.Contains(string(b), "safe chapter text") {
				t.Fatal(string(b))
			}
			return
		}
	}
	t.Fatal("missing chapter")
}
func TestChapterXMLValidation(t *testing.T) {
	if err := ValidateEPUBChapters(writeTestEPUB(t, `../Images/img_001.png"/><br x="x`, true), 1, 1); err != nil {
		t.Fatal(err)
	}
	if err := ValidateEPUBChapters(writeTestEPUB(t, `../Images/img_001.png"/><br><p x="x`, true), 1, 1); err == nil || !strings.Contains(err.Error(), "XHTML") {
		t.Fatal(err)
	}
	img := `<img src="../Images/img_001.png"/>`
	if got := guard.CleanXHTML(img); got != img {
		t.Fatal(got)
	}
}
func TestRandomCBZPath(t *testing.T) {
	m := &Manager{}
	res, err := m.buildMangaCBZ(context.Background(), &Job{ID: "security"}, StartRequest{}, "", 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(res.path)
	if filepath.Base(res.path) == "cr_cbz_security_1.cbz" {
		t.Fatal(res.path)
	}
}

func localNovelManager(t *testing.T) *Manager {
	t.Helper()
	dir := t.TempDir()
	src, err := sources.NewManager(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { src.ShutdownRunner() })
	return &Manager{cfg: &config.Config{}, srcMgr: src, archive: dir, historyPath: filepath.Join(dir, "history.json"), history: map[string]BookArchiveRecord{}, jobMap: map[string]*Job{},
		callChapterHTML: func(_ context.Context, _ StartRequest, c ChapterInput) (string, error) {
			return "<p>這一章的正文內容是" + c.URL + "</p>", nil
		}}
}

func TestRepeatedVolumeOutputs(t *testing.T) {
	for _, format := range []string{"epub", "md-single"} {
		t.Run(format, func(t *testing.T) {
			t.Parallel()
			m := localNovelManager(t)
			req := StartRequest{SourceID: 999, BookName: "Novel", Format: format, Chapters: []ChapterInput{{Index: 1, Name: "第01卷", URL: "first"}, {Index: 2, Name: "番外", URL: "second"}, {Index: 3, Name: "第01卷", URL: "third"}}}
			run, ext := m.archiveNovelEPUB, ".epub"
			if format == "md-single" {
				run, ext = m.archiveNovelMarkdown, ".md"
			}
			if err := run(context.Background(), &Job{ID: format}, req); err != nil {
				t.Fatal(err)
			}
			rec := m.history[MakeBookKey(999, "", "Novel")]
			for i, label := range []string{"第01卷", "番外", "第01卷_p2"} {
				paths, err := filepath.Glob(filepath.Join(m.archive, "*", "*", "Novel", "Novel_"+label+ext))
				if err != nil || len(paths) != 1 {
					t.Fatal(label, paths, err)
				}
				var data []byte
				if ext == ".md" {
					data, err = os.ReadFile(paths[0])
				} else {
					z, e := zip.OpenReader(paths[0])
					if e != nil {
						t.Fatal(e)
					}
					for _, f := range z.File {
						if strings.HasSuffix(f.Name, "ch_0001.xhtml") {
							data, err = readZipFile(f, 1<<20)
						}
					}
					z.Close()
				}
				url := req.Chapters[i].URL
				if err != nil || !strings.Contains(string(data), url) || !rec.ArchivedURLs[url] {
					t.Fatal(label, string(data), rec, err)
				}
			}
		})
	}
}

func TestChapterOutputGuards(t *testing.T) {
	m := localNovelManager(t)
	req := StartRequest{BookName: "Novel", Format: "md-chapters", Chapters: []ChapterInput{{Index: 1, Name: "這就是章節標題", URL: "https://example.com/1"}}}
	body := "<h1>這就是章節標題</h1>"
	m.callChapterHTML = func(context.Context, StartRequest, ChapterInput) (string, error) { return body, nil }
	for _, run := range []func(context.Context, *Job, StartRequest) error{m.archiveNovelEPUB, m.archiveNovelMarkdown} {
		if err := run(context.Background(), &Job{ID: "empty"}, req); err == nil {
			t.Fatal("empty after title removal")
		}
	}
	// A resolved URL on cooldown exercises cache misses without network access.
	m.recordImageCooldown("https://example.com/dead.jpg", permanentImageCooldown, errPermanentImage)
	body = "正常章節正文內容" + strings.Repeat(`<img src="https://example.com/dead.jpg">`, maxEPUBImages+1)
	if err := m.archiveNovelMarkdown(context.Background(), &Job{ID: "limit"}, req); err == nil || !strings.Contains(err.Error(), "500") {
		t.Fatal(err)
	}
	if len(m.history) != 0 {
		t.Fatal(m.history)
	}
}

func TestMarkdownReplacement(t *testing.T) {
	m := localNovelManager(t)
	dir := filepath.Join(m.archive, "book")
	if err := os.MkdirAll(filepath.Join(dir, "images"), 0755); err != nil {
		t.Fatal(err)
	}
	write := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write("001_old.md", "old")
	write("images/img_001.png", "image")
	write("notes.md", "keep")
	s, err := newStagingArea("replace")
	if err != nil {
		t.Fatal(err)
	}
	defer s.cleanup()
	if err = s.write([]byte("new content"), "book", "001_new.md", "text/markdown"); err != nil {
		t.Fatal(err)
	}
	for _, req := range []StartRequest{{IncrementalOnly: true}, {StartFrom: 2}, {EndAt: 1}, {isTruncated: true}, {VolumeLabel: "第01卷"}} {
		if err = s.prepareMarkdown(m.archive, "book", req, false); err != nil || len(s.stale) != 0 {
			t.Fatal(req, err, s.stale)
		}
	}
	prepare := func() error { return s.prepareMarkdown(m.archive, "book", StartRequest{}, false) }
	write("001_new.md", strings.Repeat("字", 1000))
	if err := s.prepareMarkdown(m.archive, "book", StartRequest{IncrementalOnly: true}, false); err == nil {
		t.Fatal("partial overwrite")
	}
	if err = os.Remove(filepath.Join(dir, "001_new.md")); err != nil {
		t.Fatal(err)
	}
	write("001_old.md", strings.Repeat("字", 1000))
	if prepare() == nil {
		t.Fatal("text loss")
	}
	write("001_old.md", "old")
	write("002_old.md", "extra")
	if prepare() == nil {
		t.Fatal("chapter loss")
	}
	if err = os.Remove(filepath.Join(dir, "002_old.md")); err != nil {
		t.Fatal(err)
	}
	if err = prepare(); err != nil {
		t.Fatal(err)
	}
	s.stale = append(s.stale, filepath.Join(dir, "missing"))
	commit := func() error { return s.commitToManager(context.Background(), m, &Job{}) }
	if commit() == nil {
		t.Fatal("expected rollback")
	}
	for _, name := range []string{"001_old.md", "images/img_001.png"} {
		if _, err = os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	if err = prepare(); err != nil {
		t.Fatal(err)
	}
	if err = commit(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"001_old.md", "images/img_001.png"} {
		if _, err = os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Fatal(name, err)
		}
	}
	for _, name := range []string{"001_new.md", "notes.md"} {
		if _, err = os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
}
