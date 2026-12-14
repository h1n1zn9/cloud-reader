package main

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"flag"
	"fmt"
	"html"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"cloud-reader/internal/archiver"
	"cloud-reader/internal/config"
	"cloud-reader/internal/gdrive"
	"cloud-reader/internal/library"
	"cloud-reader/internal/reader"
)

type driveFile struct {
	ID       string
	Name     string
	Size     int64
	ParentID string
	RelPath  string // e.g. "輕小說-EPUB/嗶哩輕小說（繁體）/Silent Witch 沉默魔女的秘密"
}

type embeddedImg struct {
	Data []byte
	Mime string
	Ext  string
	Hash string
}

type parsedChapter struct {
	Order      int // extracted from "0005 | ..." if present, else 0
	FileRank   int
	SpineRank  int
	Title      string
	BodyHTML   string // with {{IMG:0}} placeholders and duplicate leading heading stripped
	Images     []embeddedImg
}

var (
	chunkSuffixRe  = regexp.MustCompile(`(?i)_ch(\d+)-(\d+)$`)
	chLeadNumRe    = regexp.MustCompile(`^\s*(\d{1,5})\s*[|｜]\s*`)
	bodyExtractRe  = regexp.MustCompile(`(?is)<body[^>]*>(.*)</body>`)
	imgTagRe       = regexp.MustCompile(`(?i)<img\b[^>]*\bsrc\s*=\s*["']([^"']+)["'][^>]*>`)
	unsafeNameRe   = regexp.MustCompile(`[<>:"/\\|?*\x00-\x1f]+`)
	alreadyVolRe   = regexp.MustCompile(`(?i)^.+_(?:第\d+(?:\.\d+)?[卷冊集部]|Ep\.\d+|Alter\.\d+|前日譚|SSS短篇集|SS短篇集|短篇集|生賀短篇|外[傳传]|番外|Web番外|Special book|單行本|[結新]\d+).*\.epub$`)
)

