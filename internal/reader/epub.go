package reader

import (
	"cloud-reader/internal/guard"
	"context"
	"encoding/xml"
	"fmt"
	"html"
	"io"
	"net/url"
	"path"
	"regexp"
	"strings"

	"cloud-reader/internal/library"
)

type EPUBChapter struct {
	Index int    `json:"index"`
	Title string `json:"title"`
	Href  string `json:"href"`
}

type EPUBMeta struct {
	Title     string        `json:"title"`
	Author    string        `json:"author"`
	CoverPath string        `json:"coverPath,omitempty"`
	Chapters  []EPUBChapter `json:"chapters"`
}

func ParseEPUBMeta(zc *ZipCache, book library.Book) (*EPUBMeta, error) {
	return ParseEPUBMetaContext(context.Background(), zc, book)
}

func ParseEPUBMetaContext(ctx context.Context, zc *ZipCache, book library.Book) (*EPUBMeta, error) {
	arch, err := zc.OpenArchive(book)
	if arch != nil {
		defer arch.Release()
	}
	if err != nil {
		return nil, err
	}
	zr := arch.Reader

	opfPath := "OEBPS/content.opf"
	if cf := arch.FindEntry("META-INF/container.xml"); cf != nil {
		b, _, err := arch.ReadEntryBytes(ctx, cf, 2<<20)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var container struct {
			Rootfiles []struct {
				FullPath string `xml:"full-path,attr"`
			} `xml:"rootfiles>rootfile"`
		}
		if err == nil && xml.Unmarshal(b, &container) == nil && len(container.Rootfiles) > 0 && container.Rootfiles[0].FullPath != "" {
			opfPath = container.Rootfiles[0].FullPath
		}
	}

	opfFile := arch.FindEntry(opfPath)
	if opfFile == nil {
		// Fallback: locate any .opf file
		for _, f := range zr.File {
			if strings.HasSuffix(strings.ToLower(f.Name), ".opf") {
				opfFile = f
				opfPath = f.Name
				break
			}
		}
	}
	if opfFile == nil {
		return nil, fmt.Errorf("OPF file not found in EPUB")
	}

	opfBytes, _, err := arch.ReadEntryBytes(ctx, opfFile, 4<<20)
	if err != nil {
		return nil, err
	}

	var pkg struct {
		Metadata struct {
			Title   string `xml:"title"`
			Creator string `xml:"creator"`
			Metas   []struct {
				Name    string `xml:"name,attr"`
				Content string `xml:"content,attr"`
			} `xml:"meta"`
		} `xml:"metadata"`
		Manifest struct {
			Items []struct {
				ID         string `xml:"id,attr"`
				Href       string `xml:"href,attr"`
				MediaType  string `xml:"media-type,attr"`
				Properties string `xml:"properties,attr"`
			} `xml:"item"`
		} `xml:"manifest"`
		Spine struct {
			Toc      string `xml:"toc,attr"`
			Itemrefs []struct {
				Linear string `xml:"linear,attr"`
				IDRef  string `xml:"idref,attr"`
			} `xml:"itemref"`
		} `xml:"spine"`
	}
	if err := xml.Unmarshal(opfBytes, &pkg); err != nil {
		return nil, fmt.Errorf("parse OPF xml: %w", err)
	}

	opfDir := path.Dir(strings.ReplaceAll(opfPath, "\\", "/"))
	if opfDir == "." {
		opfDir = ""
	}
	resolveRel := func(href string) string {
		if unesc, err := url.PathUnescape(href); err == nil {
			href = unesc
		}
		if hash := strings.IndexByte(href, '#'); hash >= 0 {
			href = href[:hash]
		}
		if opfDir == "" {
			return strings.TrimPrefix(path.Clean(href), "/")
		}
		return strings.TrimPrefix(path.Clean(opfDir+"/"+href), "/")
	}

	type manifestItem struct {
		Href       string
		MediaType  string
		Properties string
	}
	manifest := make(map[string]manifestItem, len(pkg.Manifest.Items))
	var coverID, coverPath, navPath, ncxPath string

	for _, m := range pkg.Metadata.Metas {
		if strings.EqualFold(m.Name, "cover") && m.Content != "" {
			coverID = m.Content
		}
	}

	for _, it := range pkg.Manifest.Items {
		full := resolveRel(it.Href)
		manifest[it.ID] = manifestItem{
			Href:       full,
			MediaType:  it.MediaType,
			Properties: it.Properties,
		}
		props := " " + it.Properties + " "
		if strings.Contains(props, " cover-image ") {
			coverPath = full
		}
		if strings.Contains(props, " nav ") {
			navPath = full
		}
		if it.MediaType == "application/x-dtbncx+xml" || (pkg.Spine.Toc != "" && it.ID == pkg.Spine.Toc) {
			ncxPath = full
		}
	}

	if coverPath == "" && coverID != "" {
		if it, ok := manifest[coverID]; ok {
			coverPath = it.Href
		}
	}
	if coverPath == "" {
		for _, it := range pkg.Manifest.Items {
			if strings.HasPrefix(it.MediaType, "image/") &&
				(strings.Contains(strings.ToLower(it.ID), "cover") || strings.Contains(strings.ToLower(it.Href), "cover")) {
				coverPath = resolveRel(it.Href)
				break
			}
		}
	}
	if coverPath == "" {
		// Last fallback: first image in manifest
		for _, it := range pkg.Manifest.Items {
			if strings.HasPrefix(it.MediaType, "image/") {
				coverPath = resolveRel(it.Href)
				break
			}
		}
	}

	// Build href -> title map from NCX or NAV
	tocTitles := make(map[string]string)
	if ncxPath != "" {
		if nf := arch.FindEntry(ncxPath); nf != nil {
			nb, _, err := arch.ReadEntryBytes(ctx, nf, 2<<20)
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if err == nil {
				parseNCXTitles(nb, path.Dir(ncxPath), tocTitles)
			}
		}
	}
	if len(tocTitles) == 0 && navPath != "" {
		if nf := arch.FindEntry(navPath); nf != nil {
			nb, _, err := arch.ReadEntryBytes(ctx, nf, 2<<20)
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if err == nil {
				parseNavTitles(string(nb), path.Dir(navPath), tocTitles)
			}
		}
	}

	title := strings.TrimSpace(pkg.Metadata.Title)
	if title == "" {
		title = book.Title
	}

	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	var linear, supplemental, nav []manifestItem
	for _, ref := range pkg.Spine.Itemrefs {
		it, ok := manifest[ref.IDRef]
		if !ok {
			continue
		}
		media := strings.ToLower(strings.TrimSpace(it.MediaType))
		ext := strings.ToLower(path.Ext(it.Href))
		if media != "application/xhtml+xml" && media != "text/html" && !(media == "" && (ext == ".htm" || ext == ".html" || ext == ".xhtml")) {
			continue
		}
		props := " " + strings.Join(strings.Fields(it.Properties), " ") + " "
		switch {
		case strings.Contains(props, " cover-image "):
			continue
		case strings.Contains(props, " nav "):
			nav = append(nav, it)
		case strings.EqualFold(ref.Linear, "no"):
			supplemental = append(supplemental, it)
		default:
			linear = append(linear, it)
		}
	}
	if len(linear) == 0 {
		linear = supplemental
	}
	if len(linear) == 0 {
		linear = nav
	}
	var chapters []EPUBChapter
	for _, it := range linear {
		chTitle := tocTitles[it.Href]
		if chTitle == "" {
			chTitle = fmt.Sprintf("第 %d 節", len(chapters)+1)
		}
		chapters = append(chapters, EPUBChapter{
			Index: len(chapters),
			Title: chTitle,
			Href:  it.Href,
		})
	}

	return &EPUBMeta{
		Title:     title,
		Author:    strings.TrimSpace(pkg.Metadata.Creator),
		CoverPath: coverPath,
		Chapters:  chapters,
	}, nil
}

