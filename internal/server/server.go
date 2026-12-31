package server

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"cloud-reader/internal/archiver"
	"cloud-reader/internal/config"
	"cloud-reader/internal/gdrive"
	"cloud-reader/internal/library"
	"cloud-reader/internal/mobileconfig"
	"cloud-reader/internal/ops"
	"cloud-reader/internal/pcqueue"
	"cloud-reader/internal/reader"
	"cloud-reader/internal/sources"
	"cloud-reader/internal/tunnel"
)

//go:embed web/*
var webFiles embed.FS

type coverFlightCall struct {
	done chan struct{}
	data []byte
	ct   string
	err  error
}

type loginEntry struct {
	count    int
	resetAt  time.Time
	lastSeen time.Time
}

type Server struct {
	sessionMACKey          []byte
	sessionVersion         atomic.Int64
	sessionMu              sync.Mutex
	sessions               map[string]int64
	driveInitErr           error
	switchMu               sync.Mutex
	switches               map[string]loginEntry
	cfg                    *config.Config
	drive                  *gdrive.Client
	store                  *library.Store
	sources                *sources.Manager
	archiver               *archiver.Manager
	updater                *sources.UpdateChecker
	ops                    *ops.Manager
	pcQueue                *pcqueue.Manager
	tunnel                 atomic.Pointer[tunnel.Manager]
	warming, rescanPending atomic.Bool
	bgCtx                  context.Context
	bgCancel               context.CancelFunc
	workerMu               sync.Mutex
	workerFailures         map[string]loginEntry
	loginMu                sync.Mutex
	failures               map[string]loginEntry
	missing                sync.Map
	zipCache               *reader.ZipCache
	startedAt              time.Time

	driveScanner              *library.GDriveScanner
	scanMu                    sync.Mutex
	scanning                  bool
	scanSeq, completedScanSeq uint64
	lastErr                   string

	// Singleflight deduplication for cover fetch + thumbnail decode
	coverMu     sync.Mutex
	coverFlight map[string]*coverFlightCall

	// Small bounded in-memory caches for parsed EPUB metadata, rendered chapters, TXT & MD chapters
	metaMu      sync.Mutex
	epubMetas   map[string]*reader.EPUBMeta
	epubChCache map[string]string
	epubChOrder []string
	txtCache    map[string][]reader.TXTChapter
	mdCache     map[string][]reader.MDChapter
}

func New(cfg *config.Config, drive *gdrive.Client, store *library.Store, srcMgr *sources.Manager, tun *tunnel.Manager) *Server {
	bgCtx, bgCancel := context.WithCancel(context.Background())
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		panic(err)
	}
	key := hmac.New(sha256.New, secret)
	key.Write([]byte(cfg.AppPassword))
	s := &Server{sessionMACKey: key.Sum(nil),
		cfg:         cfg,
		drive:       drive,
		store:       store,
		sources:     srcMgr,
		bgCtx:       bgCtx,
		bgCancel:    bgCancel,
		failures:    make(map[string]loginEntry),
		zipCache:    reader.NewZipCache(drive),
		startedAt:   time.Now(),
		coverFlight: make(map[string]*coverFlightCall),
		epubMetas:   make(map[string]*reader.EPUBMeta),
		epubChCache: make(map[string]string, 12),
		txtCache:    make(map[string][]reader.TXTChapter),
		mdCache:     make(map[string][]reader.MDChapter),
	}
	s.SetTunnel(tun)
	if drive != nil && cfg.GDriveFolderID != "" {
		s.driveScanner = library.NewGDriveScanner(drive, cfg.GDriveFolderID)
	}
	return s
}

func (s *Server) SetTunnel(tun *tunnel.Manager) {
	s.tunnel.Store(tun)
}

func (s *Server) SetArchiver(a *archiver.Manager) {
	s.archiver = a
}

func (s *Server) SetUpdateChecker(uc *sources.UpdateChecker) {
	s.updater = uc
}

func (s *Server) SetOps(o *ops.Manager) {
	s.ops = o
}

func (s *Server) SetPCQueue(q *pcqueue.Manager) {
	s.pcQueue = q
}

// SetDriveInitError is called before starting scans.
func (s *Server) SetDriveInitError(err error) { s.driveInitErr = err }

func (s *Server) ScanLibrary(ctx context.Context) (int, error) {
	if !s.beginScan(true) {
		return 0, fmt.Errorf("scan already in progress")
	}
	return s.runScan(ctx)
}

func (s *Server) beginScan(queue bool) bool {
	started, _ := s.reserveScan(queue)
	return started
}

// reserveScan allocates the completion target under the same lock as queueing.
// Concurrent callers share a single pending pass.
func (s *Server) reserveScan(queue bool) (bool, uint64) {
	s.scanMu.Lock()
	defer s.scanMu.Unlock()
	if s.scanning {
		if queue && !s.rescanPending.Swap(true) {
			s.scanSeq++
		}
		return false, s.scanSeq
	}
	s.scanSeq++
	s.scanning = true
	s.lastErr = ""
	return true, s.scanSeq
}

func (s *Server) runScan(ctx context.Context) (int, error) {
	var cancel context.CancelFunc
	for {
		count, err := s.scanOnce(ctx)
		if cancel != nil {
			cancel()
		}
		s.scanMu.Lock()
		s.completedScanSeq++
		s.lastErr = ""
		if err != nil {
			s.lastErr = err.Error()
		}
		if !s.rescanPending.Swap(false) || s.bgCtx.Err() != nil {
			s.scanning = false
			s.scanMu.Unlock()
			return count, err
		}
		s.scanMu.Unlock()
		ctx, cancel = context.WithTimeout(s.bgCtx, 2*time.Minute)
	}
}

func (s *Server) scanOnce(ctx context.Context) (count int, scanErr error) {
	s.missing.Range(func(k, v any) bool {
		if time.Now().After(v.(time.Time)) {
			s.missing.CompareAndDelete(k, v)
		}
		return true
	})
	var allBooks []library.Book
	var partialErr error
	succeeded := false
	seen := map[string]bool{}
	failed := map[string]bool{}
	merge := func(source string, books []library.Book, err error) {
		if err == nil {
			succeeded = true
		} else {
			failed[source] = true
			partialErr = errors.Join(partialErr, fmt.Errorf("%s: %w", source, err))
		}
		for _, book := range books {
			if !seen[book.ID] {
				seen[book.ID] = true
				allBooks = append(allBooks, book)
			}
		}
	}
	type result struct {
		books []library.Book
		err   error
	}
	var cloud, local, archive result
	var wg sync.WaitGroup
	if s.driveScanner != nil {
		wg.Go(func() { cloud.books, cloud.err = s.driveScanner.Scan(ctx, false) })
	} else if s.drive == nil && (s.driveInitErr != nil || s.cfg.GDriveFolderID != "") {
		cloud.err = s.driveInitErr
		if cloud.err == nil {
			cloud.err = errors.New("Google Drive client unavailable")
		}
	}
	if s.cfg.LocalLibraryDir != "" {
		wg.Go(func() { local.books, local.err = library.ScanLocalContext(ctx, s.cfg.LocalLibraryDir) })
	}
	if s.archiver != nil {
		wg.Go(func() { archive.books, archive.err = library.ScanLocalContext(ctx, s.archiver.ArchiveDir()) })
	}
	wg.Wait()
	if s.driveScanner != nil || cloud.err != nil {
		merge("gdrive", cloud.books, cloud.err)
	}
	if s.cfg.LocalLibraryDir != "" {
		merge("local", local.books, local.err)
	}
	if s.archiver != nil && !os.IsNotExist(archive.err) {
		merge("local", archive.books, archive.err)
	}
	if partialErr != nil {
		for _, book := range s.store.GetIndex().Books {
			if failed[book.Source] && !seen[book.ID] {
				allBooks = append(allBooks, book)
			}
		}
		if !succeeded && len(seen) == 0 {
			return 0, partialErr
		}
	}
	if err := s.store.SetBooks(allBooks); err != nil {
		return 0, errors.Join(partialErr, err)
	}
	// Smart cache invalidation: keep unchanged books' parsed caches warm across periodic 10-min scans!
	validKeys := make(map[string]struct{}, len(allBooks))
	for _, b := range allBooks {
		validKeys[b.ID+":"+b.ModifiedTime] = struct{}{}
	}
	s.metaMu.Lock()
	for k := range s.epubMetas {
		if _, ok := validKeys[k]; !ok {
			delete(s.epubMetas, k)
		}
	}
	for k := range s.txtCache {
		if _, ok := validKeys[k]; !ok {
			delete(s.txtCache, k)
		}
	}
	for k := range s.mdCache {
		if _, ok := validKeys[k]; !ok {
			delete(s.mdCache, k)
		}
	}
	keptOrder := s.epubChOrder[:0]
	for _, ck := range s.epubChOrder {
		// ck format: "<bookID>:<modTime>|<chapterHref>"
		prefix := ck
		if sep := strings.IndexByte(ck, '|'); sep > 0 {
			prefix = ck[:sep]
		}
		if _, ok := validKeys[prefix]; ok {
			keptOrder = append(keptOrder, ck)
		} else {
			delete(s.epubChCache, ck)
		}
	}
	s.epubChOrder = keptOrder
	s.metaMu.Unlock()

	// Gently pre-warm uncached cover thumbnails in background so mobile shelf loads instantly!
	go s.prewarmCoversAsync(allBooks)

	return len(allBooks), partialErr
}

