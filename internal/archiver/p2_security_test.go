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
