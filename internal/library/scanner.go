package library

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"cloud-reader/internal/gdrive"
)

func IsImageExt(name string) bool {
	ext := strings.ToLower(path.Ext(name))
	switch ext {
	case ".jpg", ".jpeg", ".png", ".webp", ".gif", ".avif", ".bmp":
		return true
	}
	return false
}

func IsAudioExt(name string) bool {
	ext := strings.ToLower(path.Ext(name))
	switch ext {
	case ".m4a", ".mp3", ".aac", ".wav", ".m4b":
		return true
	}
	return false
}

type gdriveLister interface {
	ListChildren(ctx context.Context, folderID string) ([]gdrive.FileMeta, error)
}

func parentFolderPath(p string) string {
	if idx := strings.LastIndex(p, "/"); idx >= 0 {
		return p[:idx]
	}
	return ""
}

func pickCoverImage(images []ImageRef) (ImageRef, bool) {
	if len(images) == 0 {
		return ImageRef{}, false
	}
	sorted := make([]ImageRef, len(images))
	copy(sorted, images)
	sort.Slice(sorted, func(i, j int) bool { return NaturalLess(sorted[i].Name, sorted[j].Name) })
	for _, kw := range []string{"cover", "folder"} {
		for _, im := range sorted {
			if strings.Contains(strings.ToLower(trimExt(im.Name)), kw) {
				return im, true
			}
		}
	}
	return sorted[0], true
}

func IsTimingFile(name string) bool {
	return strings.HasSuffix(strings.ToLower(name), ".timing.json")
}

func buildAudioFolderBook(source, sourceID, folderName, parentPath, modTime string, audioFiles, images []ImageRef, metadataRef string, timingFiles map[string]string) Book {
	sort.Slice(audioFiles, func(i, j int) bool { return NaturalLess(audioFiles[i].Name, audioFiles[j].Name) })
	var totalSize int64
	for _, af := range audioFiles {
		totalSize += af.Size
	}
	var assets map[string]string
	if cover, ok := pickCoverImage(images); ok {
		assets = map[string]string{"cover": cover.ID}
	}
	if metadataRef != "" {
		if assets == nil {
			assets = make(map[string]string, 1)
		}
		assets["metadata.json"] = metadataRef
	}
	for name, ref := range timingFiles {
		if assets == nil {
			assets = make(map[string]string)
		}
		assets[name] = ref
	}
	return Book{
		ID: MakeBookID(source+"-audio-folder", sourceID), Title: folderName,
		FolderPath: parentFolderPath(parentPath), Type: "audiobook", Format: "audio-folder",
		Source: source, SourceID: sourceID, Size: totalSize, ModifiedTime: modTime,
		PageCount: len(audioFiles), AudioFiles: audioFiles, AssetFiles: assets,
	}
}

func MakeBookID(source, sourceID string) string {
	h := sha1.Sum([]byte(source + ":" + sourceID))
	return hex.EncodeToString(h[:8])
}

// NaturalLess compares strings so "ch2" < "ch10" and "002.jpg" < "10.jpg".
// Zero heap allocations via streaming UTF-8 rune decoding.
func NaturalLess(a, b string) bool {
	ia, ib := 0, 0
	for ia < len(a) && ib < len(b) {
		ra, sa := utf8.DecodeRuneInString(a[ia:])
		rb, sb := utf8.DecodeRuneInString(b[ib:])
		da := ra >= '0' && ra <= '9'
		db := rb >= '0' && rb <= '9'
		if da && db {
			// Skip leading zeros in both ASCII digit runs
			za := ia
			for za < len(a) && a[za] == '0' {
				za++
			}
			ea := za
			for ea < len(a) && a[ea] >= '0' && a[ea] <= '9' {
				ea++
			}
			zb := ib
			for zb < len(b) && b[zb] == '0' {
				zb++
			}
			eb := zb
			for eb < len(b) && b[eb] >= '0' && b[eb] <= '9' {
				eb++
			}
			la, lb := ea-za, eb-zb
			if la != lb {
				return la < lb
			}
			for k := 0; k < la; k++ {
				if a[za+k] != b[zb+k] {
					return a[za+k] < b[zb+k]
				}
			}
			ia, ib = ea, eb
			continue
		}
		la := unicode.ToLower(ra)
		lb := unicode.ToLower(rb)
		if la != lb {
			return la < lb
		}
		ia += sa
		ib += sb
	}
	return ia >= len(a) && ib < len(b)
}