type ncxNavPoint struct {
	Label   string `xml:"navLabel>text"`
	Content struct {
		Src string `xml:"src,attr"`
	} `xml:"content"`
	Children []ncxNavPoint `xml:"navPoint"`
}

func parseNCXTitles(data []byte, ncxDir string, out map[string]string) {
	var ncx struct {
		NavMap struct {
			Points []ncxNavPoint `xml:"navPoint"`
		} `xml:"navMap"`
	}
	if xml.Unmarshal(data, &ncx) != nil {
		return
	}
	var walk func(pts []ncxNavPoint)
	walk = func(pts []ncxNavPoint) {
		for _, pt := range pts {
			src := pt.Content.Src
			if hash := strings.IndexByte(src, '#'); hash >= 0 {
				src = src[:hash]
			}
			if unesc, err := url.PathUnescape(src); err == nil {
				src = unesc
			}
			var full string
			if ncxDir == "" || ncxDir == "." {
				full = strings.TrimPrefix(path.Clean(src), "/")
			} else {
				full = strings.TrimPrefix(path.Clean(ncxDir+"/"+src), "/")
			}
			lbl := strings.TrimSpace(pt.Label)
			if full != "" && lbl != "" {
				if _, exists := out[full]; !exists {
					out[full] = lbl
				}
			}
			if len(pt.Children) > 0 {
				walk(pt.Children)
			}
		}
	}
	walk(ncx.NavMap.Points)
}

