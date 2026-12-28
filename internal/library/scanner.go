package library

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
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

type dirBatch struct {
	source       string
	dirID        string
	folderName   string
	parentPath   string
	depth        int
	modTime      string
	groupMDChunk bool
	books        []Book
	images       []ImageRef
	mdFiles      []ImageRef
	audioFiles   []ImageRef
	metadataRef  string
	timingFiles  map[string]string
}

func (d *dirBatch) classifyFile(refID, name string, size int64, modTime string) {
	ext := strings.ToLower(path.Ext(name))
	switch {
	case ext == ".cbz" || ext == ".zip":
		d.books = append(d.books, Book{
			ID: MakeBookID(d.source, refID), Title: trimExt(name), FolderPath: d.parentPath,
			Type: "manga", Format: "cbz", Source: d.source, SourceID: refID, Size: size, ModifiedTime: modTime,
		})
	case ext == ".epub":
		title := trimExt(name)
		d.books = append(d.books, Book{
			ID: MakeBookID(d.source, refID), Title: title, FolderPath: groupChunkFolderPath(d.parentPath, title),
			Type: "novel", Format: "epub", Source: d.source, SourceID: refID, Size: size, ModifiedTime: modTime,
		})
	case ext == ".txt":
		d.books = append(d.books, Book{
			ID: MakeBookID(d.source, refID), Title: trimExt(name), FolderPath: d.parentPath,
			Type: "novel", Format: "txt", Source: d.source, SourceID: refID, Size: size, ModifiedTime: modTime,
		})
	case ext == ".md":
		d.mdFiles = append(d.mdFiles, ImageRef{ID: refID, Name: name, Size: size})
	case IsAudioExt(name):
		d.audioFiles = append(d.audioFiles, ImageRef{ID: refID, Name: name, Size: size})
	case strings.EqualFold(name, "metadata.json"):
		d.metadataRef = refID
	case IsTimingFile(name):
		if d.timingFiles == nil {
			d.timingFiles = make(map[string]string)
		}
		d.timingFiles[name] = refID
	case IsImageExt(name):
		d.images = append(d.images, ImageRef{ID: refID, Name: name, Size: size})
	default:
		return
	}
	if modTime > d.modTime {
		d.modTime = modTime
	}
}

func (d *dirBatch) finalize(hasImgSubdir bool, loadSubImages func() map[string]string) []Book {
	if len(d.mdFiles) > 0 {
		if d.depth > 0 && (len(d.mdFiles) > 1 || hasImgSubdir) {
			sort.Slice(d.mdFiles, func(i, j int) bool { return NaturalLess(d.mdFiles[i].Name, d.mdFiles[j].Name) })
			assets := make(map[string]string, len(d.images))
			for _, im := range d.images {
				assets[im.Name] = im.ID
			}
			if hasImgSubdir && loadSubImages != nil {
				for k, v := range loadSubImages() {
					assets[k] = v
				}
			}
			var totalSize int64
			for _, mf := range d.mdFiles {
				totalSize += mf.Size
			}
			d.books = append(d.books, Book{
				ID: MakeBookID(d.source+"-md-folder", d.dirID), Title: d.folderName,
				FolderPath: parentFolderPath(d.parentPath), Type: "novel", Format: "md-folder",
				Source: d.source, SourceID: d.dirID, Size: totalSize, ModifiedTime: d.modTime,
				PageCount: len(d.mdFiles), ChapterFiles: d.mdFiles, AssetFiles: assets,
			})
			d.images = nil // images belong to md-folder novel
		} else {
			for _, mf := range d.mdFiles {
				title := trimExt(mf.Name)
				fp := d.parentPath
				if d.groupMDChunk {
					fp = groupChunkFolderPath(fp, title)
				}
				d.books = append(d.books, Book{
					ID: MakeBookID(d.source, mf.ID), Title: title, FolderPath: fp,
					Type: "novel", Format: "md", Source: d.source, SourceID: mf.ID, Size: mf.Size, ModifiedTime: d.modTime,
				})
			}
		}
	}

	if len(d.audioFiles) > 0 && d.depth > 0 {
		d.books = append(d.books, buildAudioFolderBook(d.source, d.dirID, d.folderName, d.parentPath, d.modTime, d.audioFiles, d.images, d.metadataRef, d.timingFiles))
		d.images = nil // cover belongs to audiobook
	}

	if len(d.images) > 0 && d.depth > 0 {
		sort.Slice(d.images, func(i, j int) bool { return NaturalLess(d.images[i].Name, d.images[j].Name) })
		var totalSize int64
		for _, im := range d.images {
			totalSize += im.Size
		}
		d.books = append(d.books, Book{
			ID: MakeBookID(d.source+"-folder", d.dirID), Title: d.folderName,
			FolderPath: parentFolderPath(d.parentPath), Type: "manga", Format: "folder",
			Source: d.source, SourceID: d.dirID, Size: totalSize, ModifiedTime: d.modTime,
			PageCount: len(d.images), ImageFiles: d.images,
		})
	}
	return d.books
}

func ScanGDrive(ctx context.Context, client *gdrive.Client, rootFolderID string) ([]Book, error) {
	return scanGDrive(ctx, client, rootFolderID)
}

