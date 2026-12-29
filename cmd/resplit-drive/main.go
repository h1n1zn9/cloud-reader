package main

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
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
	"cloud-reader/internal/guard"
	"cloud-reader/internal/library"
	"cloud-reader/internal/reader"
	xhtml "golang.org/x/net/html"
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
	Order     int // extracted from "0005 | ..." if present, else 0
	FileRank  int
	SpineRank int
	Title     string
	BodyHTML  string // with {{IMG:0}} placeholders and duplicate leading heading stripped
	Images    []embeddedImg
}

var (
	chunkSuffixRe = regexp.MustCompile(`(?i)_ch(\d+)-(\d+)$`)
	chLeadNumRe   = regexp.MustCompile(`^\s*(\d{1,5})\s*[|｜]\s*`)
	bodyExtractRe = regexp.MustCompile(`(?is)<body[^>]*>(.*)</body>`)

	alreadyVolRe = regexp.MustCompile(`(?i)^.+_(?:第\d+(?:\.\d+)?[卷冊集部]|Ep\.\d+|Alter\.\d+|前日譚|SSS短篇集|SS短篇集|短篇集|生賀短篇|外[傳传]|番外|Web番外|Special book|單行本|[結新]\d+).*\.epub$`)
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
			sort.Slice(files, func(i, j int) bool { return library.NaturalLess(files[i].Name, files[j].Name) })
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
	var totalBooksFailed, incomplete int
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
			return library.NaturalLess(files[i].Name, files[j].Name)
		})

		tmpDir, err := os.MkdirTemp("", "cr_resplit_*")
		if err != nil {
			log.Fatalf("mkdtemp: %v", err)
		}

		fmt.Printf("\n📚 讀取《%s》(%s, 共 %d 個舊檔)...\n", bookName, srcName, len(files))
		var author string
		var bestCover embeddedImg
		var allChs []parsedChapter
		var failedFiles []string

		if !*apply {
			// Fast dry-run via Range-read TOC metadata only!
			zc := reader.NewZipCache(client)
			for fi, df := range files {
				meta, err := reader.ParseEPUBMeta(zc, library.Book{
					ID: df.ID, Title: df.Name, Source: "gdrive", SourceID: df.ID, Size: df.Size, Format: "epub",
				})
				if err == nil && len(meta.Chapters) == 0 {
					err = fmt.Errorf("目錄沒有章節")
				}
				if err != nil {
					fmt.Printf("   ⚠️ 讀取目錄失敗 %s: %v\n", df.Name, err)
					failedFiles = append(failedFiles, df.Name)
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
					failedFiles = append(failedFiles, df.Name)
					continue
				}
				fAuthor, fCover, chs, err := readEPUBChapters(localPath, fi)
				if err != nil {
					fmt.Printf("   ⚠️ 解析失敗 %s: %v\n", df.Name, err)
					failedFiles = append(failedFiles, df.Name)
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

		if len(failedFiles) > 0 {
			names := strings.Join(failedFiles, "、")
			if *apply {
				totalBooksFailed++
				fmt.Printf("❌ 《%s》讀取失敗，未上傳或搬移任何檔案。失敗檔案：%s\n", bookName, names)
			} else {
				incomplete++
				fmt.Printf("⚠️ 《%s》預覽不完整，略過計入預計完成數。失敗檔案：%s\n", bookName, names)
			}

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
		safeBook := archiver.SafeFileName(bookName)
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
				lbl = archiver.UniqueVolumeLabel(lbl, usedNames)
				fname := safeBook + "_" + archiver.SafeFileName(lbl) + ".epub"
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

		if !*apply {
			totalBooksProcessed++
			totalOldFiles += len(files)
			totalNewVols += len(outputs)

			_ = os.RemoveAll(tmpDir)
			continue
		}

		// Validate every volume before the first upload.
		uploadedNames := map[string]bool{}
		uploadFailed := len(outputs) == 0
		for oi, o := range outputs {
			outPath := filepath.Join(tmpDir, fmt.Sprintf("out_%03d.epub", oi))
			if err := buildVolumeEPUB(outPath, o.Title, author, bestCover, o.Chapters); err != nil {
				fmt.Printf("   ❌ 打包失敗 %s: %v\n", o.Filename, err)
				uploadFailed = true
				break
			}
		}
		for oi, o := range outputs {
			if uploadFailed {
				break
			}
			outPath := filepath.Join(tmpDir, fmt.Sprintf("out_%03d.epub", oi))
			st, err := os.Stat(outPath)
			if err != nil {
				fmt.Println(err)
				uploadFailed = true
				break
			}
			fmt.Printf("   ⬆️  上傳 (%d/%d) %s (%.2f MB)...\n", oi+1, len(outputs), o.Filename, float64(st.Size())/1024/1024)
			var upErr error
			for attempt := 1; attempt <= 3; attempt++ {
				upErr = archiver.UploadFileToAppsScript(ctx, httpClient, cfg.GDriveUploadURL, cfg.GDriveUploadSecret, cfg.GDriveFolderID, relPath, o.Filename, "application/epub+zip", outPath)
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
			fmt.Printf("   ⚠️ 《%s》有分卷上傳失敗，停止後續搬移，請檢查已上傳的分卷！\n", bookName)
			_ = os.RemoveAll(tmpDir)
			totalBooksFailed++
			continue
		}

		// Safely move old files into .old_chunks_backup/<source>/<bookName>/ (skipped by CloudReader scanner, 100% reversible!)
		backupRel := ".old_chunks_backup/" + srcName + "/" + bookName
		backupFolderID, err := ensureFolder(backupRel)
		if err != nil {
			fmt.Printf("   ⚠️ 建立備份資料夾失敗 %s: %v（新分卷已上傳，舊檔暫留原地）\n", backupRel, err)
			_ = os.RemoveAll(tmpDir)
			totalBooksFailed++
			continue
		}
		moved := 0
		moveFailed := false
		for _, df := range files {
			if uploadedNames[df.Name] {
				continue // Apps Script already trashed old same-name file
			}
			if err := client.MoveAndRenameFile(ctx, df.ID, df.ParentID, backupFolderID, ""); err != nil {
				fmt.Printf("   ⚠️ 搬移舊檔失敗 %s: %v\n", df.Name, err)
				moveFailed = true
				continue
			}
			moved++
		}
		if moveFailed {
			totalBooksFailed++
			_ = os.RemoveAll(tmpDir)
			continue
		}
		totalBooksProcessed++
		totalOldFiles += len(files)
		totalNewVols += len(outputs)
		fmt.Printf("   🎉 《%s》完成！已上傳 %d 卷，%d 個舊分批檔已安全移至 %s/\n", bookName, len(outputs), moved, backupRel)
		_ = os.RemoveAll(tmpDir)
	}

	fmt.Printf("\n============================================================\n")
	if *apply {
		fmt.Printf("執行結果：成功處理 %d 本書：%d 個舊檔 → %d 個獨立分卷 EPUB。\n", totalBooksProcessed, totalOldFiles, totalNewVols)
		if totalBooksFailed > 0 {
			fmt.Printf("❌ %d 本書處理失敗，請檢查上方錯誤。\n", totalBooksFailed)
		}
	} else {
		fmt.Printf("🔍 預覽完成（Dry-Run，尚未更動雲端）：預計處理 %d 本書，將 %d 個舊檔重新分為 %d 個獨立分卷 EPUB。\n", totalBooksProcessed, totalOldFiles, totalNewVols)
		if incomplete > 0 {
			fmt.Printf("⚠️ %d 本書預覽不完整，未列入預計完成數。\n", incomplete)
		} else {
			fmt.Println("確認無誤後加上 --apply 即可正式執行。")
		}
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
		b, err := io.ReadAll(io.LimitReader(rc, (20<<20)+1))
		if err != nil || len(b) > 20<<20 {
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
	var coverPath, coverMime, ncxPath, navPath string
	for _, it := range pkg.Manifest.Items {
		full := resolveRel(opfDir, it.Href)
		if strings.Contains(" "+it.Properties+" ", " nav ") {
			navPath = full
		}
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
				coverMime = archiver.MimeFromExt(path.Ext(coverPath))
			}
			sum := sha256.Sum256(b)
			cover = embeddedImg{Data: b, Mime: coverMime, Ext: archiver.ExtFromMime(coverMime), Hash: hex.EncodeToString(sum[:8])}
		}
	}

	tocTitles := map[string]string{}
	if ncxPath != "" {
		if nb, ok := readEntry(ncxPath); ok {
			parseNCX(nb, path.Dir(ncxPath), tocTitles)
		}
	}
	if len(tocTitles) == 0 && navPath != "" {
		if data, ok := readEntry(navPath); ok {
			parseNavTitles(string(data), path.Dir(navPath), tocTitles)
		}
	}
	if len(pkg.Spine.Itemrefs) == 0 {
		return "", embeddedImg{}, nil, fmt.Errorf("empty spine")
	}
	var out []parsedChapter
	for si, ref := range pkg.Spine.Itemrefs {
		it, ok := manifest[ref.IDRef]
		if !ok {
			return "", embeddedImg{}, nil, fmt.Errorf("spine idref %q missing from manifest", ref.IDRef)
		}
		raw, ok := readEntry(it.Href)
		if !ok {
			return "", embeddedImg{}, nil, fmt.Errorf("cannot read spine entry %q (idref %q)", it.Href, ref.IDRef)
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
		var body strings.Builder
		svgDepth := 0
		z := xhtml.NewTokenizer(strings.NewReader(content))
		for {
			kind := z.Next()
			if kind == xhtml.ErrorToken {
				if z.Err() != io.EOF {
					return "", embeddedImg{}, nil, z.Err()
				}
				break
			}
			raw := string(z.Raw())
			if kind == xhtml.EndTagToken && svgDepth > 0 {
				if z.Token().Data == "svg" {
					svgDepth--
				}
				continue
			}
			if kind != xhtml.StartTagToken && kind != xhtml.SelfClosingTagToken {
				if svgDepth > 0 {
					continue
				}
				body.WriteString(raw)
				continue
			}
			token := z.Token()
			if token.Data == "svg" {
				if kind == xhtml.StartTagToken {
					svgDepth++
				}
				continue
			}
			svgImage := svgDepth > 0 && token.Data == "image"
			if svgDepth > 0 && !svgImage {
				continue
			}
			if !svgImage && token.Data != "img" {
				body.WriteString(raw)
				continue
			}
			var src string
			for _, attr := range token.Attr {
				if (!svgImage && attr.Key == "src") || (svgImage && (attr.Key == "xlink:href" || attr.Key == "href") && strings.TrimSpace(attr.Val) != "") {
					src = strings.TrimSpace(attr.Val)
					break
				}
			}
			low := strings.ToLower(src)
			if strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") || strings.HasPrefix(low, "data:") || strings.HasPrefix(low, "//") {
				continue
			}
			src, _, _ = strings.Cut(src, "?")
			resolved := resolveRel(chDir, src)
			data, ok := readEntry(resolved)
			if src == "" || !ok || len(data) == 0 {
				return "", embeddedImg{}, nil, fmt.Errorf("%s: 圖片 %q 缺失、空白、讀取失敗或超過 20 MiB", it.Href, resolved)
			}
			mime := archiver.MimeFromExt(path.Ext(resolved))
			sum := sha256.Sum256(data)
			idx := len(imgs)
			imgs = append(imgs, embeddedImg{
				Data: data,
				Mime: mime,
				Ext:  archiver.ExtFromMime(mime),
				Hash: hex.EncodeToString(sum[:12]),
			})
			fmt.Fprintf(&body, `<img src="{{IMG:%d}}" alt="illustration"/>`, idx)
		}

		order := 0
		if nm := chLeadNumRe.FindStringSubmatch(title); len(nm) == 2 {
			order, _ = strconv.Atoi(nm[1])
		}

		out = append(out, parsedChapter{
			Order:     order,
			FileRank:  fileRank,
			SpineRank: si,
			Title:     title,
			BodyHTML:  strings.TrimSpace(body.String()),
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
			full := resolveRel(ncxDir, pt.Content.Src)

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

var (
	tocNavRe      = regexp.MustCompile("(?is)<nav\\b[^>]*\\sepub:type\\s*=\\s*[\"']toc[\"'][^>]*>(.*?)</nav\\s*>")
	navAnchorRe   = regexp.MustCompile("(?is)<a\\b[^>]*\\shref\\s*=\\s*[\"']([^\"']+)[\"'][^>]*>(.*?)</a\\s*>")
	tagRe         = regexp.MustCompile("<[^>]+>")
	placeholderRe = regexp.MustCompile("^第\\s*\\d+\\s*節$")
)

func resolveRel(dir, href string) string {
	href, _, _ = strings.Cut(href, "#")
	if decoded, err := url.PathUnescape(href); err == nil {
		href = decoded
	}
	return strings.TrimPrefix(path.Join(dir, href), "/")
}

func parseNavTitles(doc, dir string, out map[string]string) {
	if toc := tocNavRe.FindStringSubmatch(doc); toc != nil {
		doc = toc[1]
	}
	for _, m := range navAnchorRe.FindAllStringSubmatch(doc, -1) {
		href := resolveRel(dir, html.UnescapeString(m[1]))
		title := strings.TrimSpace(html.UnescapeString(tagRe.ReplaceAllString(m[2], "")))
		if _, exists := out[href]; !exists && title != "" {
			out[href] = title
		}
	}
}

func mergeAndSortChapters(all []parsedChapter) []parsedChapter {
	source := append([]parsedChapter(nil), all...)
	sort.SliceStable(source, func(i, j int) bool {
		if source[i].FileRank != source[j].FileRank {
			return source[i].FileRank < source[j].FileRank
		}
		return source[i].SpineRank < source[j].SpineRank
	})
	type signature struct {
		title  string
		digest [sha256.Size]byte
	}
	// Match the nth occurrence only with the nth copy in another file.
	slots := map[signature][]int{}
	occurrences := map[signature]int{}
	var merged []parsedChapter
	for i, c := range source {
		if i > 0 && c.FileRank != source[i-1].FileRank {
			clear(occurrences)
		}
		title := strings.Join(strings.Fields(c.Title), " ")
		plain := html.UnescapeString(tagRe.ReplaceAllString(c.BodyHTML, ""))
		plain = strings.Join(strings.Fields(plain), " ")
		// No evidence for matching image-only chapters or unnamed preview entries.
		if plain == "" && (c.BodyHTML != "" || title == "" || placeholderRe.MatchString(title)) {
			merged = append(merged, c)
			continue
		}
		key := signature{title, sha256.Sum256([]byte(plain))}
		n := occurrences[key]
		occurrences[key]++
		if n == len(slots[key]) {
			slots[key] = append(slots[key], len(merged))
			merged = append(merged, c)
			continue
		}
		prev := &merged[slots[key][n]]
		if len(c.Images) > len(prev.Images) || (len(c.Images) == len(prev.Images) && len(c.BodyHTML) > len(prev.BodyHTML)) {
			c.FileRank, c.SpineRank = prev.FileRank, prev.SpineRank
			*prev = c
		}
	}
	// Repeated numbers indicate a restart. Unnumbered headings anchor volume boundaries.
	seen := map[int]bool{}
	for _, c := range merged {
		if c.Order <= 0 || seen[c.Order] {
			return merged
		}
		seen[c.Order] = true
	}
	sort.SliceStable(merged, func(i, j int) bool { return merged[i].Order < merged[j].Order })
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
	defer zw.Close()

	mw, err := zw.CreateHeader(&zip.FileHeader{Name: "mimetype", Method: zip.Store})
	if err != nil {
		return err
	}
	if _, err := mw.Write([]byte("application/epub+zip")); err != nil {
		return err
	}

	if err := archiver.WriteZipString(zw, "META-INF/container.xml", `<?xml version="1.0" encoding="UTF-8"?>
<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">
  <rootfiles>
    <rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/>
  </rootfiles>
</container>`); err != nil {
		return err
	}

	type manItem struct{ ID, Href, Mime, Prop string }
	var manifest []manItem
	type spItem struct{ ID, Href, Title string }
	var spine []spItem

	coverMeta := ""
	if len(cover.Data) > 0 {
		href := "Images/cover" + cover.Ext
		if err := archiver.WriteZipBytes(zw, "OEBPS/"+href, cover.Data); err != nil {
			return err
		}
		manifest = append(manifest, manItem{ID: "cover-img", Href: href, Mime: cover.Mime, Prop: "cover-image"})
		coverMeta = `<meta name="cover" content="cover-img"/>`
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
				if err := archiver.WriteZipBytes(zw, "OEBPS/"+href, im.Data); err != nil {
					return err
				}
				manifest = append(manifest, manItem{ID: fmt.Sprintf("img_%03d", imgSeq), Href: href, Mime: im.Mime})
				imgHashToHref[im.Hash] = href
			}
			body = strings.ReplaceAll(body, fmt.Sprintf("{{IMG:%d}}", idx), "../"+href)
		}
		body = guard.CleanXHTML(body)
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
		if err := archiver.WriteZipString(zw, "OEBPS/"+chHref, xhtml); err != nil {
			return err
		}
		manifest = append(manifest, manItem{ID: chID, Href: chHref, Mime: "application/xhtml+xml"})
		spine = append(spine, spItem{ID: chID, Href: chHref, Title: ch.Title})
	}

	uid := fmt.Sprintf("cr-resplit-%d", time.Now().UnixNano())
	var ncxBuf strings.Builder
	for i, s := range spine {
		ncxBuf.WriteString(fmt.Sprintf(`    <navPoint id="np-%d" playOrder="%d"><navLabel><text>%s</text></navLabel><content src="%s"/></navPoint>`+"\n",
			i+1, i+1, html.EscapeString(s.Title), html.EscapeString(s.Href)))
	}
	if err := archiver.WriteZipString(zw, "OEBPS/toc.ncx", fmt.Sprintf(`<?xml version="1.0" encoding="utf-8"?>
<ncx xmlns="http://www.daisy.org/z3986/2005/ncx/" version="2005-1">
  <head><meta name="dtb:uid" content="%s"/></head>
  <docTitle><text>%s</text></docTitle>
  <navMap>
%s  </navMap>
</ncx>`, uid, html.EscapeString(title), ncxBuf.String())); err != nil {
		return err
	}

	var manBuf, spBuf strings.Builder
	manBuf.WriteString(`    <item id="ncx" href="toc.ncx" media-type="application/x-dtbncx+xml"/>` + "\n")
	for _, it := range manifest {
		prop := ""
		if it.Prop != "" {
			prop = ` properties="` + html.EscapeString(it.Prop) + `"`
		}
		manBuf.WriteString(fmt.Sprintf(`    <item id="%s" href="%s" media-type="%s"%s/>`+"\n",
			html.EscapeString(it.ID), html.EscapeString(it.Href), html.EscapeString(it.Mime), prop))
	}
	for _, s := range spine {
		spBuf.WriteString(fmt.Sprintf(`    <itemref idref="%s"/>`+"\n", html.EscapeString(s.ID)))
	}
	if err := archiver.WriteZipString(zw, "OEBPS/content.opf", fmt.Sprintf(`<?xml version="1.0" encoding="utf-8"?>
<package xmlns="http://www.idpf.org/opf" version="3.0" unique-identifier="uid">
  <metadata xmlns:dc="http://purl.org/dc/elements/1.1/">
    <dc:identifier id="uid">%s</dc:identifier>
    <dc:title>%s</dc:title>
    <dc:creator>%s</dc:creator>
    <dc:language>zh-Hant</dc:language>
    %s
  </metadata>
  <manifest>
%s  </manifest>
  <spine toc="ncx">
%s  </spine>
</package>`, uid, html.EscapeString(title), html.EscapeString(author), coverMeta, manBuf.String(), spBuf.String())); err != nil {
		return err
	}

	if err := zw.Close(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return archiver.ValidateEPUBChapters(outPath, imgSeq, len(chs))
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