var navAnchorRe = regexp.MustCompile(`(?is)<a[^>]*href\s*=\s*["']([^"']+)["'][^>]*>(.*?)</a>`)
var stripTagsRe = regexp.MustCompile(`(?s)<[^>]+>`)

func parseNavTitles(navHTML, navDir string, out map[string]string) {
	matches := navAnchorRe.FindAllStringSubmatch(navHTML, -1)
	for _, m := range matches {
		href := m[1]
		if hash := strings.IndexByte(href, '#'); hash >= 0 {
			href = href[:hash]
		}
		if unesc, err := url.PathUnescape(href); err == nil {
			href = unesc
		}
		var full string
		if navDir == "" || navDir == "." {
			full = strings.TrimPrefix(path.Clean(href), "/")
		} else {
			full = strings.TrimPrefix(path.Clean(navDir+"/"+href), "/")
		}
		lbl := strings.TrimSpace(html.UnescapeString(stripTagsRe.ReplaceAllString(m[2], "")))
		if full != "" && lbl != "" {
			if _, exists := out[full]; !exists {
				out[full] = lbl
			}
		}
	}
}

var (
	bodyExtractRe  = regexp.MustCompile(`(?is)<body[^>]*>(.*)</body>`)
	scriptStripRe  = regexp.MustCompile(`(?is)<script[^>]*>.*?</script>`)
	styleStripRe   = regexp.MustCompile(`(?is)<style[^>]*>.*?</style>`)
	srcAttrRe      = regexp.MustCompile(`(?i)(\b(?:src|xlink:href)\s*=\s*)(["'])([^"']+)(["'])`)
	svgImageHrefRe = regexp.MustCompile(`(?i)(<image\b[^>]*\bhref\s*=\s*)(["'])([^"']+)(["'])`)
)

// RenderEPUBChapter reads a chapter XHTML from the EPUB via Range request and rewrites
// all relative image/illustration URLs (including Kadokawa/TW-style SVG <image xlink:href>)
// to point to our streaming asset endpoint.
func RenderEPUBChapter(zc *ZipCache, book library.Book, chapterHref string) (string, error) {
	return RenderEPUBChapterContext(context.Background(), zc, book, chapterHref)
}

