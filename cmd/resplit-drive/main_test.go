package main

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testEPUB(t *testing.T, entries map[string]string) string {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for name, body := range entries {
		f, err := w.Create("OEBPS/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "test.epub")
	if err := os.WriteFile(file, buf.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	return file
}

func TestEPUB3NavOnly(t *testing.T) {
	links := `<a href="../a%20b.xhtml#p"><span>甲</span> &amp; 乙</a><a href="../a%20b.xhtml#q">次標</a><a href="../c.xhtml">丙</a>`
	for _, nav := range []string{links, `<nav epub:type="landmarks"><a href="../c.xhtml">錯誤</a></nav><nav epub:type="toc">` + links + "</nav>"} {
		file := testEPUB(t, map[string]string{
			"content.opf":   `<package version="3.0"><manifest><item id="toc" properties="scripted nav" href="dir/nav.xhtml"/><item id="a" href="a%20b.xhtml"/><item id="c" href="c.xhtml"/></manifest><spine><itemref idref="a"/><itemref idref="c"/></spine></package>`,
			"dir/nav.xhtml": nav, "a b.xhtml": "A", "c.xhtml": "C",
		})
		_, _, chs, err := readEPUBChapters(file, 0)
		if err != nil || len(chs) != 2 || chs[0].Title != "甲 & 乙" || chs[1].Title != "丙" {
			t.Fatalf("%+v, %v", chs, err)
		}
	}
}

func TestMissingSpineEntry(t *testing.T) {
	for _, item := range []string{"", `<item id="bad" href="missing.xhtml"/>`} {
		file := testEPUB(t, map[string]string{"content.opf": `<package><manifest><item id="ok" href="ok.xhtml"/>` + item + `</manifest><spine><itemref idref="ok"/><itemref idref="bad"/></spine></package>`, "ok.xhtml": "ok"})
		_, _, chs, err := readEPUBChapters(file, 0)
		if err == nil || !strings.Contains(err.Error(), "bad") || len(chs) != 0 {
			t.Fatalf("%+v, %v", chs, err)
		}
	}
}

func TestMergeVolumeRestart(t *testing.T) {
	got := mergeAndSortChapters([]parsedChapter{
		{Title: "第1章", Order: 1, BodyHTML: "甲"},
		{Title: "第2章", Order: 2, SpineRank: 1, BodyHTML: "乙"},
		{Title: "第1章", Order: 1, FileRank: 1, BodyHTML: "丙"},
	})
	if len(got) != 3 || got[0].BodyHTML != "甲" || got[1].BodyHTML != "乙" || got[2].BodyHTML != "丙" {
		t.Fatalf("%+v", got)
	}
}

func TestMergeOverlap(t *testing.T) {
	for _, title := range []string{"序章", "第 1 節"} {
		a := parsedChapter{Title: title, BodyHTML: "<p>正文</p>"}
		b := parsedChapter{Title: " " + title, FileRank: 1, BodyHTML: "<img/>正文  ", Images: []embeddedImg{{}}}
		got := mergeAndSortChapters([]parsedChapter{a, b})
		if len(got) != 1 || len(got[0].Images) != 1 || got[0].FileRank != 0 {
			t.Fatalf("%+v", got)
		}
		b.BodyHTML = "其他內容"
		if len(mergeAndSortChapters([]parsedChapter{a, b})) != 2 {
			t.Fatal(title)
		}
		a.BodyHTML, b.BodyHTML = "", ""
		want := 1
		if title == "第 1 節" {
			want = 2
		}
		if len(mergeAndSortChapters([]parsedChapter{a, b})) != want {
			t.Fatal(title)
		}
	}
}

func TestMergeSameFileOccurrences(t *testing.T) {
	for _, body := range []string{"", "正文"} {
		a := parsedChapter{Title: "序章", BodyHTML: body}
		b := a
		b.FileRank = 1
		if got := mergeAndSortChapters([]parsedChapter{a, b, b}); len(got) != 2 {
			t.Fatalf("%+v", got)
		}
	}
}
