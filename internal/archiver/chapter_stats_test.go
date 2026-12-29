package archiver

import (
	"errors"
	"strings"
	"testing"
)

func TestValidateChapterHTML(t *testing.T) {
	for _, empty := range []string{"", "  ", "<p></p>", "<script>var x=1</script>", "<p>&nbsp;　</p>", `<img width="1" height="1" src="a.png">`, `<img style="display:none" src="a.jpg">`, `<img src="tracker.jpg">`, `<img src="javascript:bad()">`, "<script>unclosed malicious script", "請先登入後閱讀", "VIP 章節需訂閱", "403 Forbidden", "access denied", "Cloudflare captcha"} {
		if err := validateChapterHTML(empty); !errors.Is(err, ErrEmptyChapter) {
			t.Fatalf("empty %q should fail: %v", empty, err)
		}
	}
	if err := validateChapterHTML("<p>這是正文內容啊</p>"); err != nil {
		t.Fatalf("text chapter: %v", err)
	}
	if err := validateChapterHTML(`<div><img src="/a.jpg"></div>`); err != nil {
		t.Fatalf("image-only chapter must pass: %v", err)
	}
}

func TestChapterStatsErr(t *testing.T) {
	s := newChapterStats(17)
	s.Succeeded = 5
	for _, n := range []string{"第一章", "第二章"} {
		s.addFailure(n, "空內容")
	}
	err := s.err()
	if err == nil || !strings.Contains(err.Error(), "缺章 12/17") || !strings.Contains(err.Error(), "第一章") {
		t.Fatalf("incomplete must error listing missing: %v", err)
	}
	ok := newChapterStats(3)
	ok.Succeeded = 3
	if ok.err() != nil {
		t.Fatalf("complete: %v", ok.err())
	}
	var notRun *ChapterStats
	if notRun.Clone() != nil {
		t.Fatal("nil clone")
	}
	cp := s.Clone()
	cp.FailedChapters[0].Name = "x"
	if s.FailedChapters[0].Name == "x" {
		t.Fatal("clone shares slice")
	}
}

func TestCheckOverwrite(t *testing.T) {
	old := EPUBInfo{Chapters: 17, TextRunes: 45000}
	if err := checkOverwrite(EPUBInfo{Chapters: 5, TextRunes: 7311}, old); err == nil {
		t.Fatal("17->5 chapters must be rejected")
	}
	if err := checkOverwrite(EPUBInfo{Chapters: 17, TextRunes: 44000}, old); err != nil {
		t.Fatalf("similar size must pass: %v", err)
	}
	if err := checkOverwrite(EPUBInfo{Chapters: 17, TextRunes: 20000}, old); err == nil {
		t.Fatal("text collapse must be rejected")
	}
}

func TestValidateEPUBChapters(t *testing.T) {
	good := writeTestEPUB(t, "../Images/img_001.png", true)
	if err := ValidateEPUBChapters(good, 1, 1); err != nil {
		t.Fatalf("1 chapter: %v", err)
	}
	if err := ValidateEPUBChapters(good, 1, 17); err == nil {
		t.Fatal("chapter count mismatch must fail")
	}
	info, err := InspectEPUB(good)
	if err != nil || info.Chapters != 1 || info.Images != 1 {
		t.Fatalf("inspect: %+v %v", info, err)
	}
}
