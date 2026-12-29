package archiver

import (
	"errors"
	"fmt"
	"html"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"

	"cloud-reader/internal/guard"
)

// ChapterStats tracks dispatched vs successfully fetched chapters.
// Any missing chapter fails the whole volume: it is never uploaded,
// never overwrites the existing file, and never recorded as archived.
type ChapterStats struct {
	Executed       bool             `json:"executed"`
	Expected       int              `json:"expected"`
	Succeeded      int              `json:"succeeded"`
	Failed         int              `json:"failed"`
	Retries        int              `json:"retries,omitempty"`
	FailedChapters []ChapterFailure `json:"failedChapters,omitempty"`
}

type ChapterFailure struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

func newChapterStats(expected int) ChapterStats {
	return ChapterStats{Executed: true, Expected: expected}
}

func (s *ChapterStats) Clone() *ChapterStats {
	if s == nil {
		return nil
	}
	cp := *s
	cp.FailedChapters = append([]ChapterFailure(nil), s.FailedChapters...)
	return &cp
}

func (s *ChapterStats) addFailure(name, reason string) {
	s.Executed = true
	s.Failed++
	if len(s.FailedChapters) < 50 {
		s.FailedChapters = append(s.FailedChapters, ChapterFailure{Name: name, Reason: reason})
	}
}

func (s *ChapterStats) merge(o ChapterStats) {
	if o.Executed {
		s.Executed = true
	}
	s.Expected += o.Expected
	s.Succeeded += o.Succeeded
	s.Failed += o.Failed
	s.Retries += o.Retries
	for _, f := range o.FailedChapters {
		if len(s.FailedChapters) < 50 {
			s.FailedChapters = append(s.FailedChapters, f)
		}
	}
}

func (s ChapterStats) err() error {
	if s.Succeeded >= s.Expected && s.Failed == 0 {
		return nil
	}
	names := make([]string, 0, len(s.FailedChapters))
	for _, f := range s.FailedChapters {
		names = append(names, f.Name+"（"+f.Reason+"）")
	}
	return fmt.Errorf("缺章 %d/%d 章，整卷失敗，未上傳未覆蓋舊檔未標記完成；缺：%s",
		s.Expected-s.Succeeded, s.Expected, strings.Join(names, "、"))
}

var ErrEmptyChapter = errors.New("章節內容為空")

var (
	scriptStyleRe = regexp.MustCompile(`(?is)<(script|style|noscript|head|template|title)\b[^>]*>.*?</(script|style|noscript|head|template|title)>`)
	commentRe     = regexp.MustCompile(`(?s)<!--.*?-->`)
	tagRe         = regexp.MustCompile(`(?s)<[^>]*>`)
	imgTagRe      = regexp.MustCompile(`(?i)<(img|image)\b[^>]*(src|href)\s*=\s*["'][^"']+["']`)
)

// chapterContentRunes counts visible text runes and image tags in chapter
// HTML. Image-only chapters (illustrations) are valid with zero text.
func chapterContentRunes(rawHTML string) (textRunes, images int) {
	images = len(imgTagRe.FindAllString(rawHTML, -1))
	s := commentRe.ReplaceAllString(rawHTML, " ")
	s = scriptStyleRe.ReplaceAllString(s, " ")
	s = tagRe.ReplaceAllString(s, " ")
	s = html.UnescapeString(s)
	for _, r := range s {
		if unicode.IsSpace(r) || r == '\u200b' || r == '\u200c' || r == '\u200d' || r == '\ufeff' || r == '\u00ad' || r == '\u2060' {
			continue
		}
		textRunes++
	}
	return textRunes, images
}

// validateChapterHTML rejects empty/placeholder chapter bodies so they
// enter the retry path instead of being silently skipped or packaged.
func validateChapterHTML(rawHTML string) error {
	// Normalize legitimate source URLs (including root-relative and lazy images)
	// before applying the reader's stricter URL policy.
	body, _ := rewriteChapterImages(rawHTML, func(c imageCandidate) string {
		if !c.Ignored {
			for _, src := range c.URLs {
				u, err := url.Parse(src)
				if err == nil && (u.Scheme == "http" || u.Scheme == "https" || u.Scheme == "") && (u.Path != "" || u.Host != "") {
					return `<img src="illustration.jpg">`
				}
			}
		}
		return ""
	})
	return validateChapterBody(guard.Clean(body))
}

var blockedChapter = regexp.MustCompile(`(?i)請(?:先)?登[入錄]|请(?:先)?登[录入]|登[入錄录]後閱讀|登录后阅读|vip章[節节]|需[訂订][閱阅]|accessdenied|cloudflare|403forbidden|captcha`)

func validateChapterBody(rawHTML string) error {
	text, images := chapterContentRunes(rawHTML)
	if images >= 1 {
		return nil
	}
	if text < 60 {
		visible := html.UnescapeString(tagRe.ReplaceAllString(rawHTML, ""))
		if blockedChapter.MatchString(strings.Join(strings.Fields(visible), "")) {
			return fmt.Errorf("%w（登入、訂閱或存取限制提示）", ErrEmptyChapter)
		}
	}
	if text < 5 {
		return fmt.Errorf("%w（正文 %d 字、圖片 %d 張）", ErrEmptyChapter, text, images)
	}
	return nil
}

func isRateLimitErr(err error) bool {
	if err == nil {
		return false
	}
	s := err.Error()
	return strings.Contains(s, "RATE") || strings.Contains(s, "429") ||
		strings.Contains(s, "過於頻繁") || strings.Contains(s, "timeout") || strings.Contains(s, "deadline")
}

// checkEPUBOverwrite compares the new EPUB against an existing local
// destination file, if any. No local file (e.g. Drive-only) passes;
// an existing but unparseable local file fails closed.
func (m *Manager) checkEPUBOverwrite(newPath, subPath, filename string) error {
	dst := filepath.Join(m.archive, filepath.FromSlash(subPath), filename)
	if _, err := os.Stat(dst); err != nil {
		return nil
	}
	oldInfo, err := InspectEPUB(dst)
	if err != nil {
		return fmt.Errorf("覆蓋保護：舊檔無法解析（%v），拒絕覆蓋未上傳", err)
	}
	newInfo, err := InspectEPUB(newPath)
	if err != nil {
		return err
	}
	return checkOverwrite(newInfo, oldInfo)
}

func (m *Manager) checkTextOverwrite(newText, subPath, filename string) error {
	dst := filepath.Join(m.archive, filepath.FromSlash(subPath), filename)
	b, err := os.ReadFile(dst)
	if err != nil {
		return nil
	}
	oldRunes := len([]rune(string(b)))
	newRunes := len([]rune(newText))
	if oldRunes >= 500 && oldRunes-newRunes >= 500 && float64(newRunes) < 0.85*float64(oldRunes) {
		return fmt.Errorf("覆蓋保護：新檔 %d 字遠少於舊檔 %d 字，拒絕覆蓋未上傳", newRunes, oldRunes)
	}
	return nil
}