var chunkBookSuffixRe = regexp.MustCompile(`(?i)(?:_第\d+(?:\.\d+)?[卷冊集部][^\s/]*|_Ep\.\d+[^\s/]*|_Alter\.\d+[^\s/]*|_前日譚[^\s/]*|_SSS短篇集|_SS短篇集|_短篇集[^\s/]*|_生賀短篇|_外[傳传][^\s/]*|_番外[^\s/]*|_Web番外[^\s/]*|_Special book|_單行本|_[結新]\d+|_Web版|_ch\d+-\d+)$`)

// groupChunkFolderPath virtually organizes legacy loose chunk files like "<BookName>_ch1-30.epub"
// under "<parentPath>/<BookName>" so old & new batched EPUB/MD files cleanly share one book folder!
func groupChunkFolderPath(parentPath, title string) string {
	base := strings.TrimSpace(chunkBookSuffixRe.ReplaceAllString(title, ""))
	if base == "" || base == title {
		return parentPath
	}
	if parentPath == base || strings.HasSuffix(parentPath, "/"+base) {
		return parentPath
	}
	if parentPath == "" {
		return base
	}
	return parentPath + "/" + base
}

func trimExt(name string) string {
	ext := path.Ext(name)
	return strings.TrimSuffix(name, ext)
}

func ScanGDrive(ctx context.Context, client *gdrive.Client, rootFolderID string) ([]Book, error) {
	return scanGDrive(ctx, client, rootFolderID)
}