func (s *Server) prewarmCoversAsync(books []library.Book) {
	if !s.warming.CompareAndSwap(false, true) {
		return
	}
	defer s.warming.Store(false)
	warmed := 0
	for _, b := range books {
		if warmed >= 20 || s.bgCtx.Err() != nil {
			return
		}
		if s.archiver != nil && s.archiver.IsBusy() {
			return
		}
		if s.coverMissing(coverKey(b)) || s.store.HasCoverCache(coverKey(b)) {
			continue
		}
		ctx, cancel := context.WithTimeout(s.bgCtx, 20*time.Second)
		data, _, err := s.loadAndCacheCover(ctx, b)
		cancel()
		if err == nil && len(data) > 0 {
			warmed++
		}
		select {
		case <-s.bgCtx.Done():
			return
		case <-time.After(150 * time.Millisecond):
		}
	}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	// Public routes (icon, mobileconfig, auth)
	mux.HandleFunc("/apple-touch-icon.png", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Cache-Control", "public, max-age=604800")
		_, _ = w.Write(mobileconfig.AppIconPNG())
	})
	mux.HandleFunc("/api/auth/status", s.handleAuthStatus)
	mux.HandleFunc("/api/auth/login", s.handleAuthLogin)
	mux.HandleFunc("/api/auth/logout", s.handleAuthLogout)
	mux.HandleFunc("/api/", s.requireAuth(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 404, map[string]string{"error": "not found"})
	}))
	mux.HandleFunc("/api/descriptions", s.requireAuth(s.handleDescriptions))
	mux.HandleFunc("/api/bootstrap", s.handleBootstrap)

	// Protected API routes
	mux.HandleFunc("/api/stats", s.requireAuth(s.handleStats))
	mux.HandleFunc("/api/books", s.requireAuth(s.handleBooks))
	mux.HandleFunc("/api/scan", s.requireAuthOrWorker(s.handleScan))
	mux.HandleFunc("/api/progress", s.requireAuth(s.handleProgress))
	mux.HandleFunc("/api/profile", s.requireAuth(s.handleProfile))
	mux.HandleFunc("/api/profile/switch", s.requireAuth(s.handleProfileSwitch))
	mux.HandleFunc("/api/profile/import-legacy", s.requireAuth(s.handleProfileImportLegacy))
	mux.HandleFunc("/api/mobileconfig", s.requireAuth(s.handleMobileConfig))
	mux.HandleFunc("/api/books/", s.requireAuth(s.handleBookSubroutes))
	mux.HandleFunc("/api/img-proxy", s.requireAuth(limitExpensive(s.handleImgProxy)))
	mux.HandleFunc("/api/sources", s.requireAuth(s.handleSourcesList))
	mux.HandleFunc("/api/sources/refresh", s.requireAuth(limitExpensive(s.handleSourcesRefresh)))
	mux.HandleFunc("/api/sources/repos", s.requireAuth(limitExpensive(s.handleSourcesRepos)))
	mux.HandleFunc("/api/sources/", s.requireAuth(limitExpensive(s.handleSourceSubroutes)))
	mux.HandleFunc("/api/favorites", s.requireAuth(s.handleFavorites))
	mux.HandleFunc("/api/favorites/seen", s.requireAuth(s.handleFavoriteSeen))
	mux.HandleFunc("/api/categories", s.requireAuth(s.handleCategories))
	mux.HandleFunc("/api/updates/status", s.requireAuth(s.handleUpdatesStatus))
	mux.HandleFunc("/api/updates/check", s.requireAuth(s.handleUpdatesCheck))
	mux.HandleFunc("/api/updates/config", s.requireAuth(s.handleUpdatesConfig))
	mux.HandleFunc("/api/archive/start", s.requireAuth(s.handleArchiveStart))
	mux.HandleFunc("/api/archive/jobs", s.requireAuth(s.handleArchiveJobs))
	mux.HandleFunc("/api/archive/history", s.requireAuth(s.handleArchiveHistory))
	mux.HandleFunc("/api/backup/status", s.requireAuth(s.handleBackupStatus))
	mux.HandleFunc("/api/backup/now", s.requireAuth(s.handleBackupNow))
	mux.HandleFunc("/api/backup/download", s.requireAuth(s.handleBackupDownload))
	mux.HandleFunc("/api/backup/restore", s.requireAuth(s.handleBackupRestore))
	mux.HandleFunc("/api/pc-queue/enqueue", s.requireAuthOrWorker(s.handlePCQueueEnqueue))
	mux.HandleFunc("/api/pc-queue/shortcut", s.requireAuthOrWorker(s.handlePCQueueShortcut))
	mux.HandleFunc("/api/pc-queue/list", s.requireAuthOrWorker(s.handlePCQueueList))
	mux.HandleFunc("/api/pc-queue/claim", s.requireAuthOrWorker(s.handlePCQueueClaim))
	mux.HandleFunc("/api/pc-queue/report", s.requireAuthOrWorker(s.handlePCQueueReport))
	mux.HandleFunc("/api/pc-queue/delete", s.requireAuthOrWorker(s.handlePCQueueDelete))
	mux.HandleFunc("/api/pc-queue/source-prefs", s.requireAuthOrWorker(s.handlePCQueueSourcePrefs))

	// Embedded Web UI (pre-compressed gzip + strong ETag + 304 Not Modified)
	webSub, err := fs.Sub(webFiles, "web")
	if err != nil {
		log.Fatalf("embed web fs: %v", err)
	}
	staticSrv := newEmbeddedStaticServer(webSub)
	mux.Handle("/", staticSrv)

	return withSecurityHeaders(withGzip(s.withCSRF(mux)))
}

func firstCSV(v string) string {
	if i := strings.IndexByte(v, ','); i >= 0 {
		v = v[:i]
	}
	return strings.TrimSpace(v)
}

func isHTTPS(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(firstCSV(r.Header.Get("X-Forwarded-Proto")), "https")
}

func normalizeOriginHost(scheme, host string) string {
	h := strings.ToLower(strings.TrimSpace(host))
	if scheme == "https" {
		return strings.TrimSuffix(h, ":443")
	}
	if scheme == "http" {
		return strings.TrimSuffix(h, ":80")
	}
	return h
}

func (s *Server) sameOriginURL(raw string, r *http.Request) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return false
	}
	reqScheme := "http"
	if isHTTPS(r) {
		reqScheme = "https"
	}
	if !strings.EqualFold(u.Scheme, reqScheme) {
		return false
	}
	gotHost := normalizeOriginHost(reqScheme, u.Host)
	if gotHost == normalizeOriginHost(reqScheme, r.Host) {
		return true
	}
	if xfh := firstCSV(r.Header.Get("X-Forwarded-Host")); xfh != "" {
		return gotHost == normalizeOriginHost(reqScheme, xfh)
	}
	return false
}

var bodylessPostPaths = map[string]bool{
	"/api/scan":                  true,
	"/api/sources/refresh":       true,
	"/api/backup/now":            true,
	"/api/profile/import-legacy": true,
	"/api/auth/logout":           true,
	"/api/pc-queue/shortcut":     true,
	"/api/pc-queue/delete":       true,
}

func withSecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Content-Security-Policy", "object-src 'none'; base-uri 'self'; frame-ancestors 'none'")
		next.ServeHTTP(w, r)
	})
}

func setAssetHeaders(w http.ResponseWriter, ct string) {
	h := w.Header()
	h.Set("Content-Security-Policy", "sandbox; default-src 'none'")
	h.Set("X-Content-Type-Options", "nosniff")
	if ct == "" {
		return
	}
	h.Set("Content-Type", ct)
	media, _, _ := strings.Cut(ct, ";")
	switch strings.ToLower(strings.TrimSpace(media)) {
	case "text/html", "application/xhtml+xml", "image/svg+xml", "text/javascript", "application/javascript":
		h.Set("Content-Disposition", "attachment")
	}
}

func (s *Server) withCSRF(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/") {
			next.ServeHTTP(w, r)
			return
		}
		switch r.Method {
		case http.MethodGet, http.MethodHead:
			switch strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))) {
			case "", "same-site", "same-origin", "none":
				next.ServeHTTP(w, r)
			default:
				writeJSON(w, http.StatusForbidden, map[string]string{"error": "cross-site request blocked"})
			}
			return
		case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		default:
			next.ServeHTTP(w, r)
			return
		}
		if sfs := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))); sfs != "" && sfs != "same-origin" && sfs != "none" {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "cross-site request blocked"})
			return
		}
		if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
			if strings.EqualFold(origin, "null") || !s.sameOriginURL(origin, r) {
				writeJSON(w, http.StatusForbidden, map[string]string{"error": "origin mismatch"})
				return
			}
		} else if sfs := strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")); sfs == "" {
			if ref := strings.TrimSpace(r.Header.Get("Referer")); ref != "" && !s.sameOriginURL(ref, r) {
				writeJSON(w, http.StatusForbidden, map[string]string{"error": "referer mismatch"})
				return
			}
		}
		if r.Method != http.MethodDelete && !bodylessPostPaths[r.URL.Path] {
			ct := strings.ToLower(r.Header.Get("Content-Type"))
			if !strings.Contains(ct, "application/json") && strings.TrimSpace(r.Header.Get("X-Requested-With")) == "" {
				// Validate header-only requests through the same limiter as JSON requests.
				if workerSecretFromHeader(r) != "" && !s.isAuthed(r) {
					if status := s.workerAuthStatus(r); status != http.StatusOK {
						writeJSON(w, status, map[string]string{"error": http.StatusText(status)})
						return
					}
					r = r.WithContext(context.WithValue(r.Context(), verifiedWorkerKey{}, true))
				} else if !s.hasValidWorkerSecret(r) {
					writeJSON(w, http.StatusUnsupportedMediaType, map[string]string{"error": "application/json or X-Requested-With required"})
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

// --- Auth ---

func (s *Server) authToken() string {
	exp := time.Now().Add(30 * 24 * time.Hour).Unix()
	token := s.signSession(exp, s.sessionVersion.Load())
	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	if s.sessions == nil {
		s.sessions = make(map[string]int64)
	}
	// Evict the earliest expiry when the active session limit is reached.
	if len(s.sessions) >= 1024 {
		var oldest string
		for id, until := range s.sessions {
			if oldest == "" || until < s.sessions[oldest] {
				oldest = id
			}
		}
		delete(s.sessions, oldest)
	}
	s.sessions[token] = exp
	return token
}

func (s *Server) signSession(exp, version int64) string {
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		panic(err)
	}
	return s.signedToken(exp, version, hex.EncodeToString(nonce[:]))
}

func (s *Server) signedToken(exp, version int64, nonce string) string {
	payload := fmt.Sprintf("%d.%d.%s", exp, version, nonce)
	mac := hmac.New(sha256.New, s.sessionMACKey)
	mac.Write([]byte(payload))

	return payload + "." + hex.EncodeToString(mac.Sum(nil))
}

func (s *Server) passwordRequired() bool { return s.cfg.AppPassword != "" || s.cfg.TSFunnel }

func (s *Server) isAuthed(r *http.Request) bool {
	if strings.TrimSpace(s.cfg.AppPassword) == "" {
		return !s.cfg.TSFunnel
	}
	c, err := r.Cookie("cr_session")
	if err != nil {
		return false
	}
	parts := strings.Split(c.Value, ".")
	if len(parts) != 4 || len(parts[2]) != 32 || len(s.sessionMACKey) != 32 {
		return false
	}
	exp, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || time.Now().Unix() >= exp {
		return false
	}
	version, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || version != s.sessionVersion.Load() || !hmac.Equal([]byte(c.Value), []byte(s.signedToken(exp, version, parts[2]))) {
		return false
	}
	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	return s.sessions[c.Value] == exp
}

func (s *Server) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.isAuthed(r) {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized"})
			return
		}
		next(w, r)
	}
}

func (s *Server) handleAuthStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"passwordRequired": s.passwordRequired(),
		"authenticated":    s.isAuthed(r),
		"appTitle":         s.cfg.AppTitle,
	})
}

// handleBootstrap combines auth + profile + books + progress + sources + favorites + categories + status
// into ONE single HTTP request (cutting cold-boot RTTs from 4 sequential rounds down to 1!) with ETag/304.
func (s *Server) handleBootstrap(w http.ResponseWriter, r *http.Request) {
	authed := s.isAuthed(r)
	if !authed {
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, map[string]any{
			"passwordRequired": s.passwordRequired(),
			"authenticated":    false,
			"appTitle":         s.cfg.AppTitle,
		})
		return
	}

	uid := s.ensureUserID(w, r)
	snapshot := s.store.GetSlimBooksSnapshot()
	progress := s.store.GetUserProgress(uid)

	var (
		srcList      []sources.SourceMeta
		repos        []string
		favorites    []sources.Favorite
		categories   []string
		runnerActive bool
	)
	if s.sources != nil {
		srcList = s.sources.ListSources()
		repos = s.sources.GetRepoURLs()
		favorites = s.sources.ListUserFavorites(uid)
		categories = s.sources.GetUserCategories(uid)
		runnerActive = s.sources.RunnerActive()
	} else {
		srcList = []sources.SourceMeta{}
		repos = []string{}
		favorites = []sources.Favorite{}
		categories = []string{}
	}

	var updateStatus any
	if s.updater != nil {
		updateStatus = s.updater.Status()
	}
	var backupStatus any
	if s.ops != nil {
		backupStatus = s.ops.BackupStatus()
	}
	uploadReady := s.archiver != nil && s.archiver.UploadConfigured()

	payload := map[string]any{
		"passwordRequired": s.passwordRequired(),
		"authenticated":    true,
		"appTitle":         s.cfg.AppTitle,
		"userId":           uid,
		"profile": map[string]any{
			"userId":        uid,
			"progressCount": len(progress),
			"favoriteCount": len(favorites),
			"hasLegacy":     s.hasLegacyUserData(),
		},
		"descriptions":     s.store.GetDescriptions(),
		"scannedAt":        snapshot.ScannedAt,
		"progress":         progress,
		"sources":          srcList,
		"repos":            repos,
		"favorites":        favorites,
		"categories":       categories,
		"runnerActive":     runnerActive,
		"updateStatus":     updateStatus,
		"backupStatus":     backupStatus,
		"driveConfigured":  s.drive != nil && s.cfg.GDriveFolderID != "",
		"driveUploadReady": uploadReady,
		"localConfigured":  s.cfg.LocalLibraryDir != "",
	}

	raw, err := json.Marshal(payload)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	// Append the pre-encoded array without making encoding/json rescan it.
	raw = append(raw[:len(raw)-1], `,"books":`...)
	digest := sha256.New()
	digest.Write(raw)
	snapshot.WriteTo(digest)
	digest.Write([]byte("}"))
	if _, ok := w.(*gzipResponseWriter); ok {
		digest.Write([]byte("-gz"))
	}
	etag := `"` + hex.EncodeToString(digest.Sum(nil)[:8]) + `"`
	w.Header().Set("ETag", etag)
	w.Header().Set("Vary", "Cookie, Accept-Encoding")
	w.Header().Set("Cache-Control", "private, no-cache")
	if checkETagMatch(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
	snapshot.WriteTo(w)
	io.WriteString(w, "}")
}

func checkCredential(r *http.Request, mu *sync.Mutex, store *map[string]loginEntry, valid func() bool) int {
	return checkAttempts(r, mu, store, 8, valid)
}

