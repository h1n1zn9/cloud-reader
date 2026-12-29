package reader

import (
	"archive/zip"
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"cloud-reader/internal/library"
	"cloud-reader/internal/mobileconfig"
)

func TestCBZAndEPUBReaders(t *testing.T) {
	tmp := t.TempDir()

	// 1. Create synthetic CBZ with out-of-order numeric filenames
	cbzPath := filepath.Join(tmp, "test_manga.cbz")
	{
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		for _, name := range []string{"10.jpg", "2.jpg", "1.jpg", "__MACOSX/._1.jpg"} {
			w, _ := zw.Create(name)
			_, _ = w.Write([]byte("img:" + name))
		}
		_ = zw.Close()
		if err := os.WriteFile(cbzPath, buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// 2. Create synthetic Traditional Chinese illustrated EPUB with both <img> and <svg><image xlink:href>
	epubPath := filepath.Join(tmp, "test_novel.epub")
	{
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		files := map[string]string{
			"META-INF/container.xml": `<?xml version="1.0"?><container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles></container>`,
			"OEBPS/content.opf":      `<?xml version="1.0" encoding="utf-8"?><package xmlns="http://www.idpf.org/2007/opf" version="3.0"><metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>無職測試卷</dc:title><dc:creator>測試作者</dc:creator></metadata><manifest><item id="ncx" href="toc.ncx" media-type="application/x-dtbncx+xml"/><item id="ch1" href="Text/ch1.xhtml" media-type="application/xhtml+xml"/><item id="cov" href="Images/cover.jpg" media-type="image/jpeg" properties="cover-image"/><item id="ill" href="Images/i01.jpg" media-type="image/jpeg"/></manifest><spine toc="ncx"><itemref idref="ch1"/></spine></package>`,
			"OEBPS/toc.ncx":          `<?xml version="1.0"?><ncx><navMap><navPoint id="p1"><navLabel><text>第一章 啟程</text></navLabel><content src="Text/ch1.xhtml"/></navPoint></navMap></ncx>`,
			"OEBPS/Text/ch1.xhtml":   `<html><body><h1>第一章 啟程</h1><p onclick="bad()">正文內容</p><img src="../Images/i01.jpg"/><svg><image xlink:href="../Images/cover.jpg"/></svg></body></html>`,
			"OEBPS/Images/cover.jpg": "FAKEJPEGCOVER",
			"OEBPS/Images/i01.jpg":   "FAKEJPEGILLUST",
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

	zc := NewZipCache(nil)
	defer zc.CloseAll()

	// Verify CBZ natural sort & MACOSX skip
	cbzBook := library.Book{ID: "cbz1", Title: "Test Manga", Format: "cbz", Source: "local", SourceID: cbzPath}
	pages, files, err := ListCBZPages(zc, cbzBook)
	if err != nil {
		t.Fatalf("ListCBZPages: %v", err)
	}
	if len(pages) != 3 || pages[0].Name != "1.jpg" || pages[1].Name != "2.jpg" || pages[2].Name != "10.jpg" {
		t.Fatalf("unexpected page order: %+v", pages)
	}
	b, ct, err := ReadZipFileBytes(files[0], 1<<20)
	if err != nil || string(b) != "img:1.jpg" || ct != "image/jpeg" {
		t.Fatalf("unexpected page bytes: %q %q %v", string(b), ct, err)
	}

	// Verify EPUB metadata, cover, TOC, and illustration URL rewriting
	epubBook := library.Book{ID: "epub1", Title: "Test Novel", Format: "epub", Source: "local", SourceID: epubPath}
	meta, err := ParseEPUBMeta(zc, epubBook)
	if err != nil {
		t.Fatalf("ParseEPUBMeta: %v", err)
	}
	if meta.Title != "無職測試卷" || meta.CoverPath != "OEBPS/Images/cover.jpg" || len(meta.Chapters) != 1 || meta.Chapters[0].Title != "第一章 啟程" {
		t.Fatalf("unexpected epub meta: %+v", meta)
	}
	rendered, err := RenderEPUBChapter(zc, epubBook, meta.Chapters[0].Href)
	if err != nil {
		t.Fatalf("RenderEPUBChapter: %v", err)
	}
	if strings.Contains(rendered, "onclick") || !strings.Contains(rendered, "/api/books/epub1/epub-asset/OEBPS/Images/i01.jpg") ||
		!strings.Contains(rendered, "/api/books/epub1/epub-asset/OEBPS/Images/cover.jpg") {
		t.Fatalf("illustration URLs not rewritten properly:\n%s", rendered)
	}

	// Verify .mobileconfig generation
	profile := string(mobileconfig.Generate("CloudReader", "http://100.117.46.73:3042"))
	if !strings.Contains(profile, "<key>FullScreen</key>") || !strings.Contains(profile, "http://100.117.46.73:3042") {
		t.Fatalf("invalid mobileconfig generated")
	}
}

func TestMarkdownSingleAndFolderReaders(t *testing.T) {
	tmp := t.TempDir()

	// 1. Single .md file with chapters
	mdPath := filepath.Join(tmp, "novel.md")
	mdText := "# 書名\n\n## 第一章 測試\n\n這是一段**粗體**正文。\n\n## 第二章 插圖\n\n![插圖](images/img_001.jpg)\n"
	if err := os.WriteFile(mdPath, []byte(mdText), 0o644); err != nil {
		t.Fatal(err)
	}
	book := library.Book{ID: "md1", Title: "測試MD", Format: "md", Source: "local", SourceID: mdPath}
	chs, err := LoadMDSingleChapters(context.Background(), nil, book)
	if err != nil || len(chs) < 2 {
		t.Fatalf("LoadMDSingleChapters failed: len=%d err=%v", len(chs), err)
	}
	if !strings.Contains(chs[1].HTML, "<strong>粗體</strong>") {
		t.Fatalf("expected bold HTML, got: %s", chs[1].HTML)
	}

	// 2. Chapter-folder md-folder with images/
	bookDir := filepath.Join(tmp, "輕小說-MD", "嗶哩", "測試分章")
	imgDir := filepath.Join(bookDir, "images")
	_ = os.MkdirAll(imgDir, 0o755)
	_ = os.WriteFile(filepath.Join(bookDir, "001_序章.md"), []byte("# 序章\n\n內容段落\n\n![插圖](images/img_001.jpg)\n\n![x](//evil.com/a.jpg) ![y](data:image/svg+xml,1) ![z](/api/backup/download) ![w](../secret.jpg)\n"), 0o644)
	_ = os.WriteFile(filepath.Join(bookDir, "002_第一章.md"), []byte("# 第一章\n\n第二章正文"), 0o644)
	_ = os.WriteFile(filepath.Join(imgDir, "img_001.jpg"), []byte("JPGDATA"), 0o644)

	scanned, err := library.ScanLocal(tmp)
	if err != nil {
		t.Fatalf("ScanLocal: %v", err)
	}
	var mdFolder *library.Book
	for i := range scanned {
		if scanned[i].Format == "md-folder" {
			mdFolder = &scanned[i]
			break
		}
	}
	if mdFolder == nil || len(mdFolder.ChapterFiles) != 2 || mdFolder.AssetFiles["images/img_001.jpg"] == "" {
		t.Fatalf("expected md-folder book with 2 chapters and image asset, got: %+v", scanned)
	}
	title, body, err := RenderMDFolderChapter(context.Background(), nil, *mdFolder, 0)
	if err != nil || title != "001_序章" || !strings.Contains(body, "/api/books/"+mdFolder.ID+"/md-asset/images/img_001.jpg") {
		t.Fatalf("RenderMDFolderChapter unexpected: title=%q body=%q err=%v", title, body, err)
	}
	for _, bad := range []string{"evil.com", "data:", "/api/backup/download", "secret.jpg"} {
		if strings.Contains(body, bad) {
			t.Fatalf("renderMDImage leaked unsafe URL %q in %s", bad, body)
		}
	}
}

func BenchmarkZipArchiveLookupAndCBZPages(b *testing.B) {
	tmp := b.TempDir()
	cbzPath := filepath.Join(tmp, "bench_300p.cbz")
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for i := 1; i <= 300; i++ {
		w, _ := zw.Create(filepath.ToSlash(filepath.Join("images", string(rune('0'+(i/100)%10))+string(rune('0'+(i/10)%10))+string(rune('0'+i%10))+".jpg")))
		_, _ = w.Write([]byte("x"))
	}
	_ = zw.Close()
	if err := os.WriteFile(cbzPath, buf.Bytes(), 0o644); err != nil {
		b.Fatal(err)
	}
	zc := NewZipCache(nil)
	defer zc.CloseAll()
	book := library.Book{ID: "bench1", Title: "Bench", Format: "cbz", Source: "local", SourceID: cbzPath}
	arch, err := zc.OpenArchive(book)
	if err != nil {
		b.Fatal(err)
	}
	defer arch.Release()
	// Warm CBZ page list
	_, _ = arch.CBZPages()

	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if arch.FindEntry("images/299.jpg") == nil {
			b.Fatal("entry not found")
		}
		pages, files := arch.CBZPages()
		if len(pages) != 300 || len(files) != 300 {
			b.Fatal("unexpected page count")
		}
	}
}

func TestOptionalMetadataAndSpine(t *testing.T) {
	p := filepath.Join(t.TempDir(), "fallback.epub")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	large := strings.Repeat("x", 2<<20+1)
	for name, data := range map[string]string{"META-INF/container.xml": large, "toc.ncx": large, "nav.xhtml": large, "book.opf": `<package><manifest><item id="t" href="toc.ncx" media-type="application/x-dtbncx+xml"/><item id="n" href="nav.xhtml" properties="nav"/><item id="i" href="fake.html" media-type="image/jpeg"/><item id="x" href="extra.htm"/><item id="a" href="a.xhtml"/></manifest><spine><itemref idref="n"/><itemref idref="i"/><itemref idref="x" linear="NO"/><itemref idref="a"/></spine></package>`, "a.xhtml": "正文"} {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = w.Write([]byte(data)); err != nil {
			t.Fatal(err)
		}
	}
	if err = z.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()
	cache := NewZipCache(nil)
	defer cache.CloseAll()
	meta, err := ParseEPUBMeta(cache, library.Book{ID: "fallback", Source: "local", SourceID: p, Format: "epub"})
	if err != nil || len(meta.Chapters) != 1 || meta.Chapters[0].Href != "a.xhtml" || meta.Chapters[0].Title != "第 1 節" {
		t.Fatal(meta, err)
	}
}