func scanGDrive(ctx context.Context, client gdriveLister, rootFolderID string) ([]Book, error) {

	var (
		mu       sync.Mutex
		books    []Book
		visited  = make(map[string]bool)
		firstErr error
		wg       sync.WaitGroup
		sem      = make(chan struct{}, 6)
	)

	setErr := func(err error) {
		if err == nil {
			return
		}
		mu.Lock()
		log.Printf("[WARN] drive scan: %v", err)
		firstErr = errors.Join(firstErr, err)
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

		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			return
		}
		children, err := client.ListChildren(ctx, folderID)
		<-sem
		if err != nil {
			setErr(fmt.Errorf("folder %s: %w", folderID, err))
			return
		}

		batch := dirBatch{source: "gdrive", dirID: folderID, folderName: folderName, parentPath: parentPath, depth: depth, groupMDChunk: true}
		var subfolders []gdrive.FileMeta
		for _, f := range children {
			if strings.HasPrefix(f.Name, ".") {
				continue
			}
			targetID, mime := f.ID, f.MimeType
			if mime == gdrive.ShortcutMimeType && f.ShortcutDetails != nil {
				targetID, mime = f.ShortcutDetails.TargetID, f.ShortcutDetails.TargetMimeType
			}
			if mime == gdrive.FolderMimeType {
				f.ID, f.MimeType = targetID, mime
				subfolders = append(subfolders, f)
				continue
			}
			batch.classifyFile(targetID, f.Name, f.Size, f.ModifiedTime)
		}

		var imgSubfolder *gdrive.FileMeta
		if len(batch.mdFiles) > 0 && depth > 0 {
			var remaining []gdrive.FileMeta
			for i := range subfolders {
				if strings.EqualFold(subfolders[i].Name, "images") {
					imgSubfolder = &subfolders[i]
				} else {
					remaining = append(remaining, subfolders[i])
				}
			}
			if imgSubfolder != nil {
				subfolders = remaining
			}
		}

		localBooks := batch.finalize(imgSubfolder != nil, func() map[string]string {
			assets := make(map[string]string)
			select {
			case sem <- struct{}{}:
				imgKids, err := client.ListChildren(ctx, imgSubfolder.ID)
				<-sem
				if err != nil {
					setErr(fmt.Errorf("images %s: %w", imgSubfolder.ID, err))
				} else {
					for _, ik := range imgKids {
						if IsImageExt(ik.Name) {
							assets["images/"+ik.Name] = ik.ID
						}
					}
				}
			case <-ctx.Done():
			}
			return assets
		})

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
	sortBooks(books)
	return books, errors.Join(firstErr, ctx.Err())
}

func ScanLocal(rootDir string) ([]Book, error) {
	absRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return nil, err
	}
	var books []Book
	var partial error
	warn := func(err error) { log.Printf("[WARN] local scan: %v", err); partial = errors.Join(partial, err) }

	var walk func(dir, folderName, parentPath string, depth int) error
	walk = func(dir, folderName, parentPath string, depth int) error {
		if depth > 10 {
			return nil
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return err
		}

		batch := dirBatch{source: "local", dirID: dir, folderName: folderName, parentPath: parentPath, depth: depth}
		var subdirs []os.DirEntry
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".") {
				continue
			}
			if e.IsDir() {
				subdirs = append(subdirs, e)
				continue
			}
			info, err := e.Info()
			if err != nil {
				warn(err)
				continue
			}
			batch.classifyFile(filepath.Join(dir, e.Name()), e.Name(), info.Size(), info.ModTime().UTC().Format(time.RFC3339))
		}

		var imgSubDir os.DirEntry
		if len(batch.mdFiles) > 0 && depth > 0 {
			var remaining []os.DirEntry
			for _, sd := range subdirs {
				if strings.EqualFold(sd.Name(), "images") {
					imgSubDir = sd
				} else {
					remaining = append(remaining, sd)
				}
			}
			if imgSubDir != nil {
				subdirs = remaining
			}
		}

		books = append(books, batch.finalize(imgSubDir != nil, func() map[string]string {
			assets := make(map[string]string)
			imgDirPath := filepath.Join(dir, imgSubDir.Name())
			if imgKids, err := os.ReadDir(imgDirPath); err != nil {
				warn(err)
			} else {
				for _, ik := range imgKids {
					if !ik.IsDir() && IsImageExt(ik.Name()) {
						assets["images/"+ik.Name()] = filepath.Join(imgDirPath, ik.Name())
					}
				}
			}
			return assets
		})...)

		sort.Slice(subdirs, func(i, j int) bool { return NaturalLess(subdirs[i].Name(), subdirs[j].Name()) })
		for _, sd := range subdirs {
			nextPath := sd.Name()
			if parentPath != "" {
				nextPath = parentPath + "/" + sd.Name()
			}
			if err := walk(filepath.Join(dir, sd.Name()), sd.Name(), nextPath, depth+1); err != nil {
				warn(err)
			}
		}
		return nil
	}

	if err := walk(absRoot, filepath.Base(absRoot), "", 0); err != nil {
		return nil, err
	}
	sortBooks(books)
	return books, partial
}

func sortBooks(books []Book) {
	sort.Slice(books, func(i, j int) bool {
		if books[i].FolderPath != books[j].FolderPath {
			return NaturalLess(books[i].FolderPath, books[j].FolderPath)
		}
		return NaturalLess(books[i].Title, books[j].Title)
	})
}
