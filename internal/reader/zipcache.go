package reader

import (
	"archive/zip"
	"compress/flate"
	"context"
	"errors"
	"fmt"
	"hash/crc32"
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

const maxZipEntries = 10000
const maxZipEntryBytes = 64 << 20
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
	life     sync.Mutex
	refs     int
	evicted  bool
	drive    *gdrive.Client
	fileID   string
	size     int64
	exactMap map[string]*zip.File
	lowerMap map[string]*zip.File

	cbzOnce  sync.Once
	cbzPages []MangaPageInfo
	cbzFiles []*zip.File
}

func newCachedArchive(key string, zr *zip.Reader, closer io.Closer) (*CachedArchive, error) {
	if len(zr.File) > maxZipEntries {
		return nil, fmt.Errorf("ZIP exceeds %d entries", maxZipEntries)
	}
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
	}, nil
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
	refs int
	done chan struct{}
	arch *CachedArchive
	err  error
}

type ZipCache struct {
	closed bool
	drive  *gdrive.Client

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

// Call Release once after the last read on every successful open.
// OpenArchive opens (or returns cached) ZIP archive with singleflight coalescing so
// concurrent page/illustration requests share one Google Drive Central Directory fetch.
func (c *ZipCache) OpenArchive(book library.Book) (*CachedArchive, error) {
	key := book.ID + ":" + book.ModifiedTime

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, fmt.Errorf("zip cache closed")
	}
	if cz, ok := c.entries[key]; ok {
		cz.life.Lock()
		cz.refs++
		cz.life.Unlock()
		c.touchLocked(key)
		c.mu.Unlock()
		return cz, nil
	}
	if call, ok := c.inflight[key]; ok {
		call.refs++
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
				zr, err = zip.NewReader(&localReader{f, info}, info.Size())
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
		arch, err = newCachedArchive(key, zr, closer)
		if err != nil && closer != nil {
			closer.Close()
		}
	}

	c.mu.Lock()
	if err == nil {
		arch.refs = 1 + call.refs
		if book.Source == "gdrive" {
			arch.drive = c.drive
			arch.fileID = book.SourceID
			arch.size = book.Size
		}
		if c.closed {
			arch.drop(true)
		} else {
			for len(c.order) >= maxOpenZips {
				evictKey := c.order[0]
				copy(c.order, c.order[1:])
				c.order = c.order[:len(c.order)-1]
				if old, ok := c.entries[evictKey]; ok {
					old.drop(true)
					delete(c.entries, evictKey)
				}
			}
			c.entries[key] = arch
			c.order = append(c.order, key)
		}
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
	defer arch.Release()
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
	c.closed = true
	for k, cz := range c.entries {
		cz.drop(true)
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

func (a *CachedArchive) Release() {
	a.drop(false)
}

func (a *CachedArchive) drop(evict bool) {
	a.life.Lock()
	defer a.life.Unlock()
	if evict {
		a.evicted = true
	} else {
		a.refs--
	}
	if a.evicted && a.refs == 0 && a.closer != nil {
		a.closer.Close()
		a.closer = nil
	}
}

type entryStream struct {
	io.Reader
	closeFn func() error
}

func (e *entryStream) Close() error {
	return e.closeFn()
}

func (a *CachedArchive) openEntry(ctx context.Context, f *zip.File) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if f.UncompressedSize64 > maxZipEntryBytes {
		return nil, fmt.Errorf("ZIP entry %q exceeds %d bytes: %w", f.Name, maxZipEntryBytes, ErrTooLarge)
	}
	if a != nil && a.drive != nil && f.CompressedSize64 > 65536 && f.CompressedSize64 <= uint64(a.size) && f.Flags&1 == 0 && (f.Method == zip.Store || f.Method == zip.Deflate) {
		n := int64(f.CompressedSize64)
		if off, err := f.DataOffset(); err == nil && off >= 0 && off <= a.size-n {
			resp, err := a.drive.OpenRangeStream(ctx, a.fileID, fmt.Sprintf("bytes=%d-%d", off, off+n-1))
			if err == nil {
				body := resp.Body
				if resp.StatusCode == 206 && resp.Header.Get("Content-Range") == fmt.Sprintf("bytes %d-%d/%d", off, off+n-1, a.size) {
					var src io.Reader = io.LimitReader(body, n)
					closeFn := body.Close
					if f.Method == zip.Deflate {
						z := flate.NewReader(src)
						src = z
						closeFn = func() error {
							defer body.Close()
							return z.Close()
						}
					}
					return &entryStream{&checkedEntry{src: src, left: f.UncompressedSize64, want: f.CRC32}, closeFn}, nil
				}
				body.Close()
			}
		}
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	return &entryStream{&boundedEntry{rc, maxZipEntryBytes}, rc.Close}, nil
}

type checkedEntry struct {
	src       io.Reader
	left      uint64
	sum, want uint32
}

func (e *checkedEntry) Read(p []byte) (int, error) {
	if e.left > maxZipEntryBytes {
		return 0, fmt.Errorf("ZIP entry exceeds %d bytes", maxZipEntryBytes)
	}
	if e.left == 0 && len(p) > 1 {
		p = p[:1]
	}
	if uint64(len(p)) > e.left && e.left > 0 {
		p = p[:e.left]
	}
	n, err := e.src.Read(p)
	if uint64(n) > e.left {
		return 0, zip.ErrFormat
	}
	e.left -= uint64(n)
	e.sum = crc32.Update(e.sum, crc32.IEEETable, p[:n])
	if err == io.EOF {
		if e.left != 0 {
			return n, io.ErrUnexpectedEOF
		}
		if e.sum != e.want {
			return n, zip.ErrChecksum
		}
	}
	return n, err
}

// Legacy Open and ListCBZPages return raw ZIP handles without a release hook.
// Reopen only after eviction and never read a replacement file with stale offsets.
type localReader struct {
	file *os.File
	info os.FileInfo
}

func (r *localReader) ReadAt(p []byte, off int64) (int, error) {
	n, err := r.file.ReadAt(p, off)
	if !errors.Is(err, os.ErrClosed) {
		return n, err
	}
	f, err := os.Open(r.file.Name())
	if err != nil {
		return 0, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return 0, err
	}
	if !os.SameFile(r.info, info) || info.Size() != r.info.Size() || !info.ModTime().Equal(r.info.ModTime()) {
		return 0, zip.ErrFormat
	}
	return f.ReadAt(p, off)
}

type boundedEntry struct {
	src  io.Reader
	left int64
}

func (r *boundedEntry) Read(p []byte) (int, error) {
	if r.left == 0 && len(p) > 0 {
		var probe [1]byte
		n, err := r.src.Read(probe[:])
		if n > 0 {
			return 0, ErrTooLarge
		}
		return 0, err
	}
	n, err := r.src.Read(p[:min(int64(len(p)), r.left)])
	r.left -= int64(n)
	return n, err
}
