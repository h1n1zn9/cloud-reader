package reader

import (
	"context"
	"fmt"
	"html"
	"io"
	"os"
	"regexp"
	"strings"
	"unicode/utf8"

	"cloud-reader/internal/gdrive"
	"cloud-reader/internal/library"
)

type TXTChapter struct {
	Index int    `json:"index"`
	Title string `json:"title"`
	HTML  string `json:"-"`
}

var txtHeadingRe = regexp.MustCompile(`^\s*(?:第[零〇一二三四五六七八九十百千萬兩0-9]+[章回話節卷部集篇].*|序章.*|楔子.*|終章.*|尾聲.*|番外.*|後記.*|Prologue.*|Epilogue.*|Chapter\s+[0-9]+.*)$`)

func LoadTXTChapters(ctx context.Context, drive *gdrive.Client, book library.Book) ([]TXTChapter, error) {
	var raw []byte
	var err error
	const maxTXT = 16 << 20 // 16 MB safety cap

	switch book.Source {
	case "gdrive":
		if drive == nil {
			return nil, fmt.Errorf("google drive not configured")
		}
		rc, _, _, errOpen := drive.OpenStream(ctx, book.SourceID)
		if errOpen != nil {
			return nil, errOpen
		}
		defer rc.Close()
		raw, err = io.ReadAll(io.LimitReader(rc, maxTXT))
	case "local":
		f, errOpen := os.Open(book.SourceID)
		if errOpen != nil {
			return nil, errOpen
		}
		defer f.Close()
		raw, err = io.ReadAll(io.LimitReader(f, maxTXT))
	default:
		return nil, fmt.Errorf("unsupported source: %s", book.Source)
	}
	if err != nil {
		return nil, err
	}

	text := strings.TrimPrefix(string(raw), "\uFEFF")
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	lines := strings.Split(text, "\n")

	type rawCh struct {
		title string
		lines []string
	}
	var chapters []rawCh
	cur := rawCh{title: "開始"}

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" && utf8.RuneCountInString(trimmed) <= 45 && txtHeadingRe.MatchString(trimmed) {
			if len(cur.lines) > 0 {
				chapters = append(chapters, cur)
			}
			cur = rawCh{title: trimmed}
			continue
		}
		cur.lines = append(cur.lines, line)
	}
	if len(cur.lines) > 0 || len(chapters) == 0 {
		chapters = append(chapters, cur)
	}

	// If no headings were matched and text is long, split into readable ~10,000-rune chunks
	if len(chapters) == 1 && utf8.RuneCountInString(text) > 12000 {
		chapters = nil
		var buf []string
		runeCount := 0
		part := 1
		for _, line := range lines {
			buf = append(buf, line)
			runeCount += utf8.RuneCountInString(line)
			if runeCount >= 10000 {
				chapters = append(chapters, rawCh{
					title: fmt.Sprintf("第 %d 節", part),
					lines: buf,
				})
				buf = nil
				runeCount = 0
				part++
			}
		}
		if len(buf) > 0 {
			chapters = append(chapters, rawCh{
				title: fmt.Sprintf("第 %d 節", part),
				lines: buf,
			})
		}
	}

	out := make([]TXTChapter, len(chapters))
	for i, ch := range chapters {
		var sb strings.Builder
		sb.WriteString("<h2>")
		sb.WriteString(html.EscapeString(ch.title))
		sb.WriteString("</h2>\n")
		for _, ln := range ch.lines {
			t := strings.TrimSpace(ln)
			if t == "" {
				continue
			}
			sb.WriteString("<p>")
			sb.WriteString(html.EscapeString(t))
			sb.WriteString("</p>\n")
		}
		out[i] = TXTChapter{
			Index: i,
			Title: ch.title,
			HTML:  sb.String(),
		}
	}
	return out, nil
}
