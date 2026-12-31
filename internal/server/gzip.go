package server

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"io/fs"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
)

// Use flate level 4: ~95% of DefaultCompression ratio at 2.5-3x faster CPU & lower latency on low-spec containers.
var gzipWriterPool = sync.Pool{
	New: func() any {
		w, _ := gzip.NewWriterLevel(io.Discard, 4)
		return w
	},
}

type gzipResponseWriter struct {
	http.ResponseWriter
	gw          *gzip.Writer
	wroteHeader bool
	shouldGzip  bool
}

func isCompressibleContentType(ct string) bool {
	ct = strings.ToLower(strings.TrimSpace(ct))
	if idx := strings.IndexByte(ct, ';'); idx >= 0 {
		ct = strings.TrimSpace(ct[:idx])
	}
	if ct == "" {
		return false
	}
	return strings.HasPrefix(ct, "text/") ||
		ct == "application/json" ||
		ct == "application/javascript" ||
		ct == "application/x-javascript" ||
		ct == "image/svg+xml" ||
		ct == "application/xml" ||
		ct == "application/xhtml+xml"
}

func (g *gzipResponseWriter) Unwrap() http.ResponseWriter {
	return g.ResponseWriter
}

func (g *gzipResponseWriter) decide() {
	if g.wroteHeader {
		return
	}
	g.wroteHeader = true
	h := g.Header()
	if h.Get("Content-Encoding") != "" {
		return
	}
	if !isCompressibleContentType(h.Get("Content-Type")) {
		return
	}
	g.shouldGzip = true
	h.Del("Content-Length")
	h.Set("Content-Encoding", "gzip")
	if !strings.Contains(h.Get("Vary"), "Accept-Encoding") {
		h.Add("Vary", "Accept-Encoding")
	}
	gw := gzipWriterPool.Get().(*gzip.Writer)
	gw.Reset(g.ResponseWriter)
	g.gw = gw
}

func (g *gzipResponseWriter) WriteHeader(code int) {
	if !g.wroteHeader {
		if code == http.StatusNoContent || code == http.StatusNotModified || code == http.StatusPartialContent {
			g.wroteHeader = true
			g.ResponseWriter.WriteHeader(code)
			return
		}
		g.decide()
		g.ResponseWriter.WriteHeader(code)
	}
}

func (g *gzipResponseWriter) Write(p []byte) (int, error) {
	if !g.wroteHeader {
		if g.Header().Get("Content-Type") == "" {
			g.Header().Set("Content-Type", http.DetectContentType(p))
		}
		g.decide()
	}
	if g.shouldGzip && g.gw != nil {
		return g.gw.Write(p)
	}
	return g.ResponseWriter.Write(p)
}

func (g *gzipResponseWriter) Flush() {
	if g.gw != nil {
		_ = g.gw.Flush()
	}
	if fl, ok := g.ResponseWriter.(http.Flusher); ok {
		fl.Flush()
	}
}

func (g *gzipResponseWriter) Close() {
	if g.gw != nil {
		_ = g.gw.Close()
		g.gw.Reset(io.Discard)
		gzipWriterPool.Put(g.gw)
		g.gw = nil
	}
}

func skipGzipPath(p string) bool {
	return strings.Contains(p, "/audio/stream/") || strings.Contains(p, "/manga/page/") ||
		strings.Contains(p, "/epub-asset/") || strings.Contains(p, "/md-asset/") || strings.Contains(p, "/cover")
}

func acceptsGzip(header string) bool {
	wildcard := false
	for item := range strings.SplitSeq(header, ",") {
		coding, params, _ := strings.Cut(item, ";")
		on := true
		for param := range strings.SplitSeq(params, ";") {
			k, v, _ := strings.Cut(param, "=")
			if strings.EqualFold(strings.TrimSpace(k), "q") {
				v = strings.TrimSpace(v)
				whole, frac, _ := strings.Cut(v, ".")
				digits := len(frac) <= 3 && strings.Trim(frac, "0123456789") == ""
				nonzero := strings.Trim(frac, "0") != ""
				on = digits && ((whole == "1" && !nonzero) || (whole == "0" && nonzero))
			}
		}
		switch strings.ToLower(strings.TrimSpace(coding)) {
		case "x-gzip", "gzip":
			return on
		case "*":
			wildcard = on
		}
	}
	return wildcard
}

func withGzip(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if skipGzipPath(r.URL.Path) || r.Method == http.MethodHead || !acceptsGzip(strings.Join(r.Header.Values("Accept-Encoding"), ",")) {
			next.ServeHTTP(w, r)
			return
		}
		grw := &gzipResponseWriter{ResponseWriter: w}
		defer grw.Close()
		next.ServeHTTP(grw, r)
	})
}

// --- Pre-compressed Embedded Static Assets with Strong ETag & 304 Not Modified ---
// Compresses large embedded bundles (especially 1.2MB vendor/opencc.js & 171KB app.js) ONCE
// on first request, eliminating repeated CPU-heavy gzipping on 256MB containers.

