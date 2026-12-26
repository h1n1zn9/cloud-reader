package archiver

import (
	"archive/zip"
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func testPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	img.Set(0, 0, color.RGBA{255, 0, 0, 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestRewriteChapterImagesCandidates(t *testing.T) {
	htmlIn := `<p>hi</p><div id="hidden-images"><img data-src="/a.jpg"></div>` +
		`<img srcset="/small.jpg 400w, /big.jpg 1200w">` +
		`<picture><source srcset="/p.webp"><img data-lazy-src="/lazy.jpg"></picture>` +
		`<img src=unquoted.jpg>`
	var got [][]string
	out, expected := rewriteChapterImages(htmlIn, func(c imageCandidate) string {
		got = append(got, c.URLs)
		return `<img src="../Images/img_001.png" alt="illustration"/>`
	})
	if expected != 4 {
		t.Fatalf("expected 4 images, got %d (%v)", expected, got)
	}
	joined := ""
	for _, g := range got {
		joined += strings.Join(g, ",") + ";"
	}
	for _, want := range []string{"/a.jpg", "/big.jpg", "/p.webp", "/lazy.jpg", "unquoted.jpg"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing candidate %s in %s", want, joined)
		}
	}
	if !strings.Contains(out, "img_001.png") {
		t.Fatalf("rewrite missing img: %s", out)
	}
}

func TestValidateImageBytesRejectsHTML(t *testing.T) {
	if _, err := validateImageBytes([]byte("<html>error page padding</html>")); err == nil {
		t.Fatal("HTML should be rejected")
	}
	ct, err := validateImageBytes(testPNG(t))
	if err != nil || ct != "image/png" {
		t.Fatalf("png: %s %v", ct, err)
	}
}

func TestImageStatsErr(t *testing.T) {
	s := ImageStats{Expected: 2, Succeeded: 1}
	s.addFailure("插圖", "HTTP 403")
	if s.err() == nil {
		t.Fatal("missing image must error")
	}
	if !isIllustrationChapter("插圖") || isIllustrationChapter("第一章") {
		t.Fatal("illustration chapter detection wrong")
	}
}

func writeTestEPUB(t *testing.T, imgHref string, withImage bool) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test.epub")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	mw, _ := zw.CreateHeader(&zip.FileHeader{Name: "mimetype", Method: zip.Store})
	mw.Write([]byte("application/epub+zip"))
	WriteZipString(zw, "META-INF/container.xml", "<container/>")
	WriteZipString(zw, "OEBPS/toc.ncx", "<ncx/>")
	if withImage {
		WriteZipBytes(zw, "OEBPS/Images/img_001.png", testPNG(t))
	}
	WriteZipString(zw, "OEBPS/Text/ch_0001.xhtml", `<html><body><img src="`+imgHref+`"/></body></html>`)
	opf := `<?xml version="1.0"?><package xmlns="http://www.idpf.org/2007/opf"><manifest>` +
		`<item id="ncx" href="toc.ncx" media-type="application/x-dtbncx+xml"/>` +
		`<item id="img_001" href="Images/img_001.png" media-type="image/png"/>` +
		`<item id="ch_0001" href="Text/ch_0001.xhtml" media-type="application/xhtml+xml"/>` +
		`</manifest><spine toc="ncx"><itemref idref="ch_0001"/></spine></package>`
	WriteZipString(zw, "OEBPS/content.opf", opf)
	zw.Close()
	f.Close()
	return path
}

func TestValidateEPUB(t *testing.T) {
	good := writeTestEPUB(t, "../Images/img_001.png", true)
	if err := ValidateEPUB(good, 1); err != nil {
		t.Fatalf("good epub: %v", err)
	}
	if err := ValidateEPUB(good, 2); err == nil {
		t.Fatal("count mismatch must fail")
	}
	remote := writeTestEPUB(t, "https://example.com/x.png", true)
	if err := ValidateEPUB(remote, 1); err == nil {
		t.Fatal("remote img must fail")
	}
	missing := writeTestEPUB(t, "../Images/img_001.png", false)
	if err := ValidateEPUB(missing, 1); err == nil {
		t.Fatal("missing manifest file must fail")
	}
}

func TestParseSrcsetWHATWG(t *testing.T) {
	data := "data:image/png;base64,iVBORw0KGgo="
	got := parseSrcset(data + " 1x, /real.jpg 2x")
	if len(got) != 2 || got[0] != "/real.jpg" || got[1] != data {
		t.Fatalf("data URL comma split wrong: %v", got)
	}
	got = parseSrcset("/a.jpg, /b.jpg 800w")
	if len(got) != 2 || got[0] != "/b.jpg" {
		t.Fatalf("trailing comma candidate: %v", got)
	}
	got = parseSrcset("/a.jpg 0w, /b.jpg -1x, /c.jpg 100q, /d.jpg 100w 2x, /e.jpg 100h, /f.jpg 100w 200w, /ok.jpg 600w")
	if len(got) != 1 || got[0] != "/ok.jpg" {
		t.Fatalf("invalid descriptors must drop: %v", got)
	}
	cands := parseSrcsetCandidates("/a.jpg 800w 600h")
	if len(cands) != 1 || cands[0].Width != 800 || cands[0].Height != 600 {
		t.Fatalf("h descriptor: %+v", cands)
	}
	if got := parseSrcset("  , , /a.jpg   400w ,, /b.jpg 800w , "); len(got) != 2 || got[0] != "/b.jpg" {
		t.Fatalf("extra commas: %v", got)
	}
}

func TestRewriteIgnoresTrackingAndPlaceholder(t *testing.T) {
	htmlIn := `<p>x</p>` +
		`<img src="https://example.com/pixel.gif" width="1" height="1">` +
		`<img src="/spacer.gif">` +
		`<img src="data:image/gif;base64,R0lGODlhAQABAAAAACw=">` +
		`<img src="/placeholder.png" data-src="/real.jpg">` +
		`<img src="/illustration.jpg" alt="">`
	var ignored, real int
	_, expected := rewriteChapterImages(htmlIn, func(c imageCandidate) string {
		if c.Ignored {
			ignored++
			return ""
		}
		real++
		for _, u := range c.URLs {
			if strings.Contains(u, "placeholder") {
				t.Fatalf("placeholder candidate leaked: %v", c.URLs)
			}
		}
		return `<img src="../Images/img_001.png"/>`
	})
	if expected != 2 || real != 2 || ignored != 3 {
		t.Fatalf("expected=2 real=2 ignored=3, got expected=%d real=%d ignored=%d", expected, real, ignored)
	}
}

func TestValidateTinyImageIgnored(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	if _, err := validateImageBytes(buf.Bytes()); err == nil || !strings.Contains(err.Error(), "ignored") {
		t.Fatalf("1x1 must be ignored, got %v", err)
	}
}

func TestPermanentImageCooldown(t *testing.T) {
	now := time.Now()
	m := &Manager{nowFunc: func() time.Time { return now }}
	url := "https://example.com/dead.jpg"
	m.recordImageCooldown(url, permanentImageCooldown, errPermanentImage)
	if rem, _ := m.imageCooldownRemaining(url); rem <= 0 {
		t.Fatal("cooldown should be active")
	}
	// All candidates cooled: no network attempt, permanent error returned.
	if _, _, err := m.fetchImageCandidates(context.Background(), []string{url}, 0, ""); err == nil || !strings.Contains(err.Error(), "冷卻") {
		t.Fatalf("cooled fetch: %v", err)
	}
	now = now.Add(permanentImageCooldown + time.Second)
	if rem, _ := m.imageCooldownRemaining(url); rem != 0 {
		t.Fatal("cooldown should expire")
	}
	if !isPermanentImageStatus(404) || !isPermanentImageStatus(410) || isPermanentImageStatus(429) || isPermanentImageStatus(500) {
		t.Fatal("permanent status classification wrong")
	}
}

func TestImageStatsExecutedVsZero(t *testing.T) {
	var notRun *ImageStats
	if notRun != nil {
		t.Fatal("nil stats = not executed")
	}
	ran := newImageStats()
	if !ran.Executed || ran.Expected != 0 {
		t.Fatalf("executed zero: %+v", ran)
	}
	merged := ImageStats{}
	merged.merge(ImageStats{}) // not executed must not flip the flag
	if merged.Executed {
		t.Fatal("merging not-executed stats flipped Executed")
	}
	merged.merge(ran)
	if !merged.Executed {
		t.Fatal("merging executed stats must set Executed")
	}
}

func TestStagingCommitRollbackAndCleanup(t *testing.T) {
	dstDir := t.TempDir()
	existing := filepath.Join(dstDir, "a.md")
	if err := os.WriteFile(existing, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	stage, err := newStagingArea("test-job")
	if err != nil {
		t.Fatal(err)
	}
	stageDir := stage.dir
	if err := stage.write([]byte("new"), "book", "a.md", "text/markdown"); err != nil {
		t.Fatal(err)
	}
	if err := stage.write([]byte("img"), "book/images", "img_001.png", "image/png"); err != nil {
		t.Fatal(err)
	}
	calls := 0
	err = stage.commit(func(f stagedFile) (string, error) {
		calls++
		if calls == 2 {
			return "", errPermanentImage
		}
		dst := filepath.Join(dstDir, f.filename)
		if err := copyFile(f.local, dst); err != nil {
			return "", err
		}
		return dst, nil
	}, func(f stagedFile) string { return filepath.Join(dstDir, f.filename) })
	if err == nil {
		t.Fatal("commit should fail on second file")
	}
	// First file rolled back to pre-existing content; second never landed.
	b, _ := os.ReadFile(existing)
	if string(b) != "old" {
		t.Fatalf("rollback did not restore existing file: %q", b)
	}
	if _, err := os.Stat(filepath.Join(dstDir, "img_001.png")); !os.IsNotExist(err) {
		t.Fatal("failed file must not exist at destination")
	}
	stage.cleanup()
	if _, err := os.Stat(stageDir); !os.IsNotExist(err) {
		t.Fatal("staging dir must be cleaned")
	}
	stage.cleanup() // idempotent
}

func TestConcurrentPublishAndListJobs(t *testing.T) {
	m := &Manager{jobMap: map[string]*Job{}}
	j := &Job{ID: "job-race", Status: "running"}
	m.jobs = []*Job{j}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for k := 0; k < 50; k++ {
				st := newImageStats()
				st.Expected = 1
				st.Succeeded = 1
				m.publishImageStats(j, st)
				for _, listed := range m.ListJobs() {
					if listed.ImageStats != nil {
						_ = listed.ImageStats.Expected
						listed.ImageStats.FailedChapters = append(listed.ImageStats.FailedChapters, "x")
					}
				}
			}
		}()
	}
	wg.Wait()
}