func RenderEPUBChapterContext(ctx context.Context, zc *ZipCache, book library.Book, chapterHref string) (string, error) {
	arch, err := zc.OpenArchive(book)
	if arch != nil {
		defer arch.Release()
	}
	if err != nil {
		return "", err
	}
	f := arch.FindEntry(chapterHref)
	if f == nil {
		return "", fmt.Errorf("chapter %s not found", chapterHref)
	}
	raw, _, err := arch.ReadEntryBytes(ctx, f, 8<<20)
	if err != nil {
		return "", err
	}

	content := string(raw)
	if m := bodyExtractRe.FindStringSubmatch(content); len(m) > 1 {
		content = m[1]
	}
	content = scriptStripRe.ReplaceAllString(content, "")
	content = styleStripRe.ReplaceAllString(content, "")

	chDir := path.Dir(strings.ReplaceAll(chapterHref, "\\", "/"))
	if chDir == "." {
		chDir = ""
	}

	rewriteURL := func(orig string) string {
		trimmed := strings.TrimSpace(orig)
		lower := strings.ToLower(trimmed)
		if trimmed == "" || strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") ||
			strings.HasPrefix(lower, "data:") || strings.HasPrefix(trimmed, "#") {
			return orig
		}
		if unesc, err := url.PathUnescape(trimmed); err == nil {
			trimmed = unesc
		}
		var resolved string
		if chDir == "" {
			resolved = strings.TrimPrefix(path.Clean(trimmed), "/")
		} else {
			resolved = strings.TrimPrefix(path.Clean(chDir+"/"+trimmed), "/")
		}
		return "/api/books/" + book.ID + "/epub-asset/" + escapePathSegments(resolved)
	}

	content = srcAttrRe.ReplaceAllStringFunc(content, func(m string) string {
		sub := srcAttrRe.FindStringSubmatch(m)
		if len(sub) != 5 {
			return m
		}
		return sub[1] + sub[2] + rewriteURL(sub[3]) + sub[4]
	})
	content = svgImageHrefRe.ReplaceAllStringFunc(content, func(m string) string {
		sub := svgImageHrefRe.FindStringSubmatch(m)
		if len(sub) != 5 {
			return m
		}
		return sub[1] + sub[2] + rewriteURL(sub[3]) + sub[4]
	})

	return guard.Clean(content), nil
}

func ReadEPUBAsset(zc *ZipCache, book library.Book, assetPath string) ([]byte, string, error) {
	return ReadEPUBAssetContext(context.Background(), zc, book, assetPath)
}

func ReadEPUBAssetContext(ctx context.Context, zc *ZipCache, book library.Book, assetPath string) ([]byte, string, error) {
	arch, err := zc.OpenArchive(book)
	if arch != nil {
		defer arch.Release()
	}
	if err != nil {
		return nil, "", err
	}
	f := arch.FindEntry(assetPath)
	if f == nil {
		return nil, "", fmt.Errorf("asset %s not found", assetPath)
	}
	return arch.ReadEntryBytes(ctx, f, 20<<20)
}

// OpenEPUBAssetStream opens an EPUB illustration/asset as a zero-buffer stream.
func OpenEPUBAssetStream(zc *ZipCache, book library.Book, assetPath string) (io.ReadCloser, string, int64, error) {
	return OpenEPUBAssetStreamContext(context.Background(), zc, book, assetPath)
}

func OpenEPUBAssetStreamContext(ctx context.Context, zc *ZipCache, book library.Book, assetPath string) (io.ReadCloser, string, int64, error) {
	arch, err := zc.OpenArchive(book)
	if err != nil {
		return nil, "", 0, err
	}
	f := arch.FindEntry(assetPath)
	if f == nil {
		arch.Release()
		return nil, "", 0, fmt.Errorf("asset %s not found", assetPath)
	}
	if f.UncompressedSize64 > 20<<20 {
		arch.Release()
		return nil, "", 0, ErrTooLarge
	}
	rc, ct, n, err := arch.OpenEntryStream(ctx, f)
	if err != nil {
		arch.Release()
		return nil, "", 0, err
	}
	return &entryStream{rc, func() error {
		defer arch.Release()
		return rc.Close()
	}}, ct, n, nil
}

func escapePathSegments(p string) string {
	parts := strings.Split(p, "/")
	for i, seg := range parts {
		parts[i] = url.PathEscape(seg)
	}
	return strings.Join(parts, "/")
}