type staticAssetEntry struct {
	raw          []byte
	gz           []byte
	contentType  string
	etag, gzEtag string
}

type embeddedStaticServer struct {
	loadMu sync.Mutex
	fsys   fs.FS

	mu    sync.RWMutex
	cache map[string]*staticAssetEntry
}

func newEmbeddedStaticServer(fsys fs.FS) *embeddedStaticServer {
	return &embeddedStaticServer{
		fsys: fsys,

		cache: make(map[string]*staticAssetEntry, 8),
	}
}

func staticContentType(cleanPath string) string {
	switch strings.ToLower(path.Ext(cleanPath)) {
	case ".html":
		return "text/html; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".js", ".mjs":
		return "application/javascript; charset=utf-8"
	case ".json":
		return "application/json; charset=utf-8"
	case ".svg":
		return "image/svg+xml"
	case ".png":
		return "image/png"
	case ".ico":
		return "image/x-icon"
	default:
		return ""
	}
}

func (e *embeddedStaticServer) load(cleanPath string) (*staticAssetEntry, bool) {
	e.mu.RLock()
	ent, ok := e.cache[cleanPath]
	e.mu.RUnlock()
	if ok {
		return ent, true
	}

	e.loadMu.Lock()
	defer e.loadMu.Unlock()
	e.mu.RLock()
	ent, ok = e.cache[cleanPath]
	e.mu.RUnlock()
	if ok {
		return ent, true
	}
	raw, err := fs.ReadFile(e.fsys, cleanPath)
	if err != nil {
		return nil, false
	}
	ct := staticContentType(cleanPath)
	if ct == "" {
		ct = http.DetectContentType(raw)
	}
	sum := sha256.Sum256(raw)
	etag := `"` + hex.EncodeToString(sum[:8]) + `"`

	var gz []byte
	if isCompressibleContentType(ct) && len(raw) >= 512 {
		var buf bytes.Buffer
		if gw, err := gzip.NewWriterLevel(&buf, gzip.BestCompression); err == nil {
			_, _ = gw.Write(raw)
			_ = gw.Close()
			if buf.Len() < len(raw) {
				gz = buf.Bytes()
			}
		}
	}

	ent = &staticAssetEntry{
		raw:         raw,
		gz:          gz,
		contentType: ct,
		etag:        etag,
		gzEtag:      strings.TrimSuffix(etag, `"`) + `-gz"`,
	}
	e.mu.Lock()
	e.cache[cleanPath] = ent
	e.mu.Unlock()
	return ent, true
}

func (e *embeddedStaticServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Static entries negotiate their own bytes and validators, even for small files.
	if wrapped, ok := w.(*gzipResponseWriter); ok {
		w = wrapped.ResponseWriter
	}
	urlPath := r.URL.Path
	if urlPath == "/" {
		urlPath = "/index.html"
	}
	clean := strings.TrimPrefix(path.Clean(urlPath), "/")
	if clean == "" || clean == "." || strings.Contains(clean, "..") {
		http.NotFound(w, r)
		return
	}

	ent, ok := e.load(clean)
	if !ok {
		http.NotFound(w, r)
		return
	}

	if r.URL.Path == "/sw.js" {
		w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	} else if r.URL.Path == "/" || r.URL.Path == "/index.html" {
		w.Header().Set("Cache-Control", "no-cache, must-revalidate")
	} else if strings.HasPrefix(r.URL.Path, "/vendor/") {
		w.Header().Set("Cache-Control", "public, max-age=604800, immutable")
	} else if r.URL.RawQuery != "" && (r.URL.Path == "/app.js" || r.URL.Path == "/app.css") {
		// Versioned ?v=XX bundles can be cached aggressively while still supporting instant bust on version bump
		w.Header().Set("Cache-Control", "public, max-age=86400")
	} else {
		w.Header().Set("Cache-Control", "no-cache")
	}
	if r.URL.Path == "/sw.js" {
		w.Header().Set("Service-Worker-Allowed", "/")
	}

	compressed := len(ent.gz) > 0 && acceptsGzip(strings.Join(r.Header.Values("Accept-Encoding"), ","))
	tag := ent.etag
	if compressed {
		tag = ent.gzEtag
	}
	w.Header().Set("ETag", tag)
	w.Header().Add("Vary", "Accept-Encoding")
	if checkETagMatch(r.Header.Get("If-None-Match"), tag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}

	w.Header().Set("Content-Type", ent.contentType)
	if compressed {
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("Content-Length", strconv.Itoa(len(ent.gz)))
		if r.Method != http.MethodHead {
			_, _ = w.Write(ent.gz)
		}
		return
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(ent.raw)))
	if r.Method != http.MethodHead {
		_, _ = w.Write(ent.raw)
	}
}

func checkETagMatch(ifNoneMatch, etag string) bool {
	if ifNoneMatch == "" || etag == "" {
		return false
	}
	if strings.TrimSpace(ifNoneMatch) == "*" {
		return true
	}
	for _, part := range strings.Split(ifNoneMatch, ",") {
		p := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(part), "W/"))
		if p == etag {
			return true
		}
	}
	return false
}