// A nil credential check counts every request, including successful switches.
func checkAttempts(r *http.Request, mu *sync.Mutex, store *map[string]loginEntry, limit int, valid func() bool) int {
	ip, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil || ip == "" {
		ip = strings.TrimSpace(r.RemoteAddr)
	}
	now := time.Now()
	mu.Lock()
	defer mu.Unlock()
	if *store == nil {
		*store = make(map[string]loginEntry)
	}
	entries := *store
	ent := entries[ip]
	if now.After(ent.resetAt) {
		ent = loginEntry{resetAt: now.Add(time.Minute), lastSeen: now}
	}
	if ent.count >= limit {
		ent.lastSeen = now
		entries[ip] = ent
		return http.StatusTooManyRequests
	}
	if valid == nil || !valid() {
		if _, exists := entries[ip]; !exists && len(entries) >= 4096 {
			for k, v := range entries {
				if now.After(v.resetAt) {
					delete(entries, k)
				}
			}
			if len(entries) >= 4096 {
				var evictKey string
				var evictEnt loginEntry
				first := true
				for k, v := range entries {
					if first || v.count < evictEnt.count || (v.count == evictEnt.count && v.lastSeen.Before(evictEnt.lastSeen)) {
						evictKey, evictEnt, first = k, v, false
					}
				}
				if !first {
					delete(entries, evictKey)
				}
			}
		}
		ent.count++
		ent.lastSeen = now
		entries[ip] = ent
		if valid == nil {
			return http.StatusOK
		}
		return http.StatusUnauthorized
	}
	delete(entries, ip)
	return http.StatusOK
}

func (s *Server) handleAuthLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Password string `json:"password"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid request"})
		return
	}
	if s.cfg.TSFunnel && strings.TrimSpace(s.cfg.AppPassword) == "" {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "Funnel requires APP_PASSWORD"})
		return
	}
	status := checkCredential(r, &s.loginMu, &s.failures, func() bool {
		return strings.TrimSpace(s.cfg.AppPassword) == "" || subtle.ConstantTimeCompare([]byte(req.Password), []byte(s.cfg.AppPassword)) == 1
	})
	if status != http.StatusOK {
		message := "密碼錯誤"
		if status == http.StatusTooManyRequests {
			message = "too many attempts"
		}
		writeJSON(w, status, map[string]string{"error": message})
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     "cr_session",
		Secure:   isHTTPS(r),
		Value:    s.authToken(),
		Path:     "/",
		MaxAge:   86400 * 30,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleAuthLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		writeJSON(w, 405, map[string]string{"error": "POST required"})
		return
	}
	if !s.isAuthed(r) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	if c, err := r.Cookie("cr_session"); err == nil {
		s.sessionMu.Lock()
		delete(s.sessions, c.Value)
		s.sessionMu.Unlock()
	}
	http.SetCookie(w, &http.Cookie{
		Name: "cr_session", Secure: isHTTPS(r), Value: "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// --- Stats & Library ---

func (s *Server) handleStats(w http.ResponseWriter, r *http.Request) {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)

	var apiCalls, rangeCalls, rangeBytes int64
	driveEmail := ""
	if s.drive != nil {
		apiCalls, rangeCalls, rangeBytes = s.drive.Stats()
		driveEmail = s.drive.ClientEmail()
	}

	idx := s.store.GetIndex()
	s.scanMu.Lock()
	scanning := s.scanning
	seq, completed, pending := s.scanSeq, s.completedScanSeq, s.rescanPending.Load()
	lastErr := s.lastErr
	s.scanMu.Unlock()

	runnerActive := false
	sourceCount := 0
	if s.sources != nil {
		runnerActive = s.sources.RunnerActive()
		sourceCount = len(s.sources.ListSources())
	}
	var tunStatus tunnel.Status
	if tun := s.tunnel.Load(); tun != nil {
		tunStatus = tun.Status()
	}

	uploadConfigured := false
	if s.archiver != nil {
		uploadConfigured = s.archiver.UploadConfigured()
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"appTitle":           s.cfg.AppTitle,
		"appVersion":         s.cfg.AppVersion,
		"allocMB":            round2(float64(ms.Alloc) / (1024 * 1024)),
		"heapInuseMB":        round2(float64(ms.HeapInuse) / (1024 * 1024)),
		"sysMB":              round2(float64(ms.Sys) / (1024 * 1024)),
		"memLimitMB":         s.cfg.MemLimitMB,
		"goroutines":         runtime.NumGoroutine(),
		"uptimeSec":          int64(time.Since(s.startedAt).Seconds()),
		"cacheSizeMB":        round2(float64(s.store.CacheSizeBytes()) / (1024 * 1024)),
		"maxCacheMB":         s.cfg.MaxCacheMB,
		"driveConfigured":    s.drive != nil && s.cfg.GDriveFolderID != "",
		"driveUploadReady":   uploadConfigured,
		"driveHasKey":        s.drive != nil,
		"driveFolderID":      s.cfg.GDriveFolderID,
		"driveEmail":         driveEmail,
		"localConfigured":    s.cfg.LocalLibraryDir != "",
		"driveApiCalls":      apiCalls,
		"driveRangeCalls":    rangeCalls,
		"driveRangeMB":       round2(float64(rangeBytes) / (1024 * 1024)),
		"bookCount":          len(idx.Books),
		"scannedAt":          idx.ScannedAt,
		"scanning":           scanning,
		"scanSeq":            seq,
		"completedScanSeq":   completed,
		"scanPending":        pending,
		"lastError":          lastErr,
		"pluginRunnerActive": runnerActive,
		"sourceCount":        sourceCount,
		"tunnel":             tunStatus,
	})
}

// --- Per-User Reading Profile Cookie (cr_uid) ---

var validUserIDRe = regexp.MustCompile(`^[a-zA-Z0-9_-]{6,64}$`)

var validSwitchUserIDRe = regexp.MustCompile(`^[a-zA-Z0-9_-]{12,64}$`)

func generateUserID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func (s *Server) setUserIDCookie(w http.ResponseWriter, r *http.Request, uid string) {
	http.SetCookie(w, &http.Cookie{
		Name:     "cr_uid",
		Secure:   isHTTPS(r),
		Value:    uid,
		Path:     "/",
		MaxAge:   86400 * 365 * 2, // 2 years persistent per browser/device
		HttpOnly: false,
		SameSite: http.SameSiteLaxMode,
	})
}

func (s *Server) ensureUserID(w http.ResponseWriter, r *http.Request) string {
	if c, err := r.Cookie("cr_uid"); err == nil && validUserIDRe.MatchString(c.Value) {
		return c.Value
	}
	uid := generateUserID()
	s.setUserIDCookie(w, r, uid)
	return uid
}

func (s *Server) hasLegacyUserData() bool {
	if s.store.HasLegacyProgress() {
		return true
	}
	return s.sources != nil && s.sources.HasLegacyFavorites()
}

func (s *Server) handleProfile(w http.ResponseWriter, r *http.Request) {
	uid := s.ensureUserID(w, r)
	prog := s.store.GetUserProgress(uid)
	favCount := 0
	if s.sources != nil {
		favCount = len(s.sources.ListUserFavorites(uid))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"userId":        uid,
		"progressCount": len(prog),
		"favoriteCount": favCount,
		"hasLegacy":     s.hasLegacyUserData(),
	})
}

func (s *Server) handleProfileSwitch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if checkAttempts(r, &s.switchMu, &s.switches, 10, nil) == http.StatusTooManyRequests {
		writeJSON(w, 429, map[string]string{"error": "too many switches"})
		return
	}
	var req struct {
		UserID string `json:"userId"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}
	uid := strings.TrimSpace(req.UserID)
	if uid == "" {
		uid = generateUserID()
	}
	if !validSwitchUserIDRe.MatchString(uid) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "同步碼格式無效（僅限 12~64 碼英數字、- 或 _）"})
		return
	}
	s.setUserIDCookie(w, r, uid)
	prog := s.store.GetUserProgress(uid)
	favs := []sources.Favorite{}
	cats := append([]string(nil), sources.DefaultCategories...)
	if s.sources != nil {
		favs = s.sources.ListUserFavorites(uid)
		cats = s.sources.GetUserCategories(uid)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":            true,
		"userId":        uid,
		"progressCount": len(prog),
		"favoriteCount": len(favs),
		"progress":      prog,
		"favorites":     favs,
		"categories":    cats,
	})
}