func scanGDrive(ctx context.Context, client gdriveLister, rootFolderID string) ([]Book, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	var (
		mu       sync.Mutex
		books    []Book
		visited  = make(map[string]bool)
		firstErr error
		wg       sync.WaitGroup
		sem      = make(chan struct{}, 6) // Bounded concurrency: 4-6x faster scan, polite to Drive API & 256MB RAM
	)

	setErr := func(err error) {
		if err == nil {
			return
		}
		mu.Lock()
		if firstErr == nil {
			firstErr = err
			cancel()
		}
		mu.Unlock()
	}

	var walk func(folderID, folderName, parentPath string, depth int)
	walk = func(folderID, folderName, parentPath string, depth int) {
		defer wg.Done()
		if depth > 10 || ctx.Err() != nil {
			return
		}

		mu.Lock()
		if visited[folderID] {
			mu.Unlock()
			return
		}
		visited[folderID] = true
		mu.Unlock()

		// Acquire worker slot only around Drive network I/O so parent goroutines never deadlock waiting on children
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			return
		}
		children, err := client.ListChildren(ctx, folderID)
		<-sem
		if err != nil {
			setErr(err)
			return
		}

		var localBooks []Book
		var images []ImageRef
		var mdFiles []ImageRef
		var audioFiles []ImageRef
		var metadataID string
		var timingFiles map[string]string
		var subfolders []gdrive.FileMeta
		var modTime string

		for _, f := range children {
			if strings.HasPrefix(f.Name, ".") {
				continue
			}
			targetID := f.ID
			mime := f.MimeType
			if mime == gdrive.ShortcutMimeType && f.ShortcutDetails != nil {
				targetID = f.ShortcutDetails.TargetID
				mime = f.ShortcutDetails.TargetMimeType
			}

			if mime == gdrive.FolderMimeType {
				sf := f
				sf.ID = targetID
				sf.MimeType = mime
				subfolders = append(subfolders, sf)
				continue
			}

			ext := strings.ToLower(path.Ext(f.Name))
			switch {
			case ext == ".cbz" || ext == ".zip":
				localBooks = append(localBooks, Book{
					ID:           MakeBookID("gdrive", targetID),
					Title:        trimExt(f.Name),
					FolderPath:   parentPath,
					Type:         "manga",
					Format:       "cbz",
					Source:       "gdrive",
					SourceID:     targetID,
					Size:         f.Size,
					ModifiedTime: f.ModifiedTime,
				})
			case ext == ".epub":
				title := trimExt(f.Name)
				localBooks = append(localBooks, Book{
					ID:           MakeBookID("gdrive", targetID),
					Title:        title,
					FolderPath:   groupChunkFolderPath(parentPath, title),
					Type:         "novel",
					Format:       "epub",
					Source:       "gdrive",
					SourceID:     targetID,
					Size:         f.Size,
					ModifiedTime: f.ModifiedTime,
				})
			case ext == ".txt":
				localBooks = append(localBooks, Book{
					ID:           MakeBookID("gdrive", targetID),
					Title:        trimExt(f.Name),
					FolderPath:   parentPath,
					Type:         "novel",
					Format:       "txt",
					Source:       "gdrive",
					SourceID:     targetID,
					Size:         f.Size,
					ModifiedTime: f.ModifiedTime,
				})
			case ext == ".md":
				mdFiles = append(mdFiles, ImageRef{
					ID:   targetID,
					Name: f.Name,
					Size: f.Size,
				})
				if f.ModifiedTime > modTime {
					modTime = f.ModifiedTime
				}
			case IsAudioExt(f.Name):
				audioFiles = append(audioFiles, ImageRef{ID: targetID, Name: f.Name, Size: f.Size})
				if f.ModifiedTime > modTime {
					modTime = f.ModifiedTime
				}
			case strings.EqualFold(f.Name, "metadata.json"):
				metadataID = targetID
			case IsTimingFile(f.Name):
				if timingFiles == nil {
					timingFiles = make(map[string]string)
				}
				timingFiles[f.Name] = targetID
			case IsImageExt(f.Name):
				images = append(images, ImageRef{
					ID:   targetID,
					Name: f.Name,
					Size: f.Size,
				})
				if f.ModifiedTime > modTime {
					modTime = f.ModifiedTime
				}
			}
		}

		// Handle Markdown files: if multiple chapter .md files OR a sibling images/ folder exists at depth > 0,
		// group them as one md-folder novel book; otherwise register individual .md novel books!
		if len(mdFiles) > 0 {
			var imgSubfolder *gdrive.FileMeta
			var remainingSubs []gdrive.FileMeta
			for i := range subfolders {
				if strings.EqualFold(subfolders[i].Name, "images") {
					imgSubfolder = &subfolders[i]
				} else {
					remainingSubs = append(remainingSubs, subfolders[i])
				}
			}
			isChapterFolder := depth > 0 && (len(mdFiles) > 1 || imgSubfolder != nil)
			if isChapterFolder {
				sort.Slice(mdFiles, func(i, j int) bool {
					return NaturalLess(mdFiles[i].Name, mdFiles[j].Name)
				})
				assets := make(map[string]string)
				for _, im := range images {
					assets[im.Name] = im.ID
				}
				if imgSubfolder != nil {
					select {
					case sem <- struct{}{}:
						imgKids, err := client.ListChildren(ctx, imgSubfolder.ID)
						<-sem
						if err == nil {
							for _, ik := range imgKids {
								if IsImageExt(ik.Name) {
									assets["images/"+ik.Name] = ik.ID
								}
							}
						}
					case <-ctx.Done():
					}
					subfolders = remainingSubs
				}
				var totalSize int64
				for _, mf := range mdFiles {
					totalSize += mf.Size
				}
				grandParent := ""
				if idx := strings.LastIndex(parentPath, "/"); idx >= 0 {
					grandParent = parentPath[:idx]
				}
				localBooks = append(localBooks, Book{
					ID:           MakeBookID("gdrive-md-folder", folderID),
					Title:        folderName,
					FolderPath:   grandParent,
					Type:         "novel",
					Format:       "md-folder",
					Source:       "gdrive",
					SourceID:     folderID,
					Size:         totalSize,
					ModifiedTime: modTime,
					PageCount:    len(mdFiles),
					ChapterFiles: mdFiles,
					AssetFiles:   assets,
				})
				images = nil // images belong to md-folder novel, don't also create a manga book
			} else {
				for _, mf := range mdFiles {
					title := trimExt(mf.Name)
					localBooks = append(localBooks, Book{
						ID:           MakeBookID("gdrive", mf.ID),
						Title:        title,
						FolderPath:   groupChunkFolderPath(parentPath, title),
						Type:         "novel",
						Format:       "md",
						Source:       "gdrive",
						SourceID:     mf.ID,
						Size:         mf.Size,
						ModifiedTime: modTime,
					})
				}
			}
		}

		if len(audioFiles) > 0 && depth > 0 {
			localBooks = append(localBooks, buildAudioFolderBook("gdrive", folderID, folderName, parentPath, modTime, audioFiles, images, metadataID, timingFiles))
			images = nil // cover belongs to audiobook, don't also create a manga book
		}

		// If this folder contains images directly, register it as a folder-manga book.
		if len(images) > 0 && depth > 0 {
			sort.Slice(images, func(i, j int) bool {
				return NaturalLess(images[i].Name, images[j].Name)
			})
			var totalSize int64
			for _, im := range images {
				totalSize += im.Size
			}
			grandParent := ""
			if idx := strings.LastIndex(parentPath, "/"); idx >= 0 {
				grandParent = parentPath[:idx]
			}
			localBooks = append(localBooks, Book{
				ID:           MakeBookID("gdrive-folder", folderID),
				Title:        folderName,
				FolderPath:   grandParent,
				Type:         "manga",
				Format:       "folder",
				Source:       "gdrive",
				SourceID:     folderID,
				Size:         totalSize,
				ModifiedTime: modTime,
				PageCount:    len(images),
				ImageFiles:   images,
			})
		}

		if len(localBooks) > 0 {
			mu.Lock()
			books = append(books, localBooks...)
			mu.Unlock()
		}

		for _, sf := range subfolders {
			if ctx.Err() != nil {
				return
			}
			nextPath := sf.Name
			if parentPath != "" {
				nextPath = parentPath + "/" + sf.Name
			}
			wg.Add(1)
			go walk(sf.ID, sf.Name, nextPath, depth+1)
		}
	}

	wg.Add(1)
	go walk(rootFolderID, "Root", "", 0)
	wg.Wait()

	if firstErr != nil {
		return nil, firstErr
	}

	sortBooks(books)
	return books, nil
}

