package reader

import (
	"context"
	"fmt"
	"html"

	"net/url"
	"os"
	"path"
	"regexp"
	"strings"

	"cloud-reader/internal/gdrive"
	"cloud-reader/internal/library"
)

type MDChapter struct {
	Index int    `json:"index"`
	Title string `json:"title"`
	HTML  string `json:"-"`
}

func readRefBytes(ctx context.Context, drive *gdrive.Client, source, id string, maxBytes int64) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = 16 << 20
	}
	switch source {
	case "gdrive":
		if drive == nil {
			return nil, fmt.Errorf("google drive not configured")
		}
		rc, _, _, err := drive.OpenStream(ctx, id)
		if err != nil {
			return nil, err
		}
		defer rc.Close()
		return ReadAllWithLimit(rc, maxBytes)
	case "local":
		f, err := os.Open(id)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		return ReadAllWithLimit(f, maxBytes)
	default:
		return nil, fmt.Errorf("unsupported source: %s", source)
	}
}

// LoadMDSingleChapters reads a single .md novel and splits chapters by # or ## headings.
func LoadMDSingleChapters(ctx context.Context, drive *gdrive.Client, book library.Book) ([]MDChapter, error) {
	raw, err := readRefBytes(ctx, drive, book.Source, book.SourceID, 16<<20)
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
	cur := rawCh{title: book.Title}

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "## ") || strings.HasPrefix(trimmed, "# ") {
			heading := strings.TrimSpace(strings.TrimLeft(trimmed, "#"))
			if heading != "" {
				if len(cur.lines) > 0 {
					chapters = append(chapters, cur)
				}
				cur = rawCh{title: heading}
				continue
			}
		}
		cur.lines = append(cur.lines, line)
	}
	if len(cur.lines) > 0 || len(chapters) == 0 {
		chapters = append(chapters, cur)
	}

	out := make([]MDChapter, len(chapters))
	for i, ch := range chapters {
		bodyHTML := RenderMarkdownToHTML(strings.Join(ch.lines, "\n"), book.ID)
		out[i] = MDChapter{
			Index: i,
			Title: ch.title,
			HTML:  "<h2>" + html.EscapeString(ch.title) + "</h2>\n" + bodyHTML,
		}
	}
	return out, nil
}

// RenderMDFolderChapter streams ONLY the requested single chapter .md from an md-folder novel book!
func RenderMDFolderChapter(ctx context.Context, drive *gdrive.Client, book library.Book, idx int) (string, string, error) {
	if idx < 0 || idx >= len(book.ChapterFiles) {
		return "", "", fmt.Errorf("chapter out of range")
	}
	cf := book.ChapterFiles[idx]
	raw, err := readRefBytes(ctx, drive, book.Source, cf.ID, 8<<20)
	if err != nil {
		return "", "", err
	}
	title := strings.TrimSuffix(cf.Name, path.Ext(cf.Name))
	text := strings.TrimPrefix(string(raw), "\uFEFF")
	bodyHTML := RenderMarkdownToHTML(text, book.ID)
	return title, bodyHTML, nil
}

var (
	mdImgRe    = regexp.MustCompile(`!\[([^\]]*)\]\(([^)]+)\)`)
	mdBoldRe   = regexp.MustCompile(`\*\*([^*]+)\*\*`)
	mdItalicRe = regexp.MustCompile(`\*([^*]+)\*`)
)

// RenderMarkdownToHTML converts light-novel Markdown into clean reader HTML,
// rewriting relative image links (e.g. images/img_001.jpg) to /api/books/{id}/md-asset/...
func RenderMarkdownToHTML(md, bookID string) string {
	md = strings.ReplaceAll(md, "\r\n", "\n")
	md = strings.ReplaceAll(md, "\r", "\n")
	lines := strings.Split(md, "\n")

	var sb strings.Builder
	for _, rawLine := range lines {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		if line == "---" || line == "***" || line == "___" {
			sb.WriteString("<hr/>\n")
			continue
		}
		if strings.HasPrefix(line, "### ") {
			sb.WriteString("<h3>" + formatMDInline(line[4:], bookID) + "</h3>\n")
			continue
		}
		if strings.HasPrefix(line, "## ") {
			sb.WriteString("<h2>" + formatMDInline(line[3:], bookID) + "</h2>\n")
			continue
		}
		if strings.HasPrefix(line, "# ") {
			sb.WriteString("<h1>" + formatMDInline(line[2:], bookID) + "</h1>\n")
			continue
		}
		if strings.HasPrefix(line, "> ") {
			sb.WriteString("<blockquote>" + formatMDInline(line[2:], bookID) + "</blockquote>\n")
			continue
		}
		// Standalone image line
		if matches := mdImgRe.FindAllStringSubmatch(line, -1); len(matches) > 0 && strings.TrimSpace(mdImgRe.ReplaceAllString(line, "")) == "" {
			for _, m := range matches {
				sb.WriteString(renderMDImage(m[1], m[2], bookID) + "\n")
			}
			continue
		}
		sb.WriteString("<p>" + formatMDInline(line, bookID) + "</p>\n")
	}
	return sb.String()
}