func (s *Server) handleProfileImportLegacy(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	uid := s.ensureUserID(w, r)
	n, err := s.store.ImportLegacyProgress(uid)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	nFav, nCat := 0, 0
	favs := []sources.Favorite{}
	cats := append([]string(nil), sources.DefaultCategories...)
	if s.sources != nil {
		nFav, nCat, err = s.sources.ImportLegacyShelf(uid)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		favs = s.sources.ListUserFavorites(uid)
		cats = s.sources.GetUserCategories(uid)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                 true,
		"imported":           n,
		"importedFavorites":  nFav,
		"importedCategories": nCat,
		"progress":           s.store.GetUserProgress(uid),
		"favorites":          favs,
		"categories":         cats,
	})
}

func (s *Server) handleBooks(w http.ResponseWriter, r *http.Request) {
	uid := s.ensureUserID(w, r)
	snapshot := s.store.GetSlimBooksSnapshot()
	progress, err := json.Marshal(s.store.GetUserProgress(uid))
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	_, gzip := w.(*gzipResponseWriter)
	tag := fmt.Sprintf(`"%s-%d-%d-%t-%x"`, uid, snapshot.Version, snapshot.ScannedAt.UnixNano(), gzip, sha256.Sum256(progress))
	w.Header().Set("ETag", tag)
	w.Header().Set("Cache-Control", "private, no-cache")
	w.Header().Set("Vary", "Cookie, Accept-Encoding")
	if checkETagMatch(r.Header.Get("If-None-Match"), tag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	// uid is restricted to URL-safe ASCII by ensureUserID.
	fmt.Fprintf(w, `{"scannedAt":%q,"userId":%q,"books":`, snapshot.ScannedAt.Format(time.RFC3339Nano), uid)
	snapshot.WriteTo(w)
	io.WriteString(w, `,"progress":`)
	w.Write(progress)
	io.WriteString(w, "}\n")
}

func (s *Server) handleScan(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if r.URL.Query().Get("async") == "1" {
		started, seq := s.reserveScan(true)
		status := http.StatusOK
		if started {
			status = http.StatusAccepted
			go func() {
				ctx, cancel := context.WithTimeout(s.bgCtx, 2*time.Minute)
				defer cancel()
				_, _ = s.runScan(ctx)
			}()
		}
		writeJSON(w, status, map[string]any{"scanSeq": seq, "ok": true, "started": started, "scanning": true})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 120*time.Second)
	defer cancel()
	count, err := s.ScanLibrary(ctx)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "count": count})
}

func (s *Server) handleProgress(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	uid := s.ensureUserID(w, r)
	var p library.Progress
	if err := json.NewDecoder(io.LimitReader(r.Body, 65536)).Decode(&p); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}
	if p.BookID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "missing bookId"})
		return
	}
	if err := s.store.SaveUserProgress(uid, p); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "userId": uid})
}

func (s *Server) handleMobileConfig(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if len(q.Get("url")) > 512 || utf8.RuneCountInString(q.Get("title")) > 80 {
		http.Error(w, "invalid profile", 400)
		return
	}
	targetURL := strings.TrimSpace(q.Get("url"))
	if targetURL == "" {
		targetURL = s.cfg.PublicURL
	}
	if tun := s.tunnel.Load(); targetURL == "" && tun != nil {
		if ts := tun.Status(); ts.Connected && ts.URL != "" {
			targetURL = ts.URL
		}
	}
	if targetURL == "" {
		scheme := "http"
		if isHTTPS(r) {
			scheme = "https"
		}
		targetURL = scheme + "://" + r.Host
	}
	title := strings.TrimSpace(q.Get("title"))
	if title == "" {
		title = s.cfg.AppTitle
	}

	if u, e := url.Parse(targetURL); e != nil || u.User != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") {
		http.Error(w, "invalid url", 400)
		return
	}
	allowed := targetURL == s.cfg.PublicURL || s.sameOriginURL(targetURL, r)
	if tun := s.tunnel.Load(); !allowed && tun != nil {
		ts := tun.Status()
		allowed = ts.Connected && ts.URL == targetURL
	}
	if !allowed || len(targetURL) > 512 || utf8.RuneCountInString(title) > 80 {
		http.Error(w, "invalid profile", 400)
		return
	}
	data := mobileconfig.Generate(title, targetURL)
	w.Header().Set("Content-Type", "application/x-apple-aspen-config; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`inline; filename="%s.mobileconfig"`, sanitizeFilename(title)))
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(data)
}

// --- Book Subroutes ---

func (s *Server) handleBookSubroutes(w http.ResponseWriter, r *http.Request) {
	// Path: /api/books/{id}/{action...}
	rest := strings.TrimPrefix(r.URL.Path, "/api/books/")
	slash := strings.IndexByte(rest, '/')
	if slash <= 0 {
		http.NotFound(w, r)
		return
	}
	bookID := rest[:slash]
	sub := rest[slash+1:]

	book, ok := s.store.GetBook(bookID)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "book not found"})
		return
	}

	switch {
	case sub == "cover":
		s.serveCover(w, r, book)
	case sub == "manga/pages":
		s.serveMangaPages(w, r, book)
	case strings.HasPrefix(sub, "manga/page/"):
		idxStr := strings.TrimPrefix(sub, "manga/page/")
		idx, err := strconv.Atoi(idxStr)
		if err != nil || idx < 0 {
			http.Error(w, "invalid page index", http.StatusBadRequest)
			return
		}
		s.serveMangaPage(w, r, book, idx)
	case sub == "novel/meta":
		s.serveNovelMeta(w, r, book)
	case sub == "novel/open":
		s.serveNovelOpen(w, r, book)
	case strings.HasPrefix(sub, "novel/chapter/"):
		idxStr := strings.TrimPrefix(sub, "novel/chapter/")
		idx, err := strconv.Atoi(idxStr)
		if err != nil || idx < 0 {
			http.Error(w, "invalid chapter index", http.StatusBadRequest)
			return
		}
		s.serveNovelChapter(w, r, book, idx)
	case strings.HasPrefix(sub, "epub-asset/"):
		rawAsset := strings.TrimPrefix(sub, "epub-asset/")
		assetPath, err := url.PathUnescape(rawAsset)
		if err != nil {
			assetPath = rawAsset
		}
		s.serveEPUBAsset(w, r, book, assetPath)
	case strings.HasPrefix(sub, "md-asset/"):
		rawAsset := strings.TrimPrefix(sub, "md-asset/")
		assetPath, err := url.PathUnescape(rawAsset)
		if err != nil {
			assetPath = rawAsset
		}
		s.serveMDAsset(w, r, book, assetPath)
	case sub == "audio/meta":
		s.handleAudioMeta(w, r, book)
	case strings.HasPrefix(sub, "audio/timing/"):
		s.handleAudioTiming(w, r, book, strings.TrimPrefix(sub, "audio/timing/"))
	case strings.HasPrefix(sub, "audio/stream/"):
		s.handleAudioStream(w, r, book, strings.TrimPrefix(sub, "audio/stream/"))
	default:
		http.NotFound(w, r)
	}
}

func makeBookETag(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		h.Write([]byte(p))
		h.Write([]byte{0})
	}
	return `"` + hex.EncodeToString(h.Sum(nil)[:8]) + `"`
}

func (s *Server) serveCover(w http.ResponseWriter, r *http.Request, book library.Book) {
	setAssetHeaders(w, "")
	etag := makeBookETag("cover", book.ID, book.ModifiedTime)
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "private, max-age=604800")
	if checkETagMatch(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}

	data, ct, err := s.loadAndCacheCover(r.Context(), book)
	if errors.Is(err, reader.ErrTooLarge) {
		http.Error(w, err.Error(), http.StatusRequestEntityTooLarge)
		return
	}
	if err != nil || len(data) == 0 {
		http.NotFound(w, r)
		return
	}

	setAssetHeaders(w, ct)
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	_, _ = w.Write(data)
}