func main() {
	apply := flag.Bool("apply", false, "upload new per-volume EPUBs and move old chunk files to .old_chunks_backup/ (default is dry-run)")
	inspectTitles := flag.Bool("inspect-titles", false, "fast Range-read TOC titles only (prints sample chapter titles per book)")
	bookFilter := flag.String("book", "", "only process books whose folder path contains this substring")
	flag.Parse()

	cfg := config.Load()
	if cfg.GDriveFolderID == "" {
		log.Fatalf("GDRIVE_FOLDER_ID not set")
	}
	if *apply && (cfg.GDriveUploadURL == "" || cfg.GDriveUploadSecret == "") {
		log.Fatalf("GDRIVE_UPLOAD_URL / GDRIVE_UPLOAD_SECRET not set")
	}

	tp, err := gdrive.NewTokenProviderFromFile(cfg.ServiceAccountFile, nil)
	if err != nil {
		log.Fatalf("load service account: %v", err)
	}
	tp.SetScope("https://www.googleapis.com/auth/drive")
	client := gdrive.NewClient(tp)

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Minute)
	defer cancel()

	// 1. Scan all EPUBs under Google Drive root (skipping dot-folders & _Backup)
	folderCache := map[string]string{"": cfg.GDriveFolderID}
	byBookFolder := map[string][]driveFile{}

	var walk func(folderID, rel string, depth int) error
	walk = func(folderID, rel string, depth int) error {
		if depth > 8 {
			return nil
		}
		kids, err := client.ListChildren(ctx, folderID)
		if err != nil {
			return err
		}
		for _, k := range kids {
			if strings.HasPrefix(k.Name, ".") || k.Name == "_Backup" {
				continue
			}
			if k.MimeType == gdrive.FolderMimeType {
				subRel := k.Name
				if rel != "" {
					subRel = rel + "/" + k.Name
				}
				folderCache[subRel] = k.ID
				if err := walk(k.ID, subRel, depth+1); err != nil {
					return err
				}
				continue
			}
			if strings.EqualFold(path.Ext(k.Name), ".epub") && strings.HasPrefix(rel, "輕小說-EPUB/") {
				byBookFolder[rel] = append(byBookFolder[rel], driveFile{
					ID:       k.ID,
					Name:     k.Name,
					Size:     k.Size,
					ParentID: folderID,
					RelPath:  rel,
				})
			}
		}
		return nil
	}

	fmt.Println("掃描 Google Drive 輕小說-EPUB 目錄中...")
	if err := walk(cfg.GDriveFolderID, "", 0); err != nil {
		log.Fatalf("scan drive: %v", err)
	}

	var folders []string
	for fp := range byBookFolder {
		if *bookFilter != "" && !strings.Contains(fp, *bookFilter) {
			continue
		}
		folders = append(folders, fp)
	}
	sort.Strings(folders)

	ensureFolder := func(relPath string) (string, error) {
		if id, ok := folderCache[relPath]; ok {
			return id, nil
		}
		parts := splitNonEmpty(relPath)
		curRel := ""
		curID := cfg.GDriveFolderID
		for _, part := range parts {
			nextRel := part
			if curRel != "" {
				nextRel = curRel + "/" + part
			}
			if id, ok := folderCache[nextRel]; ok {
				curID = id
				curRel = nextRel
				continue
			}
			kids, err := client.ListChildren(ctx, curID)
			if err != nil {
				return "", err
			}
			found := ""
			for _, k := range kids {
				if k.MimeType == gdrive.FolderMimeType && k.Name == part {
					found = k.ID
					break
				}
			}
			if found == "" {
				found, err = client.CreateFolder(ctx, curID, part)
				if err != nil {
					return "", err
				}
			}
			folderCache[nextRel] = found
			curID = found
			curRel = nextRel
		}
		return curID, nil
	}

	if *inspectTitles {
		zc := reader.NewZipCache(client)
		for _, relPath := range folders {
			files := byBookFolder[relPath]
			sort.Slice(files, func(i, j int) bool { return naturalLess(files[i].Name, files[j].Name) })
			fmt.Printf("\n=== %s (%d files) ===\n", relPath, len(files))
			for fi, df := range files {
				if len(files) > 4 && fi > 0 && fi < len(files)-2 && fi != len(files)/2 {
					continue
				}
				meta, err := reader.ParseEPUBMeta(zc, library.Book{
					ID: df.ID, Title: df.Name, Source: "gdrive", SourceID: df.ID, Size: df.Size, Format: "epub",
				})
				if err != nil {
					fmt.Printf("  [err %s: %v]\n", df.Name, err)
					continue
				}
				fmt.Printf("  -- %s (%d ch)\n", df.Name, len(meta.Chapters))
				for ci, ch := range meta.Chapters {
					if ci < 5 || ci == len(meta.Chapters)/2 || ci >= len(meta.Chapters)-3 {
						fmt.Printf("     [%02d] %s  ==> vol=%q\n", ci+1, ch.Title, archiver.ExtractVolumeLabel(ch.Title))
					}
				}
			}
		}
		return
	}

	httpClient := &http.Client{Timeout: 180 * time.Second}
	totalBooksProcessed := 0
	totalOldFiles := 0
	totalNewVols := 0

	for _, relPath := range folders {
		files := byBookFolder[relPath]
		segs := splitNonEmpty(relPath)
		if len(segs) < 3 {
			continue
		}
		srcName := segs[1]
		bookName := segs[2]

		// Check if this folder actually needs re-splitting:
		// needs work if any file has _chNNN-MMM OR there are multiple non-volume files OR a single file has multiple volumes
		hasChunkFile := false
		allAlreadyVol := len(files) > 0
		for _, f := range files {
			stem := strings.TrimSuffix(f.Name, path.Ext(f.Name))
			if chunkSuffixRe.MatchString(stem) {
				hasChunkFile = true
			}
			if !alreadyVolRe.MatchString(f.Name) {
				allAlreadyVol = false
			}
		}
		if allAlreadyVol && !hasChunkFile {
			fmt.Printf("⏭️  略過（已分卷完成）：%s（%d 卷）\n", bookName, len(files))
			continue
		}

		// Sort files naturally so chunks are read in order
		sort.Slice(files, func(i, j int) bool {
			return naturalLess(files[i].Name, files[j].Name)
		})

		tmpDir, err := os.MkdirTemp("", "cr_resplit_*")
		if err != nil {
			log.Fatalf("mkdtemp: %v", err)
		}

		fmt.Printf("\n📚 讀取《%s》(%s, 共 %d 個舊檔)...\n", bookName, srcName, len(files))
		var author string
		var bestCover embeddedImg
		var allChs []parsedChapter

		if !*apply {
			// Fast dry-run via Range-read TOC metadata only!
			zc := reader.NewZipCache(client)
			for fi, df := range files {
				meta, err := reader.ParseEPUBMeta(zc, library.Book{
					ID: df.ID, Title: df.Name, Source: "gdrive", SourceID: df.ID, Size: df.Size, Format: "epub",
				})
				if err != nil {
					fmt.Printf("   ⚠️ 讀取目錄失敗 %s: %v\n", df.Name, err)
					continue
				}
				for si, ch := range meta.Chapters {
					order := 0
					if nm := chLeadNumRe.FindStringSubmatch(ch.Title); len(nm) == 2 {
						order, _ = strconv.Atoi(nm[1])
					}
					allChs = append(allChs, parsedChapter{
						Order:     order,
						FileRank:  fi,
						SpineRank: si,
						Title:     ch.Title,
					})
				}
			}
		} else {
			for fi, df := range files {
				localPath := filepath.Join(tmpDir, fmt.Sprintf("src_%03d.epub", fi))
				if err := downloadFile(ctx, client, df.ID, localPath); err != nil {
					fmt.Printf("   ⚠️ 下載失敗 %s: %v\n", df.Name, err)
					continue
				}
				fAuthor, fCover, chs, err := readEPUBChapters(localPath, fi)
				if err != nil {
					fmt.Printf("   ⚠️ 解析失敗 %s: %v\n", df.Name, err)
					continue
				}
				if author == "" && fAuthor != "" {
					author = fAuthor
				}
				if len(fCover.Data) > len(bestCover.Data) {
					bestCover = fCover
				}
				allChs = append(allChs, chs...)
			}
		}

		if len(allChs) == 0 {
			fmt.Printf("   ⚠️ 未解析到任何章節，跳過。\n")
			_ = os.RemoveAll(tmpDir)
			continue
		}

		// Deduplicate overlapping chapters (prefer the copy with more images, then longer body)
		merged := mergeAndSortChapters(allChs)

		// Group by volume using the exact same archiver.GroupChaptersByVolume logic!
		inputs := make([]archiver.ChapterInput, len(merged))
		for i, c := range merged {
			inputs[i] = archiver.ChapterInput{Index: i + 1, Name: c.Title}
		}
		groups, hasVols := archiver.GroupChaptersByVolume(inputs)

		// If single file with 0 or 1 volume and no _ch suffix, no need to touch!
		if !hasChunkFile && len(files) == 1 && (!hasVols || len(groups) <= 1) {
			fmt.Printf("   ⏭️ 單卷書且檔名已乾淨（%d 章），略過。\n", len(merged))
			_ = os.RemoveAll(tmpDir)
			continue
		}
		if !hasVols {
			fmt.Printf("   ⚠️ 共 %d 章但未偵測到分卷標記（純連載章節），保留原檔不動。\n", len(merged))
			_ = os.RemoveAll(tmpDir)
			continue
		}

		// Build output plan (splitting any single volume > 30 MB into p1/p2 for Apps Script safety)
		type volOutput struct {
			Label    string
			Filename string
			Title    string
			Chapters []parsedChapter
			ImgCount int
		}
		var outputs []volOutput
		safeBook := safeFileName(bookName)
		usedNames := map[string]int{}

		for _, g := range groups {
			var gChs []parsedChapter
			for _, ci := range g.Chapters {
				gChs = append(gChs, merged[ci.Index-1])
			}
			// Split by raw byte budget (~26 MB raw images/text -> stays well under 35 MB Apps Script limit!)
			subBatches := splitByByteBudget(gChs, 26<<20)
			for si, sub := range subBatches {
				lbl := g.Label
				if len(subBatches) > 1 {
					lbl = fmt.Sprintf("%s_p%d", g.Label, si+1)
				}
				usedNames[lbl]++
				if usedNames[lbl] > 1 {
					lbl = fmt.Sprintf("%s_%d", lbl, usedNames[lbl])
				}
				fname := safeBook + "_" + safeFileName(lbl) + ".epub"
				imgCnt := 0
				for _, c := range sub {
					imgCnt += len(c.Images)
				}
				outputs = append(outputs, volOutput{
					Label:    lbl,
					Filename: fname,
					Title:    bookName + " " + lbl,
					Chapters: sub,
					ImgCount: imgCnt,
				})
			}
		}

		fmt.Printf("   ✅ 合併去重後共 %d 章 → 將拆分為 %d 卷（取代原本 %d 個舊檔）：\n", len(merged), len(outputs), len(files))
		for oi, o := range outputs {
			if oi < 12 || oi == len(outputs)-1 {
				fmt.Printf("      %2d. %s（%d 章, %d 張插圖）\n", oi+1, o.Filename, len(o.Chapters), o.ImgCount)
			} else if oi == 12 {
				fmt.Printf("      ... （中間略過 %d 卷）\n", len(outputs)-13)
			}
		}

		totalBooksProcessed++
		totalOldFiles += len(files)
		totalNewVols += len(outputs)

		if !*apply {
			_ = os.RemoveAll(tmpDir)
			continue
		}

		// Build and upload each volume EPUB
		uploadedNames := map[string]bool{}
		uploadFailed := false
		for oi, o := range outputs {
			outPath := filepath.Join(tmpDir, fmt.Sprintf("out_%03d.epub", oi))
			if err := buildVolumeEPUB(outPath, o.Title, author, bestCover, o.Chapters); err != nil {
				fmt.Printf("   ❌ 打包失敗 %s: %v\n", o.Filename, err)
				uploadFailed = true
				break
			}
			st, _ := os.Stat(outPath)
			fmt.Printf("   ⬆️  上傳 (%d/%d) %s (%.2f MB)...\n", oi+1, len(outputs), o.Filename, float64(st.Size())/1024/1024)
			var upErr error
			for attempt := 1; attempt <= 3; attempt++ {
				upErr = uploadViaAppsScript(ctx, httpClient, cfg, outPath, relPath, o.Filename)
				if upErr == nil {
					break
				}
				fmt.Printf("   ⚠️ 上傳重試 (%d/3) %s: %v\n", attempt, o.Filename, upErr)
				time.Sleep(time.Duration(attempt*4) * time.Second)
			}
			if upErr != nil {
				fmt.Printf("   ❌ 上傳失敗 %s: %v\n", o.Filename, upErr)
				uploadFailed = true
				break
			}
			uploadedNames[o.Filename] = true
			time.Sleep(350 * time.Millisecond)
		}

		if uploadFailed {
			fmt.Printf("   ⚠️ 《%s》有分卷上傳失敗，保留全部舊檔不動以確保安全！\n", bookName)
			_ = os.RemoveAll(tmpDir)
			continue
		}

		// Safely move old files into .old_chunks_backup/<source>/<bookName>/ (skipped by CloudReader scanner, 100% reversible!)
		backupRel := ".old_chunks_backup/" + srcName + "/" + bookName
		backupFolderID, err := ensureFolder(backupRel)
		if err != nil {
			fmt.Printf("   ⚠️ 建立備份資料夾失敗 %s: %v（新分卷已上傳，舊檔暫留原地）\n", backupRel, err)
			_ = os.RemoveAll(tmpDir)
			continue
		}
		moved := 0
		for _, df := range files {
			if uploadedNames[df.Name] {
				continue // Apps Script already trashed old same-name file
			}
			if err := client.MoveAndRenameFile(ctx, df.ID, df.ParentID, backupFolderID, ""); err != nil {
				fmt.Printf("   ⚠️ 搬移舊檔失敗 %s: %v\n", df.Name, err)
				continue
			}
			moved++
		}
		fmt.Printf("   🎉 《%s》完成！已上傳 %d 卷，%d 個舊分批檔已安全移至 %s/\n", bookName, len(outputs), moved, backupRel)
		_ = os.RemoveAll(tmpDir)
	}

	fmt.Printf("\n============================================================\n")
	if *apply {
		fmt.Printf("✅ 全部完成！共處理 %d 本書：%d 個舊檔 → %d 個獨立分卷 EPUB。\n", totalBooksProcessed, totalOldFiles, totalNewVols)
	} else {
		fmt.Printf("🔍 預覽完成（Dry-Run，尚未更動雲端）：預計處理 %d 本書，將 %d 個舊檔重新分為 %d 個獨立分卷 EPUB。\n", totalBooksProcessed, totalOldFiles, totalNewVols)
		fmt.Println("確認無誤後加上 --apply 即可正式執行。")
	}
}

