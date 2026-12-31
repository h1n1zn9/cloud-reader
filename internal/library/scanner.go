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
	case ".jpg", ".jpeg", ".png", ".webp", ".gif", ".avif", ".bmp", ".svg":
		return true
	}
	return false
}

func IsAudioExt(name string) bool {
	ext := strings.ToLower(path.Ext(name))
	switch ext {
	case ".m4a", ".mp3", ".aac", ".wav", ".m4b", ".flac", ".ogg", ".opus":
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

	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	tree := newDriveTree()
	return tree.walk(ctx, client, rootFolderID, nil)
}

type gdriveBatchLister interface {
	ListChildrenBatch(context.Context, []string) (map[string][]gdrive.FileMeta, error)
}
type driveChangeLister interface {
	gdriveLister
	GetStartPageToken(context.Context) (string, error)
	ListChanges(context.Context, string, int) ([]gdrive.ChangeMeta, string, bool, error)
}
type cachedDriveFolder struct{ children []gdrive.FileMeta }
type driveTree struct {
	folders      map[string]*cachedDriveFolder
	fileToParent map[string]string
	books        []Book
}

func newDriveTree() *driveTree {
	return &driveTree{folders: make(map[string]*cachedDriveFolder), fileToParent: make(map[string]string)}
}

type GDriveScanner struct {
	mu           sync.Mutex
	client       driveChangeLister
	rootFolderID string
	*driveTree
	pageToken    string
	lastFullScan time.Time
}

func NewGDriveScanner(client *gdrive.Client, rootFolderID string) *GDriveScanner {
	return &GDriveScanner{client: client, rootFolderID: rootFolderID}
}

// Scan serializes cache updates. A failed refresh never advances the saved token.
func (s *GDriveScanner) Scan(ctx context.Context, force bool) ([]Book, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if !force && s.pageToken != "" && time.Since(s.lastFullScan) < 6*time.Hour {
		changes, token, truncated, err := s.client.ListChanges(ctx, s.pageToken, 100)
		if err == nil && !truncated && token != "" {
			dirty := map[string]bool{}
			for _, change := range changes {
				id := change.FileID
				if id == "" && change.File != nil {
					id = change.File.ID
				}
				if p, ok := s.fileToParent[id]; ok {
					dirty[p] = true
				}
				if id == s.rootFolderID {
					dirty[id] = true
				}
				if change.File != nil && !change.Removed && !change.File.Trashed {
					for _, p := range change.File.Parents {
						if s.folders[p] != nil {
							dirty[p] = true
						}
					}
				}
			}
			if len(dirty) == 0 {
				s.pageToken = token
				return append([]Book(nil), s.books...), nil
			}
			if len(dirty) <= 20 {
				clean := make(map[string]*cachedDriveFolder)
				for id, f := range s.folders {
					if !dirty[id] {
						clean[id] = f
					}
				}
				tree := newDriveTree()
				books, err := tree.walk(ctx, s.client, s.rootFolderID, clean)
				if err != nil && !gdrive.IsBatchIsolatable(err) {
					return books, err
				}
				if err == nil {
					s.driveTree = tree
					s.pageToken = token
					return append([]Book(nil), books...), nil
				}
			}
		}
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	started := time.Now()
	token, tokenErr := s.client.GetStartPageToken(ctx)
	tree := newDriveTree()
	books, err := tree.walk(ctx, s.client, s.rootFolderID, nil)
	if err == nil && tokenErr == nil && token != "" {
		s.driveTree = tree
		s.pageToken = token
		s.lastFullScan = started
	} else {
		s.pageToken = ""
	}
	return append([]Book(nil), books...), err
}

// Fetch only cache misses on this level. Fall back to individual requests to
// isolate permission failures within a batch.
func (t *driveTree) fetch(ctx context.Context, c gdriveLister, ids []string) error {
	batch, ok := c.(gdriveBatchLister)
	size := 1
	if ok {
		size = 20
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	var failures error
	record := func(id string, files []gdrive.FileMeta, err error) {
		mu.Lock()
		defer mu.Unlock()
		if err != nil {
			failures = errors.Join(failures, fmt.Errorf("folder %s: %w", id, err))
			return
		}
		t.folders[id] = &cachedDriveFolder{children: files}
	}
	sem := make(chan struct{}, 8)
	for len(ids) > 0 && ctx.Err() == nil {
		n := min(size, len(ids))
		group := ids[:n]
		ids = ids[n:]
		sem <- struct{}{}
		wg.Go(func() {
			defer func() { <-sem }()
			if ctx.Err() != nil {
				return
			}
			if ok {
				result, err := batch.ListChildrenBatch(ctx, group)
				if err != nil && !gdrive.IsBatchIsolatable(err) {
					record(group[0], nil, err)
					return
				}
				if err == nil || len(group) == 1 {
					for _, id := range group {
						record(id, result[id], err)
					}
					return
				}
			}
			for _, id := range group {
				if ctx.Err() != nil {
					return
				}
				files, err := c.ListChildren(ctx, id)
				record(id, files, err)
			}
		})
	}
	wg.Wait()
	return failures
}

type driveVisit struct {
	id, name, path string
	imagesOnly     bool
}

// Rebuild paths and classifications from reachable nodes, reusing unchanged
// listings. Detached subtrees disappear without extra Drive requests.
func (t *driveTree) walk(ctx context.Context, c gdriveLister, root string, clean map[string]*cachedDriveFolder) ([]Book, error) {
	level := []driveVisit{{id: root, name: "Root"}}
	visited := map[string]bool{}
	var failures error
	type pendingBook struct {
		batch  dirBatch
		images string
	}
	var pending []pendingBook
	for depth := 0; len(level) > 0 && ctx.Err() == nil; depth++ {
		var missing []string
		for _, v := range level {
			if _, seen := t.folders[v.id]; seen {
				continue
			}
			t.folders[v.id] = clean[v.id]
			if clean[v.id] == nil {
				missing = append(missing, v.id)
			}
		}
		if len(missing) > 0 {
			failures = errors.Join(failures, t.fetch(ctx, c, missing))
		}
		var next []driveVisit
		for _, v := range level {
			folder := t.folders[v.id]
			if folder == nil {
				continue
			}
			for _, f := range folder.children {
				t.fileToParent[f.ID] = v.id
			}
			if v.imagesOnly || visited[v.id] {
				continue
			}
			visited[v.id] = true
			d := dirBatch{source: "gdrive", dirID: v.id, folderName: v.name, parentPath: v.path, depth: depth, groupMDChunk: true}
			var subs []driveVisit
			for _, f := range folder.children {
				if f.Trashed || strings.HasPrefix(f.Name, ".") {
					continue
				}
				id, mime := f.ID, f.MimeType
				if mime == gdrive.ShortcutMimeType && f.ShortcutDetails != nil {
					id, mime = f.ShortcutDetails.TargetID, f.ShortcutDetails.TargetMimeType
					t.fileToParent[id] = v.id
				}
				if mime == gdrive.FolderMimeType {
					p := f.Name
					if v.path != "" {
						p = v.path + "/" + p
					}
					subs = append(subs, driveVisit{id: id, name: f.Name, path: p})
				} else {
					d.classifyFile(id, f.Name, f.Size, f.ModifiedTime)
				}
			}
			images := ""
			for _, sub := range subs {
				if depth > 0 && len(d.mdFiles) > 0 && strings.EqualFold(sub.name, "images") {
					images = sub.id
					sub.imagesOnly = true
				} else if depth >= 10 {
					continue
				}
				next = append(next, sub)
			}
			pending = append(pending, pendingBook{d, images})
		}
		level = next
	}
	for _, p := range pending {
		books := p.batch.finalize(p.images != "", func() map[string]string {
			assets := map[string]string{}
			if folder := t.folders[p.images]; folder != nil {
				for _, f := range folder.children {
					if !f.Trashed && !strings.HasPrefix(f.Name, ".") && IsImageExt(f.Name) {
						assets["images/"+f.Name] = f.ID
					}
				}
			}
			return assets
		})
		t.books = append(t.books, books...)
	}
	sortBooks(t.books)
	return t.books, errors.Join(failures, ctx.Err())
}

func ScanLocal(rootDir string) ([]Book, error) {
	return ScanLocalContext(context.Background(), rootDir)
}

func ScanLocalContext(ctx context.Context, rootDir string) ([]Book, error) {
	absRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return nil, err
	}
	var books []Book
	var partial error
	warn := func(err error) { log.Printf("[WARN] local scan: %v", err); partial = errors.Join(partial, err) }

	var walk func(dir, folderName, parentPath string, depth int) error
	walk = func(dir, folderName, parentPath string, depth int) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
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
				if ctx.Err() != nil {
					return ctx.Err()
				}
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
			if ctx.Err() != nil {
				return ctx.Err()
			}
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