func (s *Server) loadAndCacheCover(ctx context.Context, book library.Book) ([]byte, string, error) {
	key := coverKey(book)
	for attempt := 0; ; attempt++ {
		if ctx.Err() != nil {
			return nil, "", ctx.Err()
		}
		if s.coverMissing(key) {
			return nil, "", nil
		}
		if data, ct, ok := s.store.ReadCoverCache(key); ok {
			return data, ct, nil
		}

		// Singleflight cover fetch & thumbnail decode so concurrent mobile shelf loads don't duplicate work
		s.coverMu.Lock()
		if call, ok := s.coverFlight[key]; ok {
			s.coverMu.Unlock()
			select {
			case <-call.done:
				if attempt < 2 && ctx.Err() == nil && coverContextError(call.err) {
					continue
				}
				return call.data, call.ct, call.err
			case <-ctx.Done():
				return nil, "", ctx.Err()
			}
		}
		call := &coverFlightCall{done: make(chan struct{})}
		s.coverFlight[key] = call
		s.coverMu.Unlock()

		data, ct, err := s.fetchCover(ctx, book, key)
		s.coverMu.Lock()
		if ctx.Err() == nil && len(data) == 0 && (err == nil || errors.Is(err, fs.ErrNotExist)) {
			s.missing.Store(key, time.Now().Add(30*time.Minute))
		}
		call.data = data
		call.ct = ct
		call.err = err
		delete(s.coverFlight, key)
		close(call.done)
		s.coverMu.Unlock()

		return data, ct, err
	}

}

func coverContextError(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

func (s *Server) serveMangaPages(w http.ResponseWriter, r *http.Request, book library.Book) {
	switch book.Format {
	case "cbz":
		pages, _, err := reader.ListCBZPages(s.zipCache, book)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"book":  book,
			"pages": pages,
		})
	case "folder":
		pages := make([]reader.MangaPageInfo, len(book.ImageFiles))
		for i, im := range book.ImageFiles {
			pages[i] = reader.MangaPageInfo{Index: i, Name: im.Name, Size: uint64(im.Size)}
		}
		slim := book
		slim.ImageFiles = nil
		writeJSON(w, http.StatusOK, map[string]any{
			"book":  slim,
			"pages": pages,
		})
	default:
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "not a manga book"})
	}
}

func (s *Server) serveMangaPage(w http.ResponseWriter, r *http.Request, book library.Book, idx int) {
	setAssetHeaders(w, "")
	etag := makeBookETag("manga-page", book.ID, book.ModifiedTime, strconv.Itoa(idx))
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "private, max-age=86400")
	if checkETagMatch(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}

	switch book.Format {
	case "cbz":
		arch, err := s.zipCache.OpenArchive(book)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		defer arch.Release()
		_, files := arch.CBZPages()
		if idx >= len(files) {
			http.NotFound(w, r)
			return
		}
		rc, ct, size, err := arch.OpenEntryStream(r.Context(), files[idx])
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		defer rc.Close()
		if size > 32<<20 {
			http.Error(w, reader.ErrTooLarge.Error(), http.StatusRequestEntityTooLarge)
			return
		}
		setAssetHeaders(w, ct)
		if size > 0 {
			w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
		}
		bufPtr := reader.StreamBufPool.Get().(*[]byte)
		_, copyErr := io.CopyBuffer(w, rc, *bufPtr)
		reader.StreamBufPool.Put(bufPtr)
		if copyErr != nil {
			panic(http.ErrAbortHandler)
		}

	case "folder":
		if idx >= len(book.ImageFiles) {
			http.NotFound(w, r)
			return
		}
		im := book.ImageFiles[idx]
		if book.Source == "local" {
			setAssetHeaders(w, reader.ContentTypeForName(im.ID))
			http.ServeFile(w, r, im.ID)
			return
		}
		if s.drive == nil {
			http.Error(w, "drive not configured", http.StatusInternalServerError)
			return
		}
		rc, ct, size, err := s.drive.OpenStream(r.Context(), im.ID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		defer rc.Close()
		if ct == "" || ct == "application/octet-stream" {
			ct = reader.ContentTypeForName(im.Name)
		}
		setAssetHeaders(w, ct)
		if size > 0 {
			w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
		}
		bufPtr := reader.StreamBufPool.Get().(*[]byte)
		_, copyErr := io.CopyBuffer(w, rc, *bufPtr)
		reader.StreamBufPool.Put(bufPtr)
		if copyErr != nil {
			panic(http.ErrAbortHandler)
		}

	default:
		http.Error(w, "not a manga book", http.StatusBadRequest)
	}
}

func (s *Server) readImageRefBytes(ctx context.Context, source string, im library.ImageRef) ([]byte, string, error) {
	ct := reader.ContentTypeForName(im.Name)
	if source == "local" {
		f, err := os.Open(im.ID)
		if err != nil {
			return nil, "", err
		}
		defer f.Close()
		b, err := reader.ReadAllWithLimit(f, 10<<20)
		return b, ct, err
	}
	if s.drive == nil {
		return nil, "", fmt.Errorf("drive not configured")
	}
	rc, rct, _, err := s.drive.OpenStream(ctx, im.ID)
	if err != nil {
		return nil, "", err
	}
	defer rc.Close()
	b, err := reader.ReadAllWithLimit(rc, 10<<20)
	if rct != "" && rct != "application/octet-stream" {
		ct = rct
	}
	return b, ct, err
}

func (s *Server) getEPUBMeta(ctx context.Context, book library.Book) (*reader.EPUBMeta, error) {
	key := book.ID + ":" + book.ModifiedTime
	s.metaMu.Lock()
	if m, ok := s.epubMetas[key]; ok {
		s.metaMu.Unlock()
		return m, nil
	}
	s.metaMu.Unlock()

	// Check persistent disk metadata cache first -> 0 Drive requests after container restart!
	if raw, ok := s.store.ReadMetaCache("epub2_" + key); ok {
		var cached reader.EPUBMeta
		if json.Unmarshal(raw, &cached) == nil && len(cached.Chapters) > 0 {
			s.metaMu.Lock()
			if len(s.epubMetas) > 24 {
				s.epubMetas = make(map[string]*reader.EPUBMeta)
			}
			s.epubMetas[key] = &cached
			s.metaMu.Unlock()
			return &cached, nil
		}
	}

	meta, err := reader.ParseEPUBMetaContext(ctx, s.zipCache, book)
	if err != nil {
		return nil, err
	}

	if raw, mErr := json.Marshal(meta); mErr == nil {
		s.store.WriteMetaCache("epub2_"+key, raw)
	}

	s.metaMu.Lock()
	if len(s.epubMetas) > 24 {
		s.epubMetas = make(map[string]*reader.EPUBMeta)
	}
	s.epubMetas[key] = meta
	s.metaMu.Unlock()
	return meta, nil
}

func (s *Server) getTXTChapters(ctx context.Context, book library.Book) ([]reader.TXTChapter, error) {
	key := book.ID + ":" + book.ModifiedTime
	s.metaMu.Lock()
	if chs, ok := s.txtCache[key]; ok {
		s.metaMu.Unlock()
		return chs, nil
	}
	s.metaMu.Unlock()

	chs, err := reader.LoadTXTChapters(ctx, s.drive, book)
	if err != nil {
		return nil, err
	}

	s.metaMu.Lock()
	if len(s.txtCache) > 3 {
		s.txtCache = make(map[string][]reader.TXTChapter)
	}
	s.txtCache[key] = chs
	s.metaMu.Unlock()
	return chs, nil
}

func (s *Server) getMDSingleChapters(ctx context.Context, book library.Book) ([]reader.MDChapter, error) {
	key := book.ID + ":" + book.ModifiedTime
	s.metaMu.Lock()
	if chs, ok := s.mdCache[key]; ok {
		s.metaMu.Unlock()
		return chs, nil
	}
	s.metaMu.Unlock()

	chs, err := reader.LoadMDSingleChapters(ctx, s.drive, book)
	if err != nil {
		return nil, err
	}

	s.metaMu.Lock()
	if len(s.mdCache) > 3 {
		s.mdCache = make(map[string][]reader.MDChapter)
	}
	s.mdCache[key] = chs
	s.metaMu.Unlock()
	return chs, nil
}