func downloadFile(ctx context.Context, client *gdrive.Client, fileID, dstPath string) error {
	rc, _, _, err := client.OpenStream(ctx, fileID)
	if err != nil {
		return err
	}
	defer rc.Close()
	out, err := os.Create(dstPath)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, rc)
	return err
}

func readEPUBChapters(epubPath string, fileRank int) (string, embeddedImg, []parsedChapter, error) {
	zr, err := zip.OpenReader(epubPath)
	if err != nil {
		return "", embeddedImg{}, nil, err
	}
	defer zr.Close()

	entryMap := make(map[string]*zip.File, len(zr.File))
	for _, f := range zr.File {
		entryMap[strings.TrimPrefix(path.Clean(strings.ReplaceAll(f.Name, "\\", "/")), "/")] = f
	}
	readEntry := func(p string) ([]byte, bool) {
		f, ok := entryMap[strings.TrimPrefix(path.Clean(p), "/")]
		if !ok {
			return nil, false
		}
		rc, err := f.Open()
		if err != nil {
			return nil, false
		}
		defer rc.Close()
		b, err := io.ReadAll(io.LimitReader(rc, 20<<20))
		if err != nil {
			return nil, false
		}
		return b, true
	}

	opfPath := "OEBPS/content.opf"
	if cb, ok := readEntry("META-INF/container.xml"); ok {
		var c struct {
			Rootfiles []struct {
				FullPath string `xml:"full-path,attr"`
			} `xml:"rootfiles>rootfile"`
		}
		if xml.Unmarshal(cb, &c) == nil && len(c.Rootfiles) > 0 && c.Rootfiles[0].FullPath != "" {
			opfPath = c.Rootfiles[0].FullPath
		}
	}
	opfBytes, ok := readEntry(opfPath)
	if !ok {
		for k := range entryMap {
			if strings.HasSuffix(strings.ToLower(k), ".opf") {
				opfPath = k
				opfBytes, ok = readEntry(k)
				break
			}
		}
	}
	if !ok {
		return "", embeddedImg{}, nil, fmt.Errorf("missing OPF")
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
				IDRef string `xml:"idref,attr"`
			} `xml:"itemref"`
		} `xml:"spine"`
	}
	if err := xml.Unmarshal(opfBytes, &pkg); err != nil {
		return "", embeddedImg{}, nil, err
	}

	opfDir := path.Dir(opfPath)
	if opfDir == "." {
		opfDir = ""
	}
	resolveRel := func(baseDir, href string) string {
		if u, err := url.PathUnescape(href); err == nil {
			href = u
		}
		if h := strings.IndexByte(href, '#'); h >= 0 {
			href = href[:h]
		}
		if baseDir == "" {
			return strings.TrimPrefix(path.Clean(href), "/")
		}
		return strings.TrimPrefix(path.Clean(baseDir+"/"+href), "/")
	}

	type manItem struct {
		Href string
		Mime string
	}
	manifest := map[string]manItem{}
	coverID := ""
	for _, m := range pkg.Metadata.Metas {
		if strings.EqualFold(m.Name, "cover") && m.Content != "" {
			coverID = m.Content
		}
	}
	var coverPath, coverMime, ncxPath string
	for _, it := range pkg.Manifest.Items {
		full := resolveRel(opfDir, it.Href)
		manifest[it.ID] = manItem{Href: full, Mime: it.MediaType}
		if strings.Contains(" "+it.Properties+" ", " cover-image ") || (coverID != "" && it.ID == coverID) {
			coverPath = full
			coverMime = it.MediaType
		}
		if it.MediaType == "application/x-dtbncx+xml" || (pkg.Spine.Toc != "" && it.ID == pkg.Spine.Toc) {
			ncxPath = full
		}
	}

	var cover embeddedImg
	if coverPath != "" {
		if b, ok := readEntry(coverPath); ok && len(b) > 0 {
			if coverMime == "" {
				coverMime = mimeFromExt(path.Ext(coverPath))
			}
			sum := sha256.Sum256(b)
			cover = embeddedImg{Data: b, Mime: coverMime, Ext: extFromMime(coverMime), Hash: hex.EncodeToString(sum[:8])}
		}
	}

	tocTitles := map[string]string{}
	if ncxPath != "" {
		if nb, ok := readEntry(ncxPath); ok {
			parseNCX(nb, path.Dir(ncxPath), tocTitles)
		}
	}

	var out []parsedChapter
	for si, ref := range pkg.Spine.Itemrefs {
		it, ok := manifest[ref.IDRef]
		if !ok {
			continue
		}
		raw, ok := readEntry(it.Href)
		if !ok {
			continue
		}
		content := string(raw)
		if m := bodyExtractRe.FindStringSubmatch(content); len(m) > 1 {
			content = m[1]
		}
		title := strings.TrimSpace(tocTitles[it.Href])
		if title == "" {
			title = fmt.Sprintf("第 %d 節", si+1)
		}

		// Clean duplicate leading headings right away!
		content = archiver.StripLeadingDuplicateTitleHTML(content, title)

		chDir := path.Dir(it.Href)
		if chDir == "." {
			chDir = ""
		}
		var imgs []embeddedImg
		bodyWithPlaceholders := imgTagRe.ReplaceAllStringFunc(content, func(tag string) string {
			sub := imgTagRe.FindStringSubmatch(tag)
			if len(sub) < 2 {
				return tag
			}
			src := strings.TrimSpace(sub[1])
			low := strings.ToLower(src)
			if strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") || strings.HasPrefix(low, "data:") {
				return tag
			}
			resolved := resolveRel(chDir, src)
			data, ok := readEntry(resolved)
			if !ok || len(data) == 0 {
				return ""
			}
			mime := mimeFromExt(path.Ext(resolved))
			sum := sha256.Sum256(data)
			idx := len(imgs)
			imgs = append(imgs, embeddedImg{
				Data: data,
				Mime: mime,
				Ext:  extFromMime(mime),
				Hash: hex.EncodeToString(sum[:12]),
			})
			return fmt.Sprintf(`<img src="{{IMG:%d}}" alt="illustration"/>`, idx)
		})

		order := 0
		if nm := chLeadNumRe.FindStringSubmatch(title); len(nm) == 2 {
			order, _ = strconv.Atoi(nm[1])
		}

		out = append(out, parsedChapter{
			Order:     order,
			FileRank:  fileRank,
			SpineRank: si,
			Title:     title,
			BodyHTML:  strings.TrimSpace(bodyWithPlaceholders),
			Images:    imgs,
		})
	}
	return strings.TrimSpace(pkg.Metadata.Creator), cover, out, nil
}

