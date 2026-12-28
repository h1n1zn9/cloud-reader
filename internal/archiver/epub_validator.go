package archiver

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"path"
	"strings"
)

func validateChapterXML(data []byte) error {
	d := xml.NewDecoder(bytes.NewReader(data))
	depth, roots := 0, 0
	for {
		token, err := d.Token()
		if err == io.EOF {
			if roots != 1 {
				return fmt.Errorf("expected one root element")
			}
			return nil
		}
		if err != nil {
			return err
		}
		switch t := token.(type) {
		case xml.StartElement:
			if depth == 0 {
				roots++
			}
			depth++
			seen := map[xml.Name]bool{}
			for _, a := range t.Attr {
				if seen[a.Name] {
					return fmt.Errorf("duplicate attribute %s", a.Name.Local)
				}
				seen[a.Name] = true
			}
		case xml.EndElement:
			depth--
		case xml.CharData:
			if depth == 0 && len(bytes.TrimSpace(t)) != 0 {
				return fmt.Errorf("text outside root")
			}
		}
	}
}

// ValidateEPUB checks structural integrity before upload/history recording.
// expectedBodyImages is the number of body illustrations that must be embedded
// (cover excluded); pass -1 to skip the count check.
func ValidateEPUB(epubPath string, expectedBodyImages int) error {
	r, err := zip.OpenReader(epubPath)
	if err != nil {
		return fmt.Errorf("EPUB ZIP 無法開啟: %w", err)
	}
	defer r.Close()
	files := map[string]*zip.File{}
	for i, f := range r.File {
		if i == 0 {
			if f.Name != "mimetype" || f.Method != zip.Store {
				return fmt.Errorf("EPUB mimetype 必須是第一檔且未壓縮")
			}
			b, err := readZipFile(f, 64)
			if err != nil || string(b) != "application/epub+zip" {
				return fmt.Errorf("EPUB mimetype 內容錯誤")
			}
		}
		if files[f.Name] != nil {
			return fmt.Errorf("duplicate EPUB entry %s", f.Name)
		}
		files[f.Name] = f
	}
	for _, req := range []string{"META-INF/container.xml", "OEBPS/content.opf", "OEBPS/toc.ncx"} {
		if files[req] == nil {
			return fmt.Errorf("EPUB 缺少 %s", req)
		}
	}
	opfBytes, err := readZipFile(files["OEBPS/content.opf"], 4<<20)
	if err != nil {
		return err
	}
	type item struct {
		ID   string `xml:"id,attr"`
		Href string `xml:"href,attr"`
		Mime string `xml:"media-type,attr"`
	}
	type itemref struct {
		IDRef string `xml:"idref,attr"`
	}
	var pkg struct {
		Manifest struct {
			Items []item `xml:"item"`
		} `xml:"manifest"`
		Spine struct {
			Refs []itemref `xml:"itemref"`
		} `xml:"spine"`
	}
	if err := xml.Unmarshal(opfBytes, &pkg); err != nil {
		return fmt.Errorf("EPUB OPF 解析失敗: %w", err)
	}
	ids := map[string]bool{}
	bodyImages := 0
	for _, it := range pkg.Manifest.Items {
		if ids[it.ID] {
			return fmt.Errorf("EPUB manifest ID 重複: %s", it.ID)
		}
		ids[it.ID] = true
		full := path.Join("OEBPS", it.Href)
		f := files[full]
		if f == nil {
			return fmt.Errorf("EPUB manifest 引用不存在: %s", full)
		}
		if strings.HasPrefix(it.Mime, "image/") {
			b, err := readZipFile(f, maxImageBytes+1)
			if err != nil {
				return err
			}
			ct, err := validateImageBytes(b)
			if err != nil {
				return fmt.Errorf("EPUB 內嵌圖片 %s 無效: %w", full, err)
			}
			if ct != it.Mime {
				return fmt.Errorf("EPUB 圖片 %s MIME 不符: manifest %s 實際 %s", full, it.Mime, ct)
			}
			if it.ID != "cover-img" {
				bodyImages++
			}
		}
	}
	for _, ref := range pkg.Spine.Refs {
		if !ids[ref.IDRef] {
			return fmt.Errorf("EPUB spine 引用不存在: %s", ref.IDRef)
		}
	}
	if expectedBodyImages >= 0 && bodyImages != expectedBodyImages {
		return fmt.Errorf("EPUB 插圖數不符: 預期 %d 實際 %d", expectedBodyImages, bodyImages)
	}
	// XHTML img references must resolve inside the EPUB; no remote URLs.
	for name, f := range files {
		if !strings.HasSuffix(name, ".xhtml") {
			continue
		}
		b, err := readZipFile(f, 8<<20)
		if err != nil {
			return err
		}
		if strings.HasPrefix(name, "OEBPS/Text/") {
			if err := validateChapterXML(b); err != nil {
				return fmt.Errorf("invalid XHTML in %s: %w", name, err)
			}
		}
		s := string(b)
		for {
			i := strings.Index(s, "<img")
			if i < 0 {
				break
			}
			s = s[i:]
			j := strings.Index(s, "src=")
			if j < 0 {
				break
			}
			s = s[j+4:]
			if len(s) == 0 {
				break
			}
			q := s[0]
			if q != '"' && q != '\'' {
				continue
			}
			end := strings.IndexByte(s[1:], q)
			if end < 0 {
				return fmt.Errorf("EPUB %s img src 未閉合", name)
			}
			src := s[1 : 1+end]
			s = s[1+end:]
			if strings.HasPrefix(src, "http://") || strings.HasPrefix(src, "https://") || strings.HasPrefix(src, "//") {
				return fmt.Errorf("EPUB %s 殘留遠端圖片: %s", name, src)
			}
			resolved := path.Join(path.Dir(name), src)
			if files[resolved] == nil {
				return fmt.Errorf("EPUB %s img 引用不存在: %s", name, resolved)
			}
		}
	}
	return nil
}