func ScanLocal(rootDir string) ([]Book, error) {
	absRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return nil, err
	}
	var books []Book

	var walk func(dir, folderName, parentPath string, depth int) error
	walk = func(dir, folderName, parentPath string, depth int) error {
		if depth > 10 {
			return nil
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return err
		}

		var images []ImageRef
		var mdFiles []ImageRef
		var audioFiles []ImageRef
		var metadataPath string
		var timingFiles map[string]string
		var subdirs []os.DirEntry
		var newest time.Time

		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".") {
				continue
			}
			full := filepath.Join(dir, e.Name())
			if e.IsDir() {
				subdirs = append(subdirs, e)
				continue
			}
			info, err := e.Info()
			if err != nil {
				continue
			}
			modStr := info.ModTime().UTC().Format(time.RFC3339)
			ext := strings.ToLower(filepath.Ext(e.Name()))

			switch {
			case ext == ".cbz" || ext == ".zip":
				books = append(books, Book{
					ID:           MakeBookID("local", full),
					Title:        trimExt(e.Name()),
					FolderPath:   parentPath,
					Type:         "manga",
					Format:       "cbz",
					Source:       "local",
					SourceID:     full,
					Size:         info.Size(),
					ModifiedTime: modStr,
				})
			case ext == ".epub":
				title := trimExt(e.Name())
				books = append(books, Book{
					ID:           MakeBookID("local", full),
					Title:        title,
					FolderPath:   groupChunkFolderPath(parentPath, title),
					Type:         "novel",
					Format:       "epub",
					Source:       "local",
					SourceID:     full,
					Size:         info.Size(),
					ModifiedTime: modStr,
				})
			case ext == ".txt":
				books = append(books, Book{
					ID:           MakeBookID("local", full),
					Title:        trimExt(e.Name()),
					FolderPath:   parentPath,
					Type:         "novel",
					Format:       "txt",
					Source:       "local",
					SourceID:     full,
					Size:         info.Size(),
					ModifiedTime: modStr,
				})
			case ext == ".md":
				mdFiles = append(mdFiles, ImageRef{
					ID:   full,
					Name: e.Name(),
					Size: info.Size(),
				})
				if info.ModTime().After(newest) {
					newest = info.ModTime()
				}
			case IsAudioExt(e.Name()):
				audioFiles = append(audioFiles, ImageRef{ID: full, Name: e.Name(), Size: info.Size()})
				if info.ModTime().After(newest) {
					newest = info.ModTime()
				}
			case strings.EqualFold(e.Name(), "metadata.json"):
				metadataPath = full
			case IsTimingFile(e.Name()):
				if timingFiles == nil {
					timingFiles = make(map[string]string)
				}
				timingFiles[e.Name()] = full
			case IsImageExt(e.Name()):
				images = append(images, ImageRef{
					ID:   full,
					Name: e.Name(),
					Size: info.Size(),
				})
				if info.ModTime().After(newest) {
					newest = info.ModTime()
				}
			}
		}

		if len(mdFiles) > 0 {
			var imgSubDir os.DirEntry
			var remainingSubs []os.DirEntry
			for _, sd := range subdirs {
				if strings.EqualFold(sd.Name(), "images") {
					imgSubDir = sd
				} else {
					remainingSubs = append(remainingSubs, sd)
				}
			}
			isChapterFolder := depth > 0 && (len(mdFiles) > 1 || imgSubDir != nil)
			if isChapterFolder {
				sort.Slice(mdFiles, func(i, j int) bool {
					return NaturalLess(mdFiles[i].Name, mdFiles[j].Name)
				})
				assets := make(map[string]string)
				for _, im := range images {
					assets[im.Name] = im.ID
				}
				if imgSubDir != nil {
					imgDirPath := filepath.Join(dir, imgSubDir.Name())
					if imgKids, err := os.ReadDir(imgDirPath); err == nil {
						for _, ik := range imgKids {
							if !ik.IsDir() && IsImageExt(ik.Name()) {
								assets["images/"+ik.Name()] = filepath.Join(imgDirPath, ik.Name())
							}
						}
					}
					subdirs = remainingSubs
				}
				var totalSize int64
				for _, mf := range mdFiles {
					totalSize += mf.Size
				}
				grandParent := ""
				if idx := strings.LastIndex(parentPath, "/"); idx >= 0 {
					grandParent = parentPath[:idx]
				}
				books = append(books, Book{
					ID:           MakeBookID("local-md-folder", dir),
					Title:        folderName,
					FolderPath:   grandParent,
					Type:         "novel",
					Format:       "md-folder",
					Source:       "local",
					SourceID:     dir,
					Size:         totalSize,
					ModifiedTime: newest.UTC().Format(time.RFC3339),
					PageCount:    len(mdFiles),
					ChapterFiles: mdFiles,
					AssetFiles:   assets,
				})
				images = nil
			} else {
				for _, mf := range mdFiles {
					books = append(books, Book{
						ID:           MakeBookID("local", mf.ID),
						Title:        trimExt(mf.Name),
						FolderPath:   parentPath,
						Type:         "novel",
						Format:       "md",
						Source:       "local",
						SourceID:     mf.ID,
						Size:         mf.Size,
						ModifiedTime: newest.UTC().Format(time.RFC3339),
					})
				}
			}
		}

		if len(audioFiles) > 0 && depth > 0 {
			books = append(books, buildAudioFolderBook("local", dir, folderName, parentPath, newest.UTC().Format(time.RFC3339), audioFiles, images, metadataPath, timingFiles))
			images = nil
		}

		if len(images) > 0 && depth > 0 {
			sort.Slice(images, func(i, j int) bool {
				return NaturalLess(images[i].Name, images[j].Name)
			})
			var totalSize int64
			for _, im := range images {
				totalSize += im.Size
			}
			grandParent := ""
			if idx := strings.LastIndex(parentPath, "/"); idx >= 0 {
				grandParent = parentPath[:idx]
			}
			books = append(books, Book{
				ID:           MakeBookID("local-folder", dir),
				Title:        folderName,
				FolderPath:   grandParent,
				Type:         "manga",
				Format:       "folder",
				Source:       "local",
				SourceID:     dir,
				Size:         totalSize,
				ModifiedTime: newest.UTC().Format(time.RFC3339),
				PageCount:    len(images),
				ImageFiles:   images,
			})
		}

		sort.Slice(subdirs, func(i, j int) bool {
			return NaturalLess(subdirs[i].Name(), subdirs[j].Name())
		})
		for _, sd := range subdirs {
			nextPath := sd.Name()
			if parentPath != "" {
				nextPath = parentPath + "/" + sd.Name()
			}
			if err := walk(filepath.Join(dir, sd.Name()), sd.Name(), nextPath, depth+1); err != nil {
				return err
			}
		}
		return nil
	}

	if err := walk(absRoot, filepath.Base(absRoot), "", 0); err != nil {
		return nil, err
	}
	sortBooks(books)
	return books, nil
}

func sortBooks(books []Book) {
	sort.Slice(books, func(i, j int) bool {
		if books[i].FolderPath != books[j].FolderPath {
			return NaturalLess(books[i].FolderPath, books[j].FolderPath)
		}
		return NaturalLess(books[i].Title, books[j].Title)
	})
}