func formatMDInline(s, bookID string) string {
	// Replace images first via placeholder so escaping doesn't corrupt tags
	var imgTags []string
	replaced := mdImgRe.ReplaceAllStringFunc(s, func(match string) string {
		sub := mdImgRe.FindStringSubmatch(match)
		if len(sub) != 3 {
			return match
		}
		idx := len(imgTags)
		imgTags = append(imgTags, renderMDImage(sub[1], sub[2], bookID))
		return fmt.Sprintf("\x00IMG%d\x00", idx)
	})

	out := html.EscapeString(replaced)
	out = mdBoldRe.ReplaceAllString(out, "<strong>$1</strong>")
	out = mdItalicRe.ReplaceAllString(out, "<em>$1</em>")
	for i, tag := range imgTags {
		out = strings.ReplaceAll(out, fmt.Sprintf("\x00IMG%d\x00", i), tag)
	}
	return out
}

var hexEscape = regexp.MustCompile(`%[a-fA-F0-9]{2}`)

func renderMDImage(alt, rawURL, bookID string) string {
	u := strings.TrimSpace(rawURL)
	if u == "" || strings.ContainsAny(u, "\x00\r\n\t\\") || strings.HasPrefix(u, "//") || strings.HasPrefix(u, "/") {
		return ""
	}
	parsed, err := url.Parse(u)
	if err != nil && !strings.Contains(u, ":") {
		var fixed strings.Builder
		for i, c := range u {
			if c == '%' && (i+3 > len(u) || !hexEscape.MatchString(u[i:i+3])) {
				fixed.WriteString("%25")
			} else {
				fixed.WriteRune(c)
			}
		}
		parsed, err = url.Parse(fixed.String())
	}
	if err != nil {
		return ""
	}
	if parsed.Scheme != "" {
		if !strings.EqualFold(parsed.Scheme, "http") && !strings.EqualFold(parsed.Scheme, "https") {
			return ""
		}
	} else if parsed.Host != "" {
		return ""
	} else {
		if strings.ContainsAny(parsed.Path, "\x00\r\n\t\\") || path.IsAbs(parsed.Path) {
			return ""
		}
		clean := path.Clean(parsed.Path)
		if clean == "" || clean == "." || strings.HasPrefix(clean, "..") || strings.HasPrefix(strings.ToLower(clean), "api/") {
			return ""
		}
		u = "/api/books/" + bookID + "/md-asset/" + escapePathSegments(clean)
	}
	return fmt.Sprintf(`<img src="%s" alt="%s"/>`, html.EscapeString(u), html.EscapeString(alt))
}

var (
	htmlBlockBreakRe = regexp.MustCompile(`(?i)</?(?:p|div|br|h[1-6]|li|blockquote|hr|article|section)[^>]*>`)
	htmlAnyTagRe     = regexp.MustCompile(`(?s)<[^>]+>`)
)

// HTMLToMarkdown converts sanitized chapter HTML into clean readable Markdown,
// preserving inline image placeholders (already replaced with ![illustration](path) beforehand).
func HTMLToMarkdown(rawHTML string) string {
	s := strings.ReplaceAll(rawHTML, "\r\n", "\n")
	s = htmlBlockBreakRe.ReplaceAllString(s, "\n\n")
	s = htmlAnyTagRe.ReplaceAllString(s, "")
	s = html.UnescapeString(s)

	var out []string
	for _, ln := range strings.Split(s, "\n") {
		t := strings.TrimSpace(ln)
		if t == "" {
			continue
		}
		out = append(out, t)
	}
	return strings.Join(out, "\n\n")
}