func readZipFile(f *zip.File, limit int64) ([]byte, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	b, err := io.ReadAll(io.LimitReader(rc, limit))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) >= limit {
		// Peek one more byte to detect overflow for small limits.
		var one [1]byte
		if n, _ := rc.Read(one[:]); n > 0 {
			return nil, fmt.Errorf("%s 超過驗證讀取上限", f.Name)
		}
	}
	return b, nil
}

// EPUBInfo summarises an EPUB for chapter-count and overwrite checks.
type EPUBInfo struct {
	Chapters  int
	TextRunes int
	Images    int
}

// InspectEPUB counts spine chapters, visible text runes, and body images.
func InspectEPUB(epubPath string) (EPUBInfo, error) {
	r, err := zip.OpenReader(epubPath)
	if err != nil {
		return EPUBInfo{}, err
	}
	defer r.Close()
	files := map[string]*zip.File{}
	for _, f := range r.File {
		files[f.Name] = f
	}
	opf := files["OEBPS/content.opf"]
	if opf == nil {
		return EPUBInfo{}, fmt.Errorf("EPUB 缺少 OEBPS/content.opf")
	}
	opfBytes, err := readZipFile(opf, 4<<20)
	if err != nil {
		return EPUBInfo{}, err
	}
	type item struct {
		ID   string `xml:"id,attr"`
		Href string `xml:"href,attr"`
		Mime string `xml:"media-type,attr"`
	}
	type itemref struct {
		IDRef string `xml:"idref,attr"`
	}
	var pkg struct {
		Manifest struct {
			Items []item `xml:"item"`
		} `xml:"manifest"`
		Spine struct {
			Refs []itemref `xml:"itemref"`
		} `xml:"spine"`
	}
	if err := xml.Unmarshal(opfBytes, &pkg); err != nil {
		return EPUBInfo{}, err
	}
	byID := map[string]item{}
	var info EPUBInfo
	for _, it := range pkg.Manifest.Items {
		byID[it.ID] = it
		if strings.HasPrefix(it.Mime, "image/") && it.ID != "cover-img" {
			info.Images++
		}
	}
	for _, ref := range pkg.Spine.Refs {
		it, ok := byID[ref.IDRef]
		if !ok || (it.Mime != "application/xhtml+xml" && it.Mime != "text/html") {
			continue
		}
		base := path.Base(it.Href)
		if base == "nav.xhtml" || base == "toc.xhtml" || base == "cover.xhtml" {
			continue
		}
		f := files[path.Join("OEBPS", it.Href)]
		if f == nil {
			return EPUBInfo{}, fmt.Errorf("EPUB spine 章節不存在: %s", it.Href)
		}
		b, err := readZipFile(f, 8<<20)
		if err != nil {
			return EPUBInfo{}, err
		}
		info.Chapters++
		text, _ := chapterContentRunes(string(b))
		info.TextRunes += text
	}
	return info, nil
}

// ValidateEPUBChapters additionally requires the spine chapter count to
// equal the dispatched chapter count.
func ValidateEPUBChapters(epubPath string, expectedBodyImages, expectedChapters int) error {
	if err := ValidateEPUB(epubPath, expectedBodyImages); err != nil {
		return err
	}
	if expectedChapters >= 0 {
		info, err := InspectEPUB(epubPath)
		if err != nil {
			return err
		}
		if info.Chapters != expectedChapters {
			return fmt.Errorf("EPUB 章數不符: 派單 %d 章，實際打包 %d 章", expectedChapters, info.Chapters)
		}
	}
	return nil
}

// checkOverwrite rejects replacing an existing local EPUB with one that
// has materially fewer chapters or far less text. Remote (Drive) files
// cannot be inspected through the Apps Script bridge; the chapter gate
// and validator run before upload regardless.
func checkOverwrite(newInfo, oldInfo EPUBInfo) error {
	if oldInfo.Chapters > 0 && newInfo.Chapters < oldInfo.Chapters &&
		float64(newInfo.Chapters) < 0.95*float64(oldInfo.Chapters) {
		return fmt.Errorf("覆蓋保護：新檔 %d 章少於舊檔 %d 章，拒絕覆蓋未上傳", newInfo.Chapters, oldInfo.Chapters)
	}
	if oldInfo.TextRunes >= 500 && oldInfo.TextRunes-newInfo.TextRunes >= 500 &&
		float64(newInfo.TextRunes) < 0.85*float64(oldInfo.TextRunes) {
		return fmt.Errorf("覆蓋保護：新檔正文 %d 字遠少於舊檔 %d 字，拒絕覆蓋未上傳", newInfo.TextRunes, oldInfo.TextRunes)
	}
	return nil
}