func (s *Server) getEPUBChapterHTML(ctx context.Context, book library.Book, href string) (string, error) {
	const maxCachedChapters = 12
	key := book.ID + ":" + book.ModifiedTime + "|" + href
	s.metaMu.Lock()
	if htmlStr, ok := s.epubChCache[key]; ok {
		// Promote to MRU
		n := len(s.epubChOrder)
		if n > 0 && s.epubChOrder[n-1] != key {
			for i, k := range s.epubChOrder {
				if k == key {
					copy(s.epubChOrder[i:], s.epubChOrder[i+1:])
					s.epubChOrder[n-1] = key
					break
				}
			}
		}
		s.metaMu.Unlock()
		return htmlStr, nil
	}
	s.metaMu.Unlock()

	htmlStr, err := reader.RenderEPUBChapterContext(ctx, s.zipCache, book, href)
	if err != nil {
		return "", err
	}

	// Only cache reasonably-sized chapters (< 512 KB) to keep peak RAM negligible
	if len(htmlStr) <= 512*1024 {
		s.metaMu.Lock()
		if _, exists := s.epubChCache[key]; !exists {
			if len(s.epubChOrder) >= maxCachedChapters {
				evict := s.epubChOrder[0]
				copy(s.epubChOrder, s.epubChOrder[1:])
				s.epubChOrder = s.epubChOrder[:len(s.epubChOrder)-1]
				delete(s.epubChCache, evict)
			}
			s.epubChOrder = append(s.epubChOrder, key)
		}
		s.epubChCache[key] = htmlStr
		s.metaMu.Unlock()
	}
	return htmlStr, nil
}

func (s *Server) serveNovelMeta(w http.ResponseWriter, r *http.Request, book library.Book) {
	etag := makeBookETag("novel-meta-v2", book.ID, book.ModifiedTime)
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "private, max-age=300")
	if checkETagMatch(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	switch book.Format {
	case "epub":
		meta, err := s.getEPUBMeta(r.Context(), book)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"book":        book,
			"title":       meta.Title,
			"author":      meta.Author,
			"description": meta.Description,
			"chapters":    meta.Chapters,
		})
	case "txt":
		chs, err := s.getTXTChapters(r.Context(), book)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"book":        book,
			"title":       book.Title,
			"author":      "",
			"description": "",
			"chapters":    chs,
		})
	case "md":
		chs, err := s.getMDSingleChapters(r.Context(), book)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"book":        book,
			"title":       book.Title,
			"author":      "",
			"description": "",
			"chapters":    chs,
		})
	case "md-folder":
		chs := make([]reader.MDChapter, len(book.ChapterFiles))
		for i, cf := range book.ChapterFiles {
			t := cf.Name
			if dot := strings.LastIndexByte(t, '.'); dot > 0 {
				t = t[:dot]
			}
			chs[i] = reader.MDChapter{Index: i, Title: t}
		}
		slim := book
		slim.ChapterFiles = nil
		slim.AssetFiles = nil
		writeJSON(w, http.StatusOK, map[string]any{
			"book":        slim,
			"title":       book.Title,
			"author":      "",
			"description": "",
			"chapters":    chs,
		})
	default:
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "not a novel book"})
	}
}

func (s *Server) prewarmNextEPUBChapter(book library.Book, meta *reader.EPUBMeta, nextIdx int) {
	if meta == nil || nextIdx < 0 || nextIdx >= len(meta.Chapters) || s.bgCtx.Err() != nil {
		return
	}
	ctx, cancel := context.WithTimeout(s.bgCtx, 30*time.Second)
	defer cancel()
	_, _ = s.getEPUBChapterHTML(ctx, book, meta.Chapters[nextIdx].Href)
}

// serveNovelOpen combines novel/meta + initial chapter HTML into ONE single round-trip!
func (s *Server) serveNovelOpen(w http.ResponseWriter, r *http.Request, book library.Book) {
	chParam := strings.TrimSpace(r.URL.Query().Get("chapter"))
	if chParam == "" || chParam == "auto" {
		w.Header().Set("Vary", "Cookie")
		w.Header().Set("Cache-Control", "private, no-cache")
	}

	wantIdx := -1
	if chParam == "first" {
		wantIdx = 0
	} else if chParam == "last" {
		wantIdx = -2
	} else if n, err := strconv.Atoi(chParam); err == nil && n >= 0 {
		wantIdx = n
	} else {
		// Auto-resolve from per-user saved progress on server
		uid := s.ensureUserID(w, r)
		if prog, ok := s.store.GetUserProgress(uid)[book.ID]; ok && prog.Chapter >= 0 {
			wantIdx = prog.Chapter
		} else {
			wantIdx = 0
		}
	}

	clampIdx := func(total int) int {
		if total <= 0 {
			return 0
		}
		if wantIdx == -2 {
			return total - 1
		}
		if wantIdx < 0 {
			return 0
		}
		if wantIdx >= total {
			return total - 1
		}
		return wantIdx
	}

	switch book.Format {
	case "epub":
		meta, err := s.getEPUBMeta(r.Context(), book)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		idx := clampIdx(len(meta.Chapters))
		etag := makeBookETag("novel-open-v2", book.ID, book.ModifiedTime, strconv.Itoa(idx))
		w.Header().Set("ETag", etag)
		if chParam == "" || chParam == "auto" {
			w.Header().Set("Cache-Control", "private, no-cache")
		} else {
			w.Header().Set("Cache-Control", "private, max-age=300")
		}
		if checkETagMatch(r.Header.Get("If-None-Match"), etag) {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		var chPayload map[string]any
		if len(meta.Chapters) > 0 {
			ch := meta.Chapters[idx]
			htmlContent, err := s.getEPUBChapterHTML(r.Context(), book, ch.Href)
			if err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
				return
			}
			chPayload = map[string]any{
				"index": idx,
				"title": ch.Title,
				"total": len(meta.Chapters),
				"html":  htmlContent,
			}
			s.queueChapter(book, meta, idx+1)
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"book":        book,
			"title":       meta.Title,
			"author":      meta.Author,
			"description": meta.Description,
			"chapters":    meta.Chapters,
			"chapter":     chPayload,
		})

	case "txt":
		chs, err := s.getTXTChapters(r.Context(), book)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		idx := clampIdx(len(chs))
		var chPayload map[string]any
		if len(chs) > 0 {
			chPayload = map[string]any{
				"index": idx,
				"title": chs[idx].Title,
				"total": len(chs),
				"html":  chs[idx].HTML,
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"book":        book,
			"title":       book.Title,
			"author":      "",
			"description": "",
			"chapters":    chs,
			"chapter":     chPayload,
		})

	case "md":
		chs, err := s.getMDSingleChapters(r.Context(), book)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		idx := clampIdx(len(chs))
		var chPayload map[string]any
		if len(chs) > 0 {
			chPayload = map[string]any{
				"index": idx,
				"title": chs[idx].Title,
				"total": len(chs),
				"html":  chs[idx].HTML,
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"book":        book,
			"title":       book.Title,
			"author":      "",
			"description": "",
			"chapters":    chs,
			"chapter":     chPayload,
		})

	case "md-folder":
		chs := make([]reader.MDChapter, len(book.ChapterFiles))
		for i, cf := range book.ChapterFiles {
			t := cf.Name
			if dot := strings.LastIndexByte(t, '.'); dot > 0 {
				t = t[:dot]
			}
			chs[i] = reader.MDChapter{Index: i, Title: t}
		}
		idx := clampIdx(len(chs))
		var chPayload map[string]any
		if len(chs) > 0 {
			title, bodyHTML, err := reader.RenderMDFolderChapter(r.Context(), s.drive, book, idx)
			if err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
				return
			}
			chPayload = map[string]any{
				"index": idx,
				"title": title,
				"total": len(chs),
				"html":  bodyHTML,
			}
		}
		slim := book
		slim.ChapterFiles = nil
		slim.AssetFiles = nil
		writeJSON(w, http.StatusOK, map[string]any{
			"book":        slim,
			"title":       book.Title,
			"author":      "",
			"description": "",
			"chapters":    chs,
			"chapter":     chPayload,
		})

	default:
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "not a novel book"})
	}
}