type ncxPt struct {
	Label   string `xml:"navLabel>text"`
	Content struct {
		Src string `xml:"src,attr"`
	} `xml:"content"`
	Children []ncxPt `xml:"navPoint"`
}

func parseNCX(data []byte, ncxDir string, out map[string]string) {
	var ncx struct {
		NavMap struct {
			Points []ncxPt `xml:"navPoint"`
		} `xml:"navMap"`
	}
	if xml.Unmarshal(data, &ncx) != nil {
		return
	}
	var walk func(pts []ncxPt)
	walk = func(pts []ncxPt) {
		for _, pt := range pts {
			src := pt.Content.Src
			if h := strings.IndexByte(src, '#'); h >= 0 {
				src = src[:h]
			}
			if u, err := url.PathUnescape(src); err == nil {
				src = u
			}
			full := strings.TrimPrefix(path.Clean(src), "/")
			if ncxDir != "" && ncxDir != "." {
				full = strings.TrimPrefix(path.Clean(ncxDir+"/"+src), "/")
			}
			if lbl := strings.TrimSpace(pt.Label); full != "" && lbl != "" {
				if _, ok := out[full]; !ok {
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

func mergeAndSortChapters(all []parsedChapter) []parsedChapter {
	byKey := map[string]parsedChapter{}
	var keys []string
	for _, c := range all {
		var key string
		if c.Order > 0 {
			key = fmt.Sprintf("ord:%05d", c.Order)
		} else {
			key = "title:" + strings.TrimSpace(c.Title)
		}
		prev, exists := byKey[key]
		if !exists {
			byKey[key] = c
			keys = append(keys, key)
			continue
		}
		// Keep richer chapter (more illustrations, then longer text)
		if len(c.Images) > len(prev.Images) || (len(c.Images) == len(prev.Images) && len(c.BodyHTML) > len(prev.BodyHTML)) {
			// Preserve earliest file/spine rank if Order==0
			if c.Order == 0 {
				c.FileRank = prev.FileRank
				c.SpineRank = prev.SpineRank
			}
			byKey[key] = c
		}
	}
	merged := make([]parsedChapter, 0, len(keys))
	for _, k := range keys {
		merged = append(merged, byKey[k])
	}
	sort.SliceStable(merged, func(i, j int) bool {
		a, b := merged[i], merged[j]
		if a.Order > 0 && b.Order > 0 && a.Order != b.Order {
			return a.Order < b.Order
		}
		if a.FileRank != b.FileRank {
			return a.FileRank < b.FileRank
		}
		return a.SpineRank < b.SpineRank
	})
	return merged
}

func splitByByteBudget(chs []parsedChapter, budget int64) [][]parsedChapter {
	var out [][]parsedChapter
	var cur []parsedChapter
	var curBytes int64
	for _, c := range chs {
		sz := int64(len(c.BodyHTML))
		for _, im := range c.Images {
			sz += int64(len(im.Data))
		}
		if len(cur) > 0 && curBytes+sz > budget {
			out = append(out, cur)
			cur = nil
			curBytes = 0
		}
		cur = append(cur, c)
		curBytes += sz
	}
	if len(cur) > 0 {
		out = append(out, cur)
	}
	return out
}

func buildVolumeEPUB(outPath, title, author string, cover embeddedImg, chs []parsedChapter) error {
	f, err := os.Create(outPath)
	if err != nil {
		return err
	}
	defer f.Close()
	zw := zip.NewWriter(f)

	mw, err := zw.CreateHeader(&zip.FileHeader{Name: "mimetype", Method: zip.Store})
	if err != nil {
		return err
	}
	_, _ = mw.Write([]byte("application/epub+zip"))

	writeZipStr(zw, "META-INF/container.xml", `<?xml version="1.0" encoding="UTF-8"?>
<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">
  <rootfiles>
    <rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/>
  </rootfiles>
</container>`)

	type manItem struct{ ID, Href, Mime, Prop string }
	var manifest []manItem
	type spItem struct{ ID, Href, Title string }
	var spine []spItem

	if len(cover.Data) > 0 {
		href := "Images/cover" + cover.Ext
		writeZipStored(zw, "OEBPS/"+href, cover.Data)
		manifest = append(manifest, manItem{ID: "cover-img", Href: href, Mime: cover.Mime, Prop: "cover-image"})
	}

	imgHashToHref := map[string]string{}
	imgSeq := 0
	for i, ch := range chs {
		body := ch.BodyHTML
		for idx, im := range ch.Images {
			href, exists := imgHashToHref[im.Hash]
			if !exists {
				imgSeq++
				href = fmt.Sprintf("Images/img_%03d%s", imgSeq, im.Ext)
				writeZipStored(zw, "OEBPS/"+href, im.Data)
				manifest = append(manifest, manItem{ID: fmt.Sprintf("img_%03d", imgSeq), Href: href, Mime: im.Mime})
				imgHashToHref[im.Hash] = href
			}
			body = strings.ReplaceAll(body, fmt.Sprintf("{{IMG:%d}}", idx), "../"+href)
		}
		chID := fmt.Sprintf("ch_%04d", i+1)
		chHref := fmt.Sprintf("Text/%s.xhtml", chID)
		xhtml := fmt.Sprintf(`<?xml version="1.0" encoding="utf-8"?>
<!DOCTYPE html>
<html xmlns="http://www.w3.org/1999/xhtml" lang="zh-Hant">
<head><meta charset="utf-8"/><title>%s</title></head>
<body>
<h2>%s</h2>
%s
</body>
</html>`, html.EscapeString(ch.Title), html.EscapeString(ch.Title), body)
		writeZipStr(zw, "OEBPS/"+chHref, xhtml)
		manifest = append(manifest, manItem{ID: chID, Href: chHref, Mime: "application/xhtml+xml"})
		spine = append(spine, spItem{ID: chID, Href: chHref, Title: ch.Title})
	}

	uid := fmt.Sprintf("cr-resplit-%d", time.Now().UnixNano())
	var ncxBuf strings.Builder
	for i, s := range spine {
		ncxBuf.WriteString(fmt.Sprintf(`    <navPoint id="np-%d" playOrder="%d"><navLabel><text>%s</text></navLabel><content src="%s"/></navPoint>`+"\n",
			i+1, i+1, html.EscapeString(s.Title), s.Href))
	}
	writeZipStr(zw, "OEBPS/toc.ncx", fmt.Sprintf(`<?xml version="1.0" encoding="utf-8"?>
<ncx xmlns="http://www.daisy.org/z3986/2005/ncx/" version="2005-1">
  <head><meta name="dtb:uid" content="%s"/></head>
  <docTitle><text>%s</text></docTitle>
  <navMap>
%s  </navMap>
</ncx>`, uid, html.EscapeString(title), ncxBuf.String()))

	var manBuf, spBuf strings.Builder
	manBuf.WriteString(`    <item id="ncx" href="toc.ncx" media-type="application/x-dtbncx+xml"/>` + "\n")
	for _, it := range manifest {
		prop := ""
		if it.Prop != "" {
			prop = ` properties="` + it.Prop + `"`
		}
		manBuf.WriteString(fmt.Sprintf(`    <item id="%s" href="%s" media-type="%s"%s/>`+"\n", it.ID, it.Href, it.Mime, prop))
	}
	for _, s := range spine {
		spBuf.WriteString(fmt.Sprintf(`    <itemref idref="%s"/>`+"\n", s.ID))
	}
	writeZipStr(zw, "OEBPS/content.opf", fmt.Sprintf(`<?xml version="1.0" encoding="utf-8"?>
<package xmlns="http://www.idpf.org/opf" version="3.0" unique-identifier="uid">
  <metadata xmlns:dc="http://purl.org/dc/elements/1.1/">
    <dc:identifier id="uid">%s</dc:identifier>
    <dc:title>%s</dc:title>
    <dc:creator>%s</dc:creator>
    <dc:language>zh-Hant</dc:language>
    <meta name="cover" content="cover-img"/>
  </metadata>
  <manifest>
%s  </manifest>
  <spine toc="ncx">
%s  </spine>
</package>`, uid, html.EscapeString(title), html.EscapeString(author), manBuf.String(), spBuf.String()))

	return zw.Close()
}

func uploadViaAppsScript(ctx context.Context, httpClient *http.Client, cfg *config.Config, filePath, subPath, filename string) error {
	info, err := os.Stat(filePath)
	if err != nil {
		return err
	}
	if info.Size() > 35<<20 {
		return fmt.Errorf("file too large (%d MB > 35 MB)", info.Size()/(1<<20))
	}
	hdrBytes, err := json.Marshal(map[string]string{
		"secret":   cfg.GDriveUploadSecret,
		"folderId": cfg.GDriveFolderID,
		"subPath":  subPath,
		"filename": filename,
		"mimeType": "application/epub+zip",
	})
	if err != nil {
		return err
	}
	prefix := append(hdrBytes[:len(hdrBytes)-1], []byte(`,"dataBase64":"`)...)
	suffix := []byte(`"}`)
	totalLen := int64(len(prefix)) + int64(base64.StdEncoding.EncodedLen(int(info.Size()))) + int64(len(suffix))

	pr, pw := io.Pipe()
	go func() {
		f, openErr := os.Open(filePath)
		if openErr != nil {
			_ = pw.CloseWithError(openErr)
			return
		}
		defer f.Close()
		if _, err := pw.Write(prefix); err != nil {
			_ = pw.CloseWithError(err)
			return
		}
		enc := base64.NewEncoder(base64.StdEncoding, pw)
		if _, err := io.Copy(enc, f); err != nil {
			_ = enc.Close()
			_ = pw.CloseWithError(err)
			return
		}
		if err := enc.Close(); err != nil {
			_ = pw.CloseWithError(err)
			return
		}
		if _, err := pw.Write(suffix); err != nil {
			_ = pw.CloseWithError(err)
			return
		}
		_ = pw.Close()
	}()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.GDriveUploadURL, pr)
	if err != nil {
		_ = pr.Close()
		return err
	}
	req.ContentLength = totalLen
	req.Header.Set("Content-Type", "application/json")
	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, string(body))
	}
	var out struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if json.Unmarshal(body, &out) != nil || !out.OK {
		return fmt.Errorf("apps script error: %s", string(body))
	}
	return nil
}

func writeZipStr(zw *zip.Writer, name, content string) {
	if w, err := zw.Create(name); err == nil {
		_, _ = w.Write([]byte(content))
	}
}

func writeZipStored(zw *zip.Writer, name string, data []byte) {
	if w, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store}); err == nil {
		_, _ = w.Write(data)
	}
}

func splitNonEmpty(p string) []string {
	var out []string
	for _, s := range strings.Split(p, "/") {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func safeFileName(s string) string {
	s = unsafeNameRe.ReplaceAllString(strings.TrimSpace(s), "_")
	s = strings.Trim(s, ". ")
	if s == "" {
		return "book"
	}
	r := []rune(s)
	if len(r) > 70 {
		return string(r[:70])
	}
	return s
}

func extFromMime(ct string) string {
	switch strings.ToLower(strings.TrimSpace(ct)) {
	case "image/png":
		return ".png"
	case "image/webp":
		return ".webp"
	case "image/gif":
		return ".gif"
	case "image/avif":
		return ".avif"
	default:
		return ".jpg"
	}
}

func mimeFromExt(ext string) string {
	switch strings.ToLower(ext) {
	case ".png":
		return "image/png"
	case ".webp":
		return "image/webp"
	case ".gif":
		return "image/gif"
	case ".avif":
		return "image/avif"
	default:
		return "image/jpeg"
	}
}

func naturalLess(a, b string) bool {
	return strings.ToLower(a) < strings.ToLower(b)
}
