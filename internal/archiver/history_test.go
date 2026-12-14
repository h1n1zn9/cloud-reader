package archiver

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"cloud-reader/internal/config"
	"cloud-reader/internal/sources"
)

func TestArchiveHistoryAndRangeSuffix(t *testing.T) {
	dir := t.TempDir()
	cfg := &config.Config{DataDir: dir}
	srcMgr, err := sources.NewManager(dir, "plugin-runner/runner.mjs")
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer srcMgr.ShutdownRunner()

	am := NewManager(cfg, srcMgr, nil)
	key := MakeBookKey(1827634460, "https://example.com/n/42", "Demo Novel")
	am.recordChapterArchived(key, "Demo Novel", "https://example.com/n/42/ch1")
	am.recordChapterArchived(key, "Demo Novel", "https://example.com/n/42/ch2")

	// Reload from disk and verify persistence
	am.ReloadHistory()
	rec := am.GetHistory(key)
	if rec.Count != 2 || !rec.ArchivedURLs["https://example.com/n/42/ch1"] || !rec.ArchivedURLs["https://example.com/n/42/ch2"] {
		t.Fatalf("unexpected history after reload: %+v", rec)
	}

	// Verify rangeSuffix helper
	sufDefault := rangeSuffix(StartRequest{
		Chapters: []ChapterInput{{Index: 1}, {Index: 20}},
	})
	if sufDefault != "" {
		t.Fatalf("expected empty suffix for default start=1, got %q", sufDefault)
	}
	sufRange := rangeSuffix(StartRequest{
		StartFrom: 21,
		EndAt:     40,
		Chapters:  []ChapterInput{{Index: 21}, {Index: 40}},
	})
	if sufRange != "_ch021-040" {
		t.Fatalf("expected _ch021-040, got %q", sufRange)
	}
}