func (s *Server) serveNovelChapter(w http.ResponseWriter, r *http.Request, book library.Book, idx int) {
	etag := makeBookETag("novel-ch", book.ID, book.ModifiedTime, strconv.Itoa(idx))
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "private, max-age=3600")
	if checkETagMatch(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}

	switch book.Format {
	case "epub":
		meta, err := s.getEPUBMeta(r.Context(), book)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		if idx >= len(meta.Chapters) {
			http.NotFound(w, r)
			return
		}
		ch := meta.Chapters[idx]
		htmlContent, err := s.getEPUBChapterHTML(r.Context(), book, ch.Href)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		s.queueChapter(book, meta, idx+1)
		writeJSON(w, http.StatusOK, map[string]any{
			"index": idx,
			"title": ch.Title,
			"total": len(meta.Chapters),
			"html":  htmlContent,
		})
	case "txt":
		chs, err := s.getTXTChapters(r.Context(), book)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		if idx >= len(chs) {
			http.NotFound(w, r)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"index": idx,
			"title": chs[idx].Title,
			"total": len(chs),
			"html":  chs[idx].HTML,
		})
	case "md":
		chs, err := s.getMDSingleChapters(r.Context(), book)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		if idx >= len(chs) {
			http.NotFound(w, r)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"index": idx,
			"title": chs[idx].Title,
			"total": len(chs),
			"html":  chs[idx].HTML,
		})
	case "md-folder":
		title, bodyHTML, err := reader.RenderMDFolderChapter(r.Context(), s.drive, book, idx)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"index": idx,
			"title": title,
			"total": len(book.ChapterFiles),
			"html":  bodyHTML,
		})
	default:
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "not a novel book"})
	}
}

func (s *Server) serveMDAsset(w http.ResponseWriter, r *http.Request, book library.Book, assetPath string) {
	if book.Format != "md-folder" || len(book.AssetFiles) == 0 {
		http.NotFound(w, r)
		return
	}
	clean := strings.TrimPrefix(strings.ReplaceAll(assetPath, "\\", "/"), "/")
	refID, ok := book.AssetFiles[clean]
	if !ok {
		http.NotFound(w, r)
		return
	}
	setAssetHeaders(w, "")
	etag := makeBookETag("md-asset", book.ID, book.ModifiedTime, clean)
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "private, max-age=86400")
	if checkETagMatch(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	if book.Source == "local" {
		setAssetHeaders(w, reader.ContentTypeForName(refID))
		http.ServeFile(w, r, refID)
		return
	}
	if s.drive == nil {
		http.Error(w, "drive not configured", http.StatusInternalServerError)
		return
	}
	rc, ct, size, err := s.drive.OpenStream(r.Context(), refID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer rc.Close()
	if ct == "" || ct == "application/octet-stream" {
		ct = reader.ContentTypeForName(clean)
	}
	setAssetHeaders(w, ct)
	if size > 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	}
	bufPtr := reader.StreamBufPool.Get().(*[]byte)
	_, copyErr := io.CopyBuffer(w, rc, *bufPtr)
	reader.StreamBufPool.Put(bufPtr)
	if copyErr != nil {
		panic(http.ErrAbortHandler)
	}
}

func (s *Server) serveEPUBAsset(w http.ResponseWriter, r *http.Request, book library.Book, assetPath string) {
	if book.Format != "epub" {
		http.NotFound(w, r)
		return
	}
	setAssetHeaders(w, "")
	etag := makeBookETag("epub-asset", book.ID, book.ModifiedTime, assetPath)
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "private, max-age=86400")
	if checkETagMatch(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	rc, ct, size, err := reader.OpenEPUBAssetStreamContext(r.Context(), s.zipCache, book, assetPath)
	if errors.Is(err, reader.ErrTooLarge) {
		http.Error(w, err.Error(), http.StatusRequestEntityTooLarge)
		return
	}
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer rc.Close()
	setAssetHeaders(w, ct)
	if size > 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	}
	bufPtr := reader.StreamBufPool.Get().(*[]byte)
	_, copyErr := io.CopyBuffer(w, rc, *bufPtr)
	reader.StreamBufPool.Put(bufPtr)
	if copyErr != nil {
		panic(http.ErrAbortHandler)
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	if w.Header().Get("Cache-Control") == "" {
		w.Header().Set("Cache-Control", "no-store")
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func round2(v float64) float64 {
	return float64(int(v*100+0.5)) / 100
}

func sanitizeFilename(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "CloudReader"
	}
	return b.String()
}

func coverKey(b library.Book) string {
	return strings.Trim(makeBookETag("cover", b.ID, b.ModifiedTime), "\"")
}

func (s *Server) Close() {
	if s.bgCancel != nil {
		s.bgCancel()
	}
	s.zipCache.CloseAll()
}

var chapterSlots = make(chan struct{}, 2)

func (s *Server) queueChapter(b library.Book, m *reader.EPUBMeta, i int) {
	select {
	case chapterSlots <- struct{}{}:
		go func() {
			defer func() {
				<-chapterSlots
			}()
			s.prewarmNextEPUBChapter(b, m, i)
		}()
	default:
	}
}

func (s *Server) coverMissing(key string) bool {
	until, ok := s.missing.Load(key)
	return ok && time.Now().Before(until.(time.Time))
}

var expensiveSlots = make(chan struct{}, 4)

func limitExpensive(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		select {
		case expensiveSlots <- struct{}{}:
			defer func() { <-expensiveSlots }()
			next(w, r)
		case <-r.Context().Done():
			http.Error(w, "request canceled", http.StatusServiceUnavailable)
		case <-time.After(5 * time.Second):
			http.Error(w, "server busy", http.StatusServiceUnavailable)
		}
	}
}

func (s *Server) fetchCover(ctx context.Context, book library.Book, key string) ([]byte, string, error) {
	// Reserve a decode slot before loading image bytes.
	select {
	case coverThumbSem <- struct{}{}:
		defer func() { <-coverThumbSem }()
	case <-ctx.Done():
		return nil, "", ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	var (
		data []byte
		ct   string
		err  error
	)

	fetchCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	switch book.Format {
	case "cbz":
		arch, e := s.zipCache.OpenArchive(book)
		if e != nil {
			err = e
			break
		}
		defer arch.Release()
		_, files := arch.CBZPages()
		if e == nil && len(files) > 0 {
			data, ct, err = arch.ReadEntryBytes(fetchCtx, files[0], 10<<20)
		} else {
			err = e
		}
	case "folder":
		if len(book.ImageFiles) > 0 {
			data, ct, err = s.readImageRefBytes(fetchCtx, book.Source, book.ImageFiles[0])
		}
	case "epub":
		meta, e := s.getEPUBMeta(fetchCtx, book)
		if e == nil && meta.CoverPath != "" {
			data, ct, err = reader.ReadEPUBAssetContext(fetchCtx, s.zipCache, book, meta.CoverPath)
		} else {
			err = e
		}
	case "audio-folder":
		if coverRef := book.AssetFiles["cover"]; coverRef != "" {
			data, ct, err = s.readImageRefBytes(fetchCtx, book.Source, library.ImageRef{ID: coverRef, Name: "cover.jpg"})
		}
	case "md-folder":
		var names []string
		for name := range book.AssetFiles {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			refID := book.AssetFiles[name]
			low := strings.ToLower(name)
			if strings.Contains(low, "cover") || strings.HasPrefix(low, "images/img_001") {
				data, ct, err = s.readImageRefBytes(fetchCtx, book.Source, library.ImageRef{ID: refID, Name: name})
				break
			}
		}
	}
	cancel()
	if ctx.Err() != nil {
		return nil, "", ctx.Err()
	}

	if err == nil && len(data) > 0 {
		data, ct = makeCoverThumbnail(data, ct)
		s.store.WriteCoverCache(key, data, ct)
	}

	return data, ct, err
}

func (s *Server) handleDescriptions(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	var input struct {
		Key         string
		Description *string
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, 200, s.store.GetDescriptions())
		return
	case http.MethodPut:
		raw, err := io.ReadAll(io.LimitReader(r.Body, 32768))
		if err != nil || len(raw) >= 32768 || json.Unmarshal(raw, &input) != nil || input.Description == nil {
			writeJSON(w, 400, map[string]string{"error": "invalid description"})
			return
		}
	case http.MethodDelete:
		input.Key = r.URL.Query().Get("key")
		input.Description = new(string)
	default:
		writeJSON(w, 405, map[string]string{"error": "method not allowed"})
		return
	}
	if err := s.store.SetDescription(input.Key, *input.Description); err != nil {
		if errors.Is(err, library.ErrInvalidDescription) {
			writeJSON(w, 400, map[string]string{"error": err.Error()})
		} else {
			writeJSON(w, 500, map[string]string{"error": "save failed"})
		}
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}
