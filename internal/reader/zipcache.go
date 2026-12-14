package reader

import (
	"archive/zip"
	"fmt"
	"io"
	"mime"
	"os"
	"path"
	"sort"
	"strings"
	"sync"

	"cloud-reader/internal/gdrive"
	"cloud-reader/internal/library"
)

const maxOpenZips = 6 // ~9 MB peak RAM across open Range ZIP central directories

// StreamBufPool provides reusable 32 KB buffers for zero-allocation binary streaming.
var StreamBufPool = sync.Pool{
	New: func() any {
		b := make([]byte, 32*1024)
		return &b
	},
}

// CachedArchive wraps an open zip.Reader with precomputed O(1) entry lookup maps
// and lazily-computed sorted CBZ page lists so repeated chapter/page requests do zero scans or sorts.
type CachedArchive struct {
	key      string
	Reader   *zip.Reader
	closer   io.Closer
	exactMap map[string]*zip.File
	lowerMap map[string]*zip.File

	cbzOnce  sync.Once
	cbzPages []MangaPageInfo
	cbzFiles []*zip.File
}

func newCachedArchive(key string, zr *zip.Reader, closer io.Closer) *CachedArchive {
	n := len(zr.File)
	exact := make(map[string]*zip.File, n)
	lower := make(map[string]*zip.File, n)
	for _, f := range zr.File {
		clean := normalizeZipPath(f.Name)
		if _, ok := exact[clean]; !ok {
			exact[clean] = f
		}
		low := strings.ToLower(clean)
		if _, ok := lower[low]; !ok {
			lower[low] = f
		}
	}
	return &CachedArchive{
		key:      key,
		Reader:   zr,
		closer:   closer,
		exactMap: exact,
		lowerMap: lower,
	}
}

func normalizeZipPath(p string) string {
	if strings.IndexByte(p, '\\') >= 0 {
		p = strings.ReplaceAll(p, "\\", "/")
	}
	return strings.TrimPrefix(path.Clean(p), "/")
}

// FindEntry performs O(1) exact then case-insensitive lookup inside the ZIP archive.
func (a *CachedArchive) FindEntry(target string) *zip.File {
	clean := normalizeZipPath(target)
	if f, ok := a.exactMap[clean]; ok {
		return f
	}
	return a.lowerMap[strings.ToLower(clean)]
}

// CBZPages returns the naturally-sorted image entries of a CBZ archive, computed once per open archive.
func (a *CachedArchive) CBZPages() ([]MangaPageInfo, []*zip.File) {
	a.cbzOnce.Do(func() {
		files := make([]*zip.File, 0, len(a.Reader.File))
		for _, f := range a.Reader.File {
			if f.FileInfo().IsDir() {
				continue
			}
			name := f.Name
			if strings.IndexByte(name, '\\') >= 0 {
				name = strings.ReplaceAll(name, "\\", "/")
			}
			if strings.HasPrefix(name, "__MACOSX/") || strings.HasPrefix(path.Base(name), ".") {
				continue
			}
			if library.IsImageExt(name) {
				files = append(files, f)
			}
		}
		sort.Slice(files, func(i, j int) bool {
			return library.NaturalLess(files[i].Name, files[j].Name)
		})
		pages := make([]MangaPageInfo, len(files))
		for i, f := range files {
			name := f.Name
			if strings.IndexByte(name, '\\') >= 0 {
				name = strings.ReplaceAll(name, "\\", "/")
			}
			pages[i] = MangaPageInfo{
				Index: i,
				Name:  path.Base(name),
				Size:  f.UncompressedSize64,
			}
		}
		a.cbzPages = pages
		a.cbzFiles = files
	})
	return a.cbzPages, a.cbzFiles
}

type zipOpenCall struct {
	done chan struct{}
	arch *CachedArchive
	err  error
}

type ZipCache struct {
	drive *gdrive.Client

	mu       sync.Mutex
	entries  map[string]*CachedArchive
	order    []string
	inflight map[string]*zipOpenCall
}

func NewZipCache(drive *gdrive.Client) *ZipCache {
	return &ZipCache{
		drive:    drive,
		entries:  make(map[string]*CachedArchive, maxOpenZips),
		inflight: make(map[string]*zipOpenCall),
	}
}