func TestStreamingBase64UploadExactContentLengthAndPayload(t *testing.T) {
	dir := t.TempDir()
	sample := bytes.Repeat([]byte("CloudReader-Streaming-Base64-Test-Payload-\x00\xff\x80!"), 4096) // ~192 KB
	srcFile := filepath.Join(dir, "sample.epub")
	if err := os.WriteFile(srcFile, sample, 0o644); err != nil {
		t.Fatal(err)
	}

	var gotContentLen int64
	var gotBody []byte
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotContentLen = r.ContentLength
		var req struct {
			Secret     string `json:"secret"`
			FolderID   string `json:"folderId"`
			SubPath    string `json:"subPath"`
			Filename   string `json:"filename"`
			MimeType   string `json:"mimeType"`
			DataBase64 string `json:"dataBase64"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode streamed json: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if req.Secret != "sec-123" || req.FolderID != "fld-456" || req.SubPath != "輕小說-EPUB/來源/書名" || req.Filename != "test.epub" {
			t.Errorf("unexpected metadata: %+v", req)
		}
		dec, err := base64.StdEncoding.DecodeString(req.DataBase64)
		if err != nil {
			t.Errorf("decode base64: %v", err)
		}
		gotBody = dec
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer ts.Close()

	cfg := &config.Config{
		DataDir:            dir,
		GDriveUploadURL:    ts.URL,
		GDriveUploadSecret: "sec-123",
		GDriveFolderID:     "fld-456",
	}
	srcMgr, err := sources.NewManager(dir, "plugin-runner/runner.mjs")
	if err != nil {
		t.Fatal(err)
	}
	defer srcMgr.ShutdownRunner()

	am := NewManager(cfg, srcMgr, nil)
	if err := am.uploadViaAppsScript(context.Background(), srcFile, "輕小說-EPUB/來源/書名", "test.epub", "application/epub+zip"); err != nil {
		t.Fatalf("uploadViaAppsScript: %v", err)
	}
	if gotContentLen <= 0 {
		t.Fatalf("expected explicit positive Content-Length, got %d", gotContentLen)
	}
	if !bytes.Equal(gotBody, sample) {
		t.Fatalf("decoded payload mismatch: got %d bytes, want %d bytes", len(gotBody), len(sample))
	}
}

func TestExtractVolumeLabelAndGrouping(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"0001 | 第一卷 序章", "第01卷"},
		{"0005 | 第一卷 第三章 校長的高速巴結手", "第01卷"},
		{"0038 | 第四卷下 序章", "第04卷下"},
		{"0045 | 第四卷-after 序章", "第04卷-after"},
		{"0090 | 第十卷 第一章", "第10卷"},
		{"0125 | 第二十六卷 終章", "第26卷"},
		{"0020 | 第4.5卷 番外", "第04.5卷"},
		{"第2集 序章", "第02集"},
		{"Vol.3 Chapter 1", "第03卷"},
		{"卷九 終章", "第09卷"},
		{"0130 | 短篇集 某個假日", "短篇集"},
		{"0140 | 外傳 第一章", "外傳"},
		{"0001 | Ep.１ 插圖", "Ep.01"},
		{"0243 | Alter.２ ─魔法少女女王☆蕾娜─ 插圖", "Alter.02"},
		{"0074 | ４.５ -after- 序章", "第04.5卷"},
		{"0121 | 前日譚 -another- 一步登天的結界魔術師〈上〉 序章", "前日譚〈上〉"},
		{"0121 | SSS短篇集 特典", "SSS短篇集"},
		{"0181 | ８.５ 畫集特典", "第08.5卷"},
		{"0211 | 結１ Yui's story ８", "結01"},
		{"0238 | DB特典 高三篇 新１ Prelude", "新01"},
		{"0541 | Web番外 王龍王討伐篇 １話", "Web番外_王龍王討伐篇"},
		{"0556 | Special book 短篇", "Special book"},
		{"0001 | 單行本 插圖", "單行本"},
		{"第1章 初遇", ""},
		{"序章", ""},
	}
	for _, tc := range cases {
		if got := ExtractVolumeLabel(tc.in); got != tc.want {
			t.Errorf("ExtractVolumeLabel(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	chs := []ChapterInput{
		{Index: 1, Name: "0001 | 第一卷 序章"},
		{Index: 2, Name: "0002 | 第一卷 第一章"},
		{Index: 3, Name: "插圖"}, // unlabeled chapter inherits 第01卷
		{Index: 4, Name: "0004 | 第二卷 序章"},
		{Index: 5, Name: "0005 | 第二卷 第一章"},
		{Index: 6, Name: "0006 | 第四卷-after 序章"},
	}
	groups, hasVols := GroupChaptersByVolume(chs)
	if !hasVols || len(groups) != 3 {
		t.Fatalf("expected 3 volume groups, got hasVols=%v len=%d (%+v)", hasVols, len(groups), groups)
	}
	if groups[0].Label != "第01卷" || len(groups[0].Chapters) != 3 {
		t.Fatalf("unexpected group 0: %+v", groups[0])
	}
	if groups[1].Label != "第02卷" || len(groups[1].Chapters) != 2 {
		t.Fatalf("unexpected group 1: %+v", groups[1])
	}
	if groups[2].Label != "第04卷-after" || len(groups[2].Chapters) != 1 {
		t.Fatalf("unexpected group 2: %+v", groups[2])
	}

	// Pure web novel without volume labels -> hasVols=false
	webChs := []ChapterInput{{Index: 1, Name: "第1話 開始"}, {Index: 2, Name: "第2話 繼續"}}
	wGroups, wHas := GroupChaptersByVolume(webChs)
	if wHas || len(wGroups) != 1 {
		t.Fatalf("expected no volumes for web novel, got hasVols=%v len=%d", wHas, len(wGroups))
	}

	// VolumeLabel takes precedence in rangeSuffix
	if suf := rangeSuffix(StartRequest{VolumeLabel: "第03卷", Chapters: []ChapterInput{{Index: 21}}}); suf != "_第03卷" {
		t.Fatalf("expected _第03卷, got %q", suf)
	}
}

func TestStripLeadingDuplicateTitle(t *testing.T) {
	// Linovelib plugin wraps chapter in <article><h3>name</h3><p>body</p></article>
	in := `<article><h3>0005 | 第一卷 第三章 校長的高速巴結手</h3><p>起先奧隆以為是自己太焦急。</p></article>`
	got := StripLeadingDuplicateTitleHTML(in, "0005 | 第一卷 第三章 校長的高速巴結手")
	want := `<article><p>起先奧隆以為是自己太焦急。</p></article>`
	if got != want {
		t.Fatalf("StripLeadingDuplicateTitleHTML:\n got: %q\nwant: %q", got, want)
	}

	// Also strips duplicate heading without volume prefix
	in2 := `<h2>第三章 校長的高速巴結手</h2><p>正文內容</p>`
	got2 := StripLeadingDuplicateTitleHTML(in2, "0005 | 第一卷 第三章 校長的高速巴結手")
	if got2 != `<p>正文內容</p>` {
		t.Fatalf("StripLeadingDuplicateTitleHTML stripped-vol mismatch: %q", got2)
	}

	// Does not strip non-matching first paragraph
	in3 := `<p>起先奧隆以為是自己太焦急。</p>`
	if got3 := StripLeadingDuplicateTitleHTML(in3, "0005 | 第一卷 第三章 校長的高速巴結手"); got3 != in3 {
		t.Fatalf("should not strip body paragraph, got %q", got3)
	}

	// Markdown dedup
	mdIn := "### 0005 | 第一卷 第三章 校長的高速巴結手\n\n正文第一段"
	if gotMD := StripLeadingDuplicateTitleMD(mdIn, "0005 | 第一卷 第三章 校長的高速巴結手"); gotMD != "正文第一段" {
		t.Fatalf("StripLeadingDuplicateTitleMD mismatch: %q", gotMD)
	}
}