// OpenArchive opens (or returns cached) ZIP archive with singleflight coalescing so
// concurrent page/illustration requests share one Google Drive Central Directory fetch.
func (c *ZipCache) OpenArchive(book library.Book) (*CachedArchive, error) {
	key := book.ID + ":" + book.ModifiedTime

	c.mu.Lock()
	if cz, ok := c.entries[key]; ok {
		c.touchLocked(key)
		c.mu.Unlock()
		return cz, nil
	}
	if call, ok := c.inflight[key]; ok {
		c.mu.Unlock()
		<-call.done
		return call.arch, call.err
	}
	call := &zipOpenCall{done: make(chan struct{})}
	c.inflight[key] = call
	c.mu.Unlock()

	var (
		zr     *zip.Reader
		closer io.Closer
		err    error
	)

	switch book.Source {
	case "gdrive":
		if c.drive == nil {
			err = fmt.Errorf("google drive client not configured")
		} else if book.Size <= 0 {
			err = fmt.Errorf("file size unknown for %s", book.Title)
		} else {
			ra := gdrive.NewRangeReaderAt(c.drive, book.SourceID, book.Size)
			zr, err = zip.NewReader(ra, book.Size)
			if err != nil {
				err = fmt.Errorf("open remote zip %s: %w", book.Title, err)
			}
		}
	case "local":
		f, errOpen := os.Open(book.SourceID)
		if errOpen != nil {
			err = errOpen
		} else {
			info, errStat := f.Stat()
			if errStat != nil {
				f.Close()
				err = errStat
			} else {
				zr, err = zip.NewReader(f, info.Size())
				if err != nil {
					f.Close()
					err = fmt.Errorf("open local zip %s: %w", book.Title, err)
				} else {
					closer = f
				}
			}
		}
	default:
		err = fmt.Errorf("unsupported source: %s", book.Source)
	}

	var arch *CachedArchive
	if err == nil {
		arch = newCachedArchive(key, zr, closer)
	}

	c.mu.Lock()
	if err == nil {
		for len(c.order) >= maxOpenZips {
			evictKey := c.order[0]
			copy(c.order, c.order[1:])
			c.order = c.order[:len(c.order)-1]
			if old, ok := c.entries[evictKey]; ok {
				if old.closer != nil {
					old.closer.Close()
				}
				delete(c.entries, evictKey)
			}
		}
		c.entries[key] = arch
		c.order = append(c.order, key)
	}
	call.arch = arch
	call.err = err
	delete(c.inflight, key)
	close(call.done)
	c.mu.Unlock()
	return arch, err
}

func (c *ZipCache) Open(book library.Book) (*zip.Reader, error) {
	arch, err := c.OpenArchive(book)
	if err != nil {
		return nil, err
	}
	return arch.Reader, nil
}

func (c *ZipCache) touchLocked(key string) {
	n := len(c.order)
	if n > 0 && c.order[n-1] == key {
		return
	}
	for i, k := range c.order {
		if k == key {
			copy(c.order[i:], c.order[i+1:])
			c.order[n-1] = key
			return
		}
	}
}

func (c *ZipCache) CloseAll() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, cz := range c.entries {
		if cz.closer != nil {
			_ = cz.closer.Close()
		}
		delete(c.entries, k)
	}
	c.order = nil
}

func ContentTypeForName(name string) string {
	ext := strings.ToLower(path.Ext(name))
	switch ext {
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".png":
		return "image/png"
	case ".webp":
		return "image/webp"
	case ".gif":
		return "image/gif"
	case ".avif":
		return "image/avif"
	case ".svg":
		return "image/svg+xml"
	case ".css":
		return "text/css; charset=utf-8"
	case ".xhtml", ".html", ".htm":
		return "text/html; charset=utf-8"
	case ".woff2":
		return "font/woff2"
	case ".woff":
		return "font/woff"
	case ".ttf":
		return "font/ttf"
	case ".otf":
		return "font/otf"
	}
	if ct := mime.TypeByExtension(ext); ct != "" {
		return ct
	}
	return "application/octet-stream"
}
