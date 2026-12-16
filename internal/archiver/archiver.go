package archiver

import (
	"archive/zip"
	"bytes"
	"cloud-reader/internal/guard"
	"context"
	"encoding/base64"
	"encoding/json"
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
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"cloud-reader/internal/config"
	"cloud-reader/internal/reader"
	"cloud-reader/internal/sources"
)

type ChapterInput struct {
	Index int    `json:"index,omitempty"` // 1-based original chapter number
	Name  string `json:"name"`
	URL   string `json:"url"`
}

type StartRequest struct {
	SourceID        int64          `json:"sourceId"`
	ItemType        int            `json:"itemType"` // 0=manga, 2=novel
	Format          string         `json:"format"`   // "cbz" | "epub" (default) | "md-single" | "md-chapters"
	BookName        string         `json:"bookName"`
	BookLink        string         `json:"bookLink"`
	CoverURL        string         `json:"coverUrl"`
	Author          string         `json:"author"`
	Chapters        []ChapterInput `json:"chapters"`
	Limit           int            `json:"limit"`                   // 0 = all (capped)
	StartFrom       int            `json:"startFrom"`               // 1-based inclusive start chapter (0 = 1)
	EndAt           int            `json:"endAt"`                   // 1-based inclusive end chapter (0 = end)
	IncrementalOnly bool           `json:"incrementalOnly"`         // skip chapters already in archive_history.json
	VolumeLabel     string         `json:"volumeLabel,omitempty"`   // explicit volume label (e.g. "第01卷")
	SplitByVolume   *bool          `json:"splitByVolume,omitempty"` // default true: split multi-volume novel requests per volume
}

type BookArchiveRecord struct {
	BookKey        string          `json:"bookKey"`
	BookName       string          `json:"bookName,omitempty"`
	ArchivedURLs   map[string]bool `json:"archivedUrls"`
	Count          int             `json:"count"`
	LastArchivedAt time.Time       `json:"lastArchivedAt,omitempty"`
}

type Job struct {
	ID          string    `json:"id"`
	SourceID    int64     `json:"sourceId"`
	ItemType    int       `json:"itemType"`
	BookName    string    `json:"bookName"`
	Status      string    `json:"status"` // queued | running | uploading | done | error
	Done        int       `json:"done"`
	Total       int       `json:"total"`
	Message     string    `json:"message"`
	PartialNote string    `json:"partialNote,omitempty"`
	Destination string    `json:"destination"` // "gdrive" | "local"
	Error       string    `json:"error,omitempty"`
	StartedAt   time.Time `json:"startedAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

type Manager struct {
	root       context.Context
	cancel     context.CancelFunc
	done       chan struct{}
	historyMu  sync.Mutex
	cfg        *config.Config
	srcMgr     *sources.Manager
	onComplete func(ctx context.Context)
	httpClient *http.Client

	mu          sync.RWMutex
	jobs        []*Job
	jobMap      map[string]*Job
	queue       chan jobTask
	seq         atomic.Int64
	archive     string
	historyPath string
	history     map[string]BookArchiveRecord
}

type jobTask struct {
	job *Job
	req StartRequest
}

func NewManager(cfg *config.Config, srcMgr *sources.Manager, onComplete func(ctx context.Context)) *Manager {
	archDir := filepath.Join(cfg.DataDir, "archived")
	_ = os.MkdirAll(archDir, 0o755)
	m := &Manager{
		cfg:        cfg,
		srcMgr:     srcMgr,
		onComplete: onComplete,
		httpClient: &http.Client{
			Timeout: 90 * time.Second,
			Transport: &http.Transport{
				MaxIdleConns:        16,
				MaxIdleConnsPerHost: 8,
				IdleConnTimeout:     60 * time.Second,
				ForceAttemptHTTP2:   true,
			},
		},
		jobMap:      make(map[string]*Job),
		queue:       make(chan jobTask, 16),
		archive:     archDir,
		historyPath: filepath.Join(cfg.DataDir, "archive_history.json"),
		history:     make(map[string]BookArchiveRecord),
	}
	m.ReloadHistory()
	m.root, m.cancel = context.WithCancel(context.Background())
	m.done = make(chan struct{})
	go m.worker()
	return m
}

func MakeBookKey(sourceID int64, bookLink, bookName string) string {
	if strings.TrimSpace(bookLink) != "" {
		return fmt.Sprintf("%d:%s", sourceID, strings.TrimSpace(bookLink))
	}
	return fmt.Sprintf("%d:%s", sourceID, strings.TrimSpace(bookName))
}

func (m *Manager) ReloadHistory() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.history = make(map[string]BookArchiveRecord)
	b, err := os.ReadFile(m.historyPath)
	if err != nil {
		return
	}
	var parsed map[string]BookArchiveRecord
	if json.Unmarshal(b, &parsed) == nil && parsed != nil {
		for k, rec := range parsed {
			if rec.ArchivedURLs == nil {
				rec.ArchivedURLs = make(map[string]bool)
			}
			rec.Count = len(rec.ArchivedURLs)
			m.history[k] = rec
		}
	}
}

func (m *Manager) GetHistory(bookKey string) BookArchiveRecord {
	m.mu.RLock()
	defer m.mu.RUnlock()
	rec, ok := m.history[bookKey]
	if !ok {
		return BookArchiveRecord{BookKey: bookKey, ArchivedURLs: map[string]bool{}}
	}
	cp := make(map[string]bool, len(rec.ArchivedURLs))
	for k, v := range rec.ArchivedURLs {
		cp[k] = v
	}
	return BookArchiveRecord{
		BookKey:        rec.BookKey,
		BookName:       rec.BookName,
		ArchivedURLs:   cp,
		Count:          len(cp),
		LastArchivedAt: rec.LastArchivedAt,
	}
}

func (m *Manager) recordChaptersArchived(bookKey, bookName string, chapters []string) {
	m.historyMu.Lock()
	defer m.historyMu.Unlock()
	if bookKey == "" || len(chapters) == 0 {
		return
	}
	m.mu.Lock()
	rec, ok := m.history[bookKey]
	if !ok {
		rec = BookArchiveRecord{
			BookKey:      bookKey,
			BookName:     bookName,
			ArchivedURLs: make(map[string]bool),
		}
	}
	if rec.ArchivedURLs == nil {
		rec.ArchivedURLs = make(map[string]bool)
	}
	rec.BookName = bookName
	for _, u := range chapters {
		if u != "" {
			rec.ArchivedURLs[u] = true
		}
	}
	rec.Count = len(rec.ArchivedURLs)
	rec.LastArchivedAt = time.Now().UTC()
	m.history[bookKey] = rec

	snapshot := make(map[string]BookArchiveRecord, len(m.history))
	for k, v := range m.history {
		urls := make(map[string]bool, len(v.ArchivedURLs))
		for u, flag := range v.ArchivedURLs {
			urls[u] = flag
		}
		v.ArchivedURLs = urls
		snapshot[k] = v
	}
	m.mu.Unlock()

	if b, err := json.Marshal(snapshot); err == nil {
		if e := guard.Write(m.historyPath, bytes.NewReader(b)); e != nil {
			log.Printf("archive history: %v", e)
		}
	}
}

// IsBusy returns true while any archive job is queued, running, or uploading.
// Used by UpdateChecker to avoid competing for RAM/CPU on 256MB containers.
func (m *Manager) IsBusy() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, j := range m.jobs {
		if j.Status == "queued" || j.Status == "running" || j.Status == "uploading" {
			return true
		}
	}
	return len(m.queue) > 0
}

func (m *Manager) ArchiveDir() string {
	return m.archive
}

func (m *Manager) UploadConfigured() bool {
	return m.cfg.GDriveUploadURL != "" && m.cfg.GDriveFolderID != ""
}

func (m *Manager) ListJobs() []Job {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]Job, 0, len(m.jobs))
	for i := len(m.jobs) - 1; i >= 0; i-- {
		out = append(out, *m.jobs[i])
	}
	return out
}

func (m *Manager) Start(req StartRequest) (*Job, error) {
	if req.SourceID == 0 || req.BookName == "" || len(req.Chapters) == 0 {
		return nil, fmt.Errorf("缺少必要參數（sourceId / bookName / chapters）")
	}
	if _, ok := m.srcMgr.GetSource(req.SourceID); !ok {
		return nil, fmt.Errorf("找不到來源 %d", req.SourceID)
	}

	// Preserve 1-based original chapter numbers before range/incremental filtering
	indexed := make([]ChapterInput, len(req.Chapters))
	for i, ch := range req.Chapters {
		if ch.Index <= 0 {
			ch.Index = i + 1
		}
		indexed[i] = ch
	}

	// Apply 1-based custom range [StartFrom, EndAt] if specified
	startIdx := 0
	if req.StartFrom > 1 {
		startIdx = req.StartFrom - 1
	}
	endIdx := len(indexed)
	if req.EndAt > 0 && req.EndAt < endIdx {
		endIdx = req.EndAt
	}
	if startIdx >= len(indexed) || startIdx >= endIdx {
		return nil, fmt.Errorf("章節範圍無效（共 %d 章，請求第 %d ~ %d 章）", len(indexed), req.StartFrom, req.EndAt)
	}
	chs := indexed[startIdx:endIdx]

	// Incremental filter: skip chapters whose URL was already archived
	if req.IncrementalOnly {
		bookKey := MakeBookKey(req.SourceID, req.BookLink, req.BookName)
		hist := m.GetHistory(bookKey)
		var fresh []ChapterInput
		for _, ch := range chs {
			if !hist.ArchivedURLs[ch.URL] {
				fresh = append(fresh, ch)
			}
		}
		if len(fresh) == 0 {
			return nil, fmt.Errorf("所選範圍內所有章節都已經歸檔過了（沒有新的未歸檔章節）")
		}
		chs = fresh
	}

	// Cap batch sizes to protect 256MB container
	maxCh := 80
	if req.ItemType == 0 {
		maxCh = 20 // manga chapters contain many images
	}
	if req.Limit > 0 && req.Limit < maxCh {
		maxCh = req.Limit
	}
	if len(chs) > maxCh {
		chs = chs[:maxCh]
	}
	req.Chapters = chs

	dest := "local"
	if m.UploadConfigured() {
		dest = "gdrive"
	}

	now := time.Now().UTC()
	id := fmt.Sprintf("job-%d-%d", now.Unix(), m.seq.Add(1))
	j := &Job{
		ID:          id,
		SourceID:    req.SourceID,
		ItemType:    req.ItemType,
		BookName:    req.BookName,
		Status:      "queued",
		Total:       len(chs),
		Message:     "排隊等待抓取...",
		Destination: dest,
		StartedAt:   now,
		UpdatedAt:   now,
	}

	m.mu.Lock()
	m.jobs = append(m.jobs, j)
	if len(m.jobs) > 25 {
		old := m.jobs[0]
		m.jobs = m.jobs[1:]
		delete(m.jobMap, old.ID)
	}
	m.jobMap[id] = j
	m.mu.Unlock()

	select {
	case m.queue <- jobTask{job: j, req: req}:
	default:
		m.updateJob(j, func(x *Job) {
			x.Status = "error"
			x.Error = "歸檔佇列已滿，請稍後再試"
		})
		return j, fmt.Errorf("queue full")
	}

	return j, nil
}

func (m *Manager) updateJob(j *Job, fn func(*Job)) {
	m.mu.Lock()
	fn(j)
	j.UpdatedAt = time.Now().UTC()
	m.mu.Unlock()
}

func (m *Manager) worker() {
	defer close(m.done)
	for {
		var task jobTask
		select {
		case <-m.root.Done():
			return
		case task = <-m.queue:
		}
		if m.root.Err() != nil {
			return
		}
		ctx, cancel := context.WithTimeout(m.root, 45*time.Minute)
		var err error
		if task.req.ItemType == 0 {
			err = m.archiveManga(ctx, task.job, task.req)
		} else if task.req.Format == "md-single" || task.req.Format == "md-chapters" {
			err = m.archiveNovelMarkdown(ctx, task.job, task.req)
		} else {
			err = m.archiveNovelEPUB(ctx, task.job, task.req)
		}
		cancel()

		if err != nil {
			log.Printf("[Archiver] 任務 %s (%s) 失敗: %v", task.job.ID, task.req.BookName, err)
			m.updateJob(task.job, func(x *Job) {
				x.Status = "error"
				x.Error = err.Error()
				x.Message = "歸檔失敗"
			})
			continue
		}

		// Trigger library rescan so the newly archived book immediately shows up!
		if m.onComplete != nil {
			m.updateJob(task.job, func(x *Job) {
				x.Message = "更新書庫索引中..."
			})
			scanCtx, scCancel := context.WithTimeout(m.root, 90*time.Second)
			m.onComplete(scanCtx)
			scCancel()
		}

		m.updateJob(task.job, func(x *Job) {
			x.Status = "done"
			if x.PartialNote != "" {
				x.Message = x.PartialNote
			} else {
				x.Done = x.Total
				if x.Destination == "gdrive" {
					x.Message = "✅ 已打包並上傳至 Google Drive，可直接從雲端高速閱讀！"
				} else {
					x.Message = "✅ 已打包至伺服器歸檔書庫，可直接從雲端書庫高速閱讀！"
				}
			}
		})
	}
}

// --- Illustrated EPUB Archiver (Streams directly to disk -> ultra-low RAM!) ---

var originalImage = regexp.MustCompile(`(?i)\bdata-original\s*=\s*["']([^"']+)["']`)
var lazyImage = regexp.MustCompile(`(?i)\bdata-src\s*=\s*["']([^"']+)["']`)
var epubImgRe = regexp.MustCompile(`(?i)<img\b[^>]*?\b(?:src|data-src|data-original)\s*=\s*["']([^"']+)["'][^>]*>`)

func (m *Manager) archiveNovelEPUB(ctx context.Context, j *Job, req StartRequest) error {
	shouldSplit := req.SplitByVolume == nil || *req.SplitByVolume
	if req.VolumeLabel == "" && shouldSplit {
		if groups, hasVols := GroupChaptersByVolume(req.Chapters); hasVols {
			if len(groups) > 1 {
				totalAll := len(req.Chapters)
				doneOffset := 0
				archivedVols := 0
				for gi, grp := range groups {
					subReq := req
					subReq.Chapters = grp.Chapters
					subReq.VolumeLabel = grp.Label
					stoppedEarly, volDone, err := m.archiveSingleNovelEPUB(ctx, j, subReq, doneOffset, totalAll, gi+1, len(groups))
					doneOffset += volDone
					if err != nil {
						if archivedVols > 0 {
							m.updateJob(j, func(x *Job) {
								x.Done = doneOffset
								x.PartialNote = fmt.Sprintf("⚠️ 已完成前 %d 卷，第 %s 抓取中斷（%v）；稍後點「⚡ 只補抓未歸檔」即可接續。", archivedVols, grp.Label, err)
							})
							return nil
						}
						return err
					}
					archivedVols++
					if stoppedEarly {
						return nil
					}
				}
				return nil
			}
			if len(groups) == 1 && groups[0].Label != "" {
				req.VolumeLabel = groups[0].Label
			}
		}
	}
	_, _, err := m.archiveSingleNovelEPUB(ctx, j, req, 0, len(req.Chapters), 1, 1)
	return err
}

func (m *Manager) archiveSingleNovelEPUB(ctx context.Context, j *Job, req StartRequest, doneOffset, totalAll, volNo, volTotal int) (bool, int, error) {
	var archived []string
	src, _ := m.srcMgr.GetSource(req.SourceID)
	volPrefix := ""
	if req.VolumeLabel != "" {
		if volTotal > 1 {
			volPrefix = fmt.Sprintf("[%s %d/%d] ", req.VolumeLabel, volNo, volTotal)
		} else {
			volPrefix = fmt.Sprintf("[%s] ", req.VolumeLabel)
		}
	}
	m.updateJob(j, func(x *Job) {
		x.Status = "running"
		x.Message = volPrefix + "開始抓取輕小說章節與插圖..."
	})

	safeBook := safeFileName(req.BookName)
	tmpPath := filepath.Join(os.TempDir(), fmt.Sprintf("cr_epub_%s_%d.epub", j.ID, volNo))
	f, err := os.Create(tmpPath)
	if err != nil {
		return false, 0, err
	}
	defer os.Remove(tmpPath)

	defer f.Close()
	zw := zip.NewWriter(f)

	// 1. EPUB mimetype MUST be first entry and uncompressed (Store)
	mimeHdr := &zip.FileHeader{Name: "mimetype", Method: zip.Store}
	mw, err := zw.CreateHeader(mimeHdr)
	if err != nil {
		zw.Close()
		f.Close()
		return false, 0, err
	}
	if _, e := mw.Write([]byte("application/epub+zip")); e != nil {
		return false, 0, e
	}

	// 2. META-INF/container.xml
	if e := writeZipString(zw, "META-INF/container.xml", `<?xml version="1.0" encoding="UTF-8"?>
<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">
  <rootfiles>
    <rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/>
  </rootfiles>
</container>`); e != nil {
		return false, 0, e
	}

	type manifestItem struct {
		ID   string
		Href string
		Mime string
		Prop string
	}
	var manifest []manifestItem
	type spineCh struct {
		ID    string
		Href  string
		Title string
	}
	var spine []spineCh
	imgMap := make(map[string]string) // remoteURL -> local OEBPS relative href "Images/img_001.jpg"
	imgSeq := 0

	// 3. Optional cover image
	if req.CoverURL != "" {
		if data, ct, err := m.fetchRemoteBytes(ctx, req.CoverURL, req.SourceID, src.BaseURL+"/"); err == nil && len(data) > 0 {
			ext := extFromMime(ct)
			href := "Images/cover" + ext

			if e := writeZipBytes(zw, "OEBPS/"+href, data); e != nil {
				return false, 0, e
			}
			manifest = append(manifest, manifestItem{ID: "cover-img", Href: href, Mime: ct, Prop: "cover-image"})
		}
	}

	// 4. Fetch chapters sequentially with polite pacing & automatic rate-limit backoff + circuit breaker
	successCount := 0
	consecutiveRateLimits := 0
	stoppedEarly := false
	actualFirstIdx, actualLastIdx := 0, 0
	baseDelay := 1200 * time.Millisecond
	if req.SourceID == 1827634460 {
		// Linovelib has multi-page chapters & strict rate limits
		baseDelay = 2600 * time.Millisecond
	}

	for i, ch := range req.Chapters {
		var raw json.RawMessage
		var err error
		lastWasRateLimit := false
		backoffs := []time.Duration{12 * time.Second, 25 * time.Second, 45 * time.Second}

		for attempt := 0; attempt <= len(backoffs); attempt++ {
			m.updateJob(j, func(x *Job) {
				x.Done = doneOffset + i
				if attempt == 0 {
					x.Message = fmt.Sprintf("%s抓取章節 (%d/%d)：%s", volPrefix, doneOffset+i+1, totalAll, truncateRunes(ch.Name, 20))
				} else {
					x.Message = fmt.Sprintf("%s重試章節 (%d/%d 第%d次)：%s", volPrefix, doneOffset+i+1, totalAll, attempt, truncateRunes(ch.Name, 18))
				}
			})

			chCtx, chCancel := context.WithTimeout(ctx, 40*time.Second)
			raw, err = m.srcMgr.Call(chCtx, req.SourceID, "chapterHtml", map[string]any{
				"url":  ch.URL,
				"name": ch.Name,
			})
			chCancel()
			if err == nil {
				break
			}
			errStr := err.Error()
			isRateLimit := strings.Contains(errStr, "RATE") || strings.Contains(errStr, "429") ||
				strings.Contains(errStr, "過於頻繁") || strings.Contains(errStr, "timeout") || strings.Contains(errStr, "deadline")
			lastWasRateLimit = isRateLimit
			if !isRateLimit || attempt >= len(backoffs) {
				break
			}
			wait := backoffs[attempt]
			log.Printf("[Archiver] 章節 %s 遭遇限流，暫停 %v 後重試 (%d/%d)...", ch.Name, wait, attempt+1, len(backoffs))
			m.updateJob(j, func(x *Job) {
				x.Message = fmt.Sprintf("%s站方限流，暫停 %d 秒後自動重試 (%d/%d)...", volPrefix, int(wait.Seconds()), doneOffset+i+1, totalAll)
			})
			select {
			case <-ctx.Done():
				zw.Close()
				f.Close()
				return false, successCount, ctx.Err()
			case <-time.After(wait):
			}
		}

		if err != nil {
			log.Printf("[Archiver] 跳過章節 %s: %v", ch.Name, err)
			if lastWasRateLimit {
				consecutiveRateLimits++
				if consecutiveRateLimits >= 2 {
					stoppedEarly = true
					log.Printf("[Archiver] 連續 %d 章遭遇限流，啟動自動止損打包（已安全抓到 %d 章）！", consecutiveRateLimits, successCount)
					break
				}
			}
			// Still pause politely after an error so we don't hammer the site
			select {
			case <-ctx.Done():
				zw.Close()
				f.Close()
				return false, successCount, ctx.Err()
			case <-time.After(baseDelay):
			}
			continue
		}
		consecutiveRateLimits = 0
		var res struct {
			HTML string `json:"html"`
		}
		if json.Unmarshal(raw, &res) != nil || strings.TrimSpace(res.HTML) == "" {
			continue
		}

		// Download & embed inline illustrations into OEBPS/Images/
		var imgErr error
		chBody := epubImgRe.ReplaceAllStringFunc(res.HTML, func(tag string) string {
			sub := originalImage.FindStringSubmatch(tag)
			if sub == nil {
				sub = lazyImage.FindStringSubmatch(tag)
			}
			if sub == nil {
				sub = epubImgRe.FindStringSubmatch(tag)
			}
			if len(sub) < 2 {
				return ""
			}
			orig := resolveAbsURL(sub[1], ch.URL, src.BaseURL)
			if orig == "" {
				return ""
			}
			localHref, exists := imgMap[orig]
			if !exists && imgSeq < 150 {
				if data, ct, err := m.fetchRemoteBytes(ctx, orig, req.SourceID, ch.URL); err == nil && len(data) > 0 {
					imgSeq++
					ext := extFromMime(ct)
					localHref = fmt.Sprintf("Images/img_%03d%s", imgSeq, ext)
					if e := writeZipBytes(zw, "OEBPS/"+localHref, data); e != nil {
						imgErr = e
						return ""
					}
					manifest = append(manifest, manifestItem{
						ID:   fmt.Sprintf("img_%03d", imgSeq),
						Href: localHref,
						Mime: ct,
					})
					imgMap[orig] = localHref
				}
			}
			if localHref == "" {
				return ""
			}
			return fmt.Sprintf(`<img src="../%s" alt="illustration"/>`, localHref)
		})

		chBody = StripLeadingDuplicateTitleHTML(chBody, ch.Name)

		successCount++
		if actualFirstIdx == 0 {
			actualFirstIdx = ch.Index
		}
		actualLastIdx = ch.Index
		chID := fmt.Sprintf("ch_%04d", successCount)
		chHref := fmt.Sprintf("Text/%s.xhtml", chID)
		xhtml := fmt.Sprintf(`<?xml version="1.0" encoding="utf-8"?>
<!DOCTYPE html>
<html xmlns="http://www.w3.org/1999/xhtml" lang="zh-Hant">
<head><meta charset="utf-8"/><title>%s</title></head>
<body>
<h2>%s</h2>
%s
</body>
</html>`, html.EscapeString(ch.Name), html.EscapeString(ch.Name), chBody)

		if imgErr != nil {
			return false, 0, imgErr
		}

		if e := writeZipString(zw, "OEBPS/"+chHref, xhtml); e != nil {
			return false, 0, e
		}
		manifest = append(manifest, manifestItem{ID: chID, Href: chHref, Mime: "application/xhtml+xml"})
		spine = append(spine, spineCh{ID: chID, Href: chHref, Title: ch.Name})
		archived = append(archived, ch.URL)

		select {
		case <-ctx.Done():
			zw.Close()
			f.Close()
			return false, successCount, ctx.Err()
		case <-time.After(baseDelay):
		}
	}

	if successCount == 0 {
		zw.Close()
		f.Close()
		return stoppedEarly, 0, fmt.Errorf("沒有任何章節成功抓到內容（該來源可能被網站擋住或需要登入）")
	}

	// 5. Write OEBPS/toc.ncx & OEBPS/content.opf
	epubTitle := req.BookName
	if req.VolumeLabel != "" {
		epubTitle = req.BookName + " " + req.VolumeLabel
	}
	var ncxNav strings.Builder
	for i, s := range spine {
		ncxNav.WriteString(fmt.Sprintf(`    <navPoint id="np-%d" playOrder="%d"><navLabel><text>%s</text></navLabel><content src="%s"/></navPoint>`+"\n",
			i+1, i+1, html.EscapeString(s.Title), s.Href))
	}
	ncx := fmt.Sprintf(`<?xml version="1.0" encoding="utf-8"?>
<ncx xmlns="http://www.daisy.org/z3986/2005/ncx/" version="2005-1">
  <head><meta name="dtb:uid" content="cr-%s"/></head>
  <docTitle><text>%s</text></docTitle>
  <navMap>
%s  </navMap>
</ncx>`, j.ID, html.EscapeString(epubTitle), ncxNav.String())

	if e := writeZipString(zw, "OEBPS/toc.ncx", ncx); e != nil {
		return false, 0, e
	}

	var manBuf, spBuf strings.Builder
	manBuf.WriteString(`    <item id="ncx" href="toc.ncx" media-type="application/x-dtbncx+xml"/>` + "\n")
	for _, it := range manifest {
		propAttr := ""
		if it.Prop != "" {
			propAttr = ` properties="` + it.Prop + `"`
		}
		manBuf.WriteString(fmt.Sprintf(`    <item id="%s" href="%s" media-type="%s"%s/>`+"\n", it.ID, it.Href, it.Mime, propAttr))
	}
	for _, s := range spine {
		spBuf.WriteString(fmt.Sprintf(`    <itemref idref="%s"/>`+"\n", s.ID))
	}
	coverMeta := ""
	for _, it := range manifest {
		if it.ID == "cover-img" {
			coverMeta = `<meta name="cover" content="cover-img"/>`
		}
	}
	opf := fmt.Sprintf(`<?xml version="1.0" encoding="utf-8"?>
<package xmlns="http://www.idpf.org/2007/opf" version="3.0" unique-identifier="uid">
  <metadata xmlns:dc="http://purl.org/dc/elements/1.1/">
    <dc:identifier id="uid">cr-%s</dc:identifier>
    <dc:title>%s</dc:title>
    <dc:creator>%s</dc:creator>
    <dc:language>zh-Hant</dc:language>
    %s
  </metadata>
  <manifest>
%s  </manifest>
  <spine toc="ncx">
%s  </spine>
</package>`, j.ID, html.EscapeString(epubTitle), html.EscapeString(req.Author), coverMeta, manBuf.String(), spBuf.String())

	if e := writeZipString(zw, "OEBPS/content.opf", opf); e != nil {
		return false, 0, e
	}

	if err := zw.Close(); err != nil {
		f.Close()
		return stoppedEarly, successCount, err
	}
	if err := f.Close(); err != nil {
		return stoppedEarly, successCount, err
	}

	suffix := rangeSuffix(req)
	if stoppedEarly && actualFirstIdx > 0 && actualLastIdx > 0 {
		if req.VolumeLabel != "" {
			suffix = "_" + safeFileName(req.VolumeLabel) + fmt.Sprintf("_ch%03d-%03d", actualFirstIdx, actualLastIdx)
		} else {
			suffix = fmt.Sprintf("_ch%03d-%03d", actualFirstIdx, actualLastIdx)
		}
		m.updateJob(j, func(x *Job) {
			x.Done = doneOffset + successCount
			x.PartialNote = fmt.Sprintf("⚠️ 站方限流自動止損：已安全打包並上傳第 %d~%d 章（共 %d 章）！等 5 分鐘後點「⚡ 只補抓未歸檔」即可無縫接續。", actualFirstIdx, actualLastIdx, successCount)
		})
	}
	filename := safeBook + suffix + ".epub"
	srcFolder := safeFileName(src.Name)
	subPath := "輕小說-EPUB/" + srcFolder + "/" + safeBook
	if err := m.deliverFile(ctx, j, tmpPath, subPath, filename, "application/epub+zip"); err != nil {
		return stoppedEarly, successCount, err
	}
	m.recordChaptersArchived(MakeBookKey(req.SourceID, req.BookLink, req.BookName), req.BookName, archived)
	return stoppedEarly, successCount, nil
}

// --- Markdown Archiver (Separated under 輕小說-MD/<來源>/; supports single .md OR chapter folder + images/) ---

func (m *Manager) archiveNovelMarkdown(ctx context.Context, j *Job, req StartRequest) error {
	isChapters := req.Format == "md-chapters"
	shouldSplit := req.SplitByVolume == nil || *req.SplitByVolume
	if !isChapters && req.VolumeLabel == "" && shouldSplit {
		if groups, hasVols := GroupChaptersByVolume(req.Chapters); hasVols {
			if len(groups) > 1 {
				totalAll := len(req.Chapters)
				doneOffset := 0
				archivedVols := 0
				for gi, grp := range groups {
					subReq := req
					subReq.Chapters = grp.Chapters
					subReq.VolumeLabel = grp.Label
					stoppedEarly, volDone, err := m.archiveSingleNovelMarkdown(ctx, j, subReq, doneOffset, totalAll, gi+1, len(groups))
					doneOffset += volDone
					if err != nil {
						if archivedVols > 0 {
							m.updateJob(j, func(x *Job) {
								x.Done = doneOffset
								x.PartialNote = fmt.Sprintf("⚠️ 已完成前 %d 卷，第 %s 抓取中斷（%v）；稍後點「⚡ 只補抓未歸檔」即可接續。", archivedVols, grp.Label, err)
							})
							return nil
						}
						return err
					}
					archivedVols++
					if stoppedEarly {
						return nil
					}
				}
				return nil
			}
			if len(groups) == 1 && groups[0].Label != "" {
				req.VolumeLabel = groups[0].Label
			}
		}
	}
	_, _, err := m.archiveSingleNovelMarkdown(ctx, j, req, 0, len(req.Chapters), 1, 1)
	return err
}

func (m *Manager) archiveSingleNovelMarkdown(ctx context.Context, j *Job, req StartRequest, doneOffset, totalAll, volNo, volTotal int) (bool, int, error) {
	var archived []string
	src, _ := m.srcMgr.GetSource(req.SourceID)
	safeBook := safeFileName(req.BookName)
	srcFolder := safeFileName(src.Name)
	isChapters := req.Format == "md-chapters"
	if isChapters {
		defer func() {
			m.recordChaptersArchived(MakeBookKey(req.SourceID, req.BookLink, req.BookName), req.BookName, archived)
		}()
	}
	volPrefix := ""
	if req.VolumeLabel != "" {
		if volTotal > 1 {
			volPrefix = fmt.Sprintf("[%s %d/%d] ", req.VolumeLabel, volNo, volTotal)
		} else {
			volPrefix = fmt.Sprintf("[%s] ", req.VolumeLabel)
		}
	}

	m.updateJob(j, func(x *Job) {
		x.Status = "running"
		if isChapters {
			x.Message = volPrefix + "開始抓取輕小說並建立分章 Markdown + 插圖資料夾..."
		} else {
			x.Message = volPrefix + "開始抓取輕小說並彙整為 Markdown 檔..."
		}
	})

	baseDelay := 1200 * time.Millisecond
	if req.SourceID == 1827634460 {
		baseDelay = 2600 * time.Millisecond
	}

	var singleBuf strings.Builder
	if !isChapters {
		mdTitle := req.BookName
		if req.VolumeLabel != "" {
			mdTitle = req.BookName + " " + req.VolumeLabel
		}
		singleBuf.WriteString("# " + mdTitle + "\n\n")
		if req.Author != "" {
			singleBuf.WriteString("> 作者：" + req.Author + " ｜ 來源：" + src.Name + "\n\n---\n\n")
		}
	}

	bookSubPath := "輕小說-MD/" + srcFolder + "/" + safeBook
	imgSubPath := bookSubPath + "/images"
	imgSeq := 0
	imgMap := make(map[string]string)

	// For chapter-folder mode, also save cover.jpg into images/ if available
	if isChapters && req.CoverURL != "" {
		if data, ct, err := m.fetchRemoteBytes(ctx, req.CoverURL, req.SourceID, src.BaseURL+"/"); err == nil && len(data) > 0 {
			tmpCov := filepath.Join(os.TempDir(), fmt.Sprintf("cr_mdcov_%s%s", j.ID, extFromMime(ct)))
			if os.WriteFile(tmpCov, data, 0o644) == nil {
				_ = m.deliverFile(ctx, j, tmpCov, imgSubPath, "cover"+extFromMime(ct), ct)
				_ = os.Remove(tmpCov)
			}
		}
	}

	successCount := 0
	consecutiveRateLimits := 0
	stoppedEarly := false
	actualFirstIdx, actualLastIdx := 0, 0
	backoffs := []time.Duration{12 * time.Second, 25 * time.Second, 45 * time.Second}

	for i, ch := range req.Chapters {
		var raw json.RawMessage
		var err error
		lastWasRateLimit := false

		for attempt := 0; attempt <= len(backoffs); attempt++ {
			m.updateJob(j, func(x *Job) {
				x.Done = doneOffset + i
				if attempt == 0 {
					x.Message = fmt.Sprintf("%s抓取 MD 章節 (%d/%d)：%s", volPrefix, doneOffset+i+1, totalAll, truncateRunes(ch.Name, 20))
				} else {
					x.Message = fmt.Sprintf("%s重試 MD 章節 (%d/%d 第%d次)：%s", volPrefix, doneOffset+i+1, totalAll, attempt, truncateRunes(ch.Name, 18))
				}
			})

			chCtx, chCancel := context.WithTimeout(ctx, 40*time.Second)
			raw, err = m.srcMgr.Call(chCtx, req.SourceID, "chapterHtml", map[string]any{
				"url":  ch.URL,
				"name": ch.Name,
			})
			chCancel()
			if err == nil {
				break
			}
			errStr := err.Error()
			isRateLimit := strings.Contains(errStr, "RATE") || strings.Contains(errStr, "429") ||
				strings.Contains(errStr, "過於頻繁") || strings.Contains(errStr, "timeout") || strings.Contains(errStr, "deadline")
			lastWasRateLimit = isRateLimit
			if !isRateLimit || attempt >= len(backoffs) {
				break
			}
			wait := backoffs[attempt]
			log.Printf("[Archiver/MD] 章節 %s 遭遇限流，暫停 %v 後重試 (%d/%d)...", ch.Name, wait, attempt+1, len(backoffs))
			m.updateJob(j, func(x *Job) {
				x.Message = fmt.Sprintf("%s站方限流，暫停 %d 秒後自動重試 (%d/%d)...", volPrefix, int(wait.Seconds()), doneOffset+i+1, totalAll)
			})
			select {
			case <-ctx.Done():
				return false, successCount, ctx.Err()
			case <-time.After(wait):
			}
		}

		if err != nil {
			log.Printf("[Archiver/MD] 跳過章節 %s: %v", ch.Name, err)
			if lastWasRateLimit {
				consecutiveRateLimits++
				if consecutiveRateLimits >= 2 {
					stoppedEarly = true
					log.Printf("[Archiver/MD] 連續 %d 章遭遇限流，啟動自動止損打包（已安全抓到 %d 章）！", consecutiveRateLimits, successCount)
					break
				}
			}
			select {
			case <-ctx.Done():
				return false, successCount, ctx.Err()
			case <-time.After(baseDelay):
			}
			continue
		}
		consecutiveRateLimits = 0

		var res struct {
			HTML string `json:"html"`
		}
		if json.Unmarshal(raw, &res) != nil || strings.TrimSpace(res.HTML) == "" {
			continue
		}

		// Replace <img> tags with Markdown image syntax before converting HTML to Markdown
		preMD := epubImgRe.ReplaceAllStringFunc(res.HTML, func(tag string) string {
			sub := originalImage.FindStringSubmatch(tag)
			if sub == nil {
				sub = lazyImage.FindStringSubmatch(tag)
			}
			if sub == nil {
				sub = epubImgRe.FindStringSubmatch(tag)
			}
			if len(sub) < 2 {
				return ""
			}
			orig := resolveAbsURL(sub[1], ch.URL, src.BaseURL)
			if orig == "" {
				return ""
			}
			if !isChapters {
				// Single-file MD: keep remote image link cleanly
				return "\n\n![插圖](" + orig + ")\n\n"
			}
			// Chapter-folder MD: download illustration into images/ subfolder!
			relHref, exists := imgMap[orig]
			if !exists && imgSeq < 150 {
				if data, ct, err := m.fetchRemoteBytes(ctx, orig, req.SourceID, ch.URL); err == nil && len(data) > 0 {
					imgSeq++
					imgName := fmt.Sprintf("img_%03d%s", imgSeq, extFromMime(ct))
					tmpImg := filepath.Join(os.TempDir(), fmt.Sprintf("cr_mdimg_%s_%d%s", j.ID, imgSeq, extFromMime(ct)))
					if os.WriteFile(tmpImg, data, 0o644) == nil {
						if err := m.deliverFile(ctx, j, tmpImg, imgSubPath, imgName, ct); err == nil {
							relHref = "images/" + imgName
							imgMap[orig] = relHref
						}
						_ = os.Remove(tmpImg)
					}
				}
			}
			if relHref == "" {
				return ""
			}
			return "\n\n![插圖](" + relHref + ")\n\n"
		})

		mdBody := StripLeadingDuplicateTitleMD(reader.HTMLToMarkdown(preMD), ch.Name)
		successCount++
		if actualFirstIdx == 0 {
			actualFirstIdx = ch.Index
		}
		actualLastIdx = ch.Index

		if isChapters {
			chNum := ch.Index
			if chNum <= 0 {
				chNum = successCount
			}
			chMD := "# " + ch.Name + "\n\n" + mdBody + "\n"
			chFile := fmt.Sprintf("%03d_%s.md", chNum, safeFileName(ch.Name))
			tmpMD := filepath.Join(os.TempDir(), fmt.Sprintf("cr_mdch_%s_%d.md", j.ID, chNum))
			if err := os.WriteFile(tmpMD, []byte(chMD), 0o644); err != nil {
				return false, successCount, err
			}
			errDel := m.deliverFile(ctx, j, tmpMD, bookSubPath, chFile, "text/markdown")
			_ = os.Remove(tmpMD)
			if errDel != nil {
				return false, successCount, errDel
			}
			archived = append(archived, ch.URL)
		} else {
			singleBuf.WriteString("## " + ch.Name + "\n\n")
			singleBuf.WriteString(mdBody)
			singleBuf.WriteString("\n\n---\n\n")
			archived = append(archived, ch.URL)
		}

		select {
		case <-ctx.Done():
			return false, successCount, ctx.Err()
		case <-time.After(baseDelay):
		}
	}

	if successCount == 0 {
		return stoppedEarly, 0, fmt.Errorf("沒有任何章節成功抓到內容（來源可能受限或需登入）")
	}

	if stoppedEarly && actualFirstIdx > 0 && actualLastIdx > 0 {
		m.updateJob(j, func(x *Job) {
			x.Done = doneOffset + successCount
			x.PartialNote = fmt.Sprintf("⚠️ 站方限流自動止損：已安全保存並上傳第 %d~%d 章（共 %d 章）！等 5 分鐘後點「⚡ 只補抓未歸檔」即可無縫接續。", actualFirstIdx, actualLastIdx, successCount)
		})
	}

	if !isChapters {
		tmpMD := filepath.Join(os.TempDir(), fmt.Sprintf("cr_mdsingle_%s_%d.md", j.ID, volNo))
		if err := os.WriteFile(tmpMD, []byte(singleBuf.String()), 0o644); err != nil {
			return stoppedEarly, successCount, err
		}
		defer os.Remove(tmpMD)
		suffix := rangeSuffix(req)
		if stoppedEarly && actualFirstIdx > 0 && actualLastIdx > 0 {
			if req.VolumeLabel != "" {
				suffix = "_" + safeFileName(req.VolumeLabel) + fmt.Sprintf("_ch%03d-%03d", actualFirstIdx, actualLastIdx)
			} else {
				suffix = fmt.Sprintf("_ch%03d-%03d", actualFirstIdx, actualLastIdx)
			}
		}
		if err := m.deliverFile(ctx, j, tmpMD, "輕小說-MD/"+srcFolder+"/"+safeBook, safeBook+suffix+".md", "text/markdown"); err != nil {
			return stoppedEarly, successCount, err
		}
	}
	if !isChapters {
		m.recordChaptersArchived(MakeBookKey(req.SourceID, req.BookLink, req.BookName), req.BookName, archived)
	}
	return stoppedEarly, successCount, nil
}

// --- Manga CBZ Archiver ---

func (m *Manager) archiveManga(ctx context.Context, j *Job, req StartRequest) error {
	var archived []string
	defer func() {
		m.recordChaptersArchived(MakeBookKey(req.SourceID, req.BookLink, req.BookName), req.BookName, archived)
	}()
	src, _ := m.srcMgr.GetSource(req.SourceID)
	safeBook := safeFileName(req.BookName)
	srcFolder := safeFileName(src.Name)
	subPath := "漫畫/" + srcFolder + "/" + safeBook
	archivedAny := false

	for i, ch := range req.Chapters {
		m.updateJob(j, func(x *Job) {
			x.Status = "running"
			x.Done = i
			x.Message = fmt.Sprintf("抓取漫畫 (%d/%d)：%s", i+1, len(req.Chapters), truncateRunes(ch.Name, 20))
		})

		pgCtx, pgCancel := context.WithTimeout(ctx, 65*time.Second)
		raw, err := m.srcMgr.Call(pgCtx, req.SourceID, "pages", map[string]any{"url": ch.URL})
		pgCancel()
		if err != nil {
			log.Printf("[Archiver] 漫畫章節 %s 失敗: %v", ch.Name, err)
			continue
		}
		var pages []struct {
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
		}
		if json.Unmarshal(raw, &pages) != nil || len(pages) == 0 {
			continue
		}

		tmpPath := filepath.Join(os.TempDir(), fmt.Sprintf("cr_cbz_%s_%d.cbz", j.ID, i))
		f, err := os.Create(tmpPath)
		if err != nil {
			continue
		}
		zw := zip.NewWriter(f)
		okPages := 0
		conc := imgConcurrency()
		if conc <= 1 {
			for pi, pg := range pages {
				rawURL := pg.URL
				if hi := strings.Index(rawURL, "#"); hi >= 0 {
					rawURL = rawURL[:hi]
				}
				ref := src.BaseURL + "/"
				for k, v := range pg.Headers {
					if strings.EqualFold(k, "referer") && v != "" {
						ref = v
					}
				}
				data, ct, err := m.fetchRemoteBytes(ctx, rawURL, req.SourceID, ref)
				if err != nil || len(data) == 0 {
					continue
				}
				okPages++
				ext := extFromMime(ct)
				hdr := &zip.FileHeader{Name: fmt.Sprintf("%04d%s", pi+1, ext), Method: zip.Store}
				if e := writeZipBytes(zw, hdr.Name, data); e != nil {
					f.Close()
					os.Remove(tmpPath)
					return e
				}
			}
		} else {
			// Bounded-window concurrent page fetcher (3-4x faster on home PC while capping RAM!)
			type fetchedPage struct {
				data []byte
				ct   string
			}
			window := conc * 2
			for start := 0; start < len(pages); start += window {
				end := start + window
				if end > len(pages) {
					end = len(pages)
				}
				results := make([]fetchedPage, end-start)
				sem := make(chan struct{}, conc)
				var wg sync.WaitGroup
				for offset := 0; offset < end-start; offset++ {
					pi := start + offset
					pg := pages[pi]
					wg.Add(1)
					sem <- struct{}{}
					go func(slot int, pURL string, pHdrs map[string]string) {
						defer wg.Done()
						defer func() {
							<-sem
						}()
						rawURL := pURL
						if hi := strings.Index(rawURL, "#"); hi >= 0 {
							rawURL = rawURL[:hi]
						}
						ref := src.BaseURL + "/"
						for k, v := range pHdrs {
							if strings.EqualFold(k, "referer") && v != "" {
								ref = v
							}
						}
						if data, ct, err := m.fetchRemoteBytes(ctx, rawURL, req.SourceID, ref); err == nil && len(data) > 0 {
							results[slot] = fetchedPage{data: data, ct: ct}
						}
					}(offset, pg.URL, pg.Headers)
				}
				wg.Wait()
				for offset, fp := range results {
					if len(fp.data) == 0 {
						continue
					}
					okPages++
					ext := extFromMime(fp.ct)
					hdr := &zip.FileHeader{Name: fmt.Sprintf("%04d%s", start+offset+1, ext), Method: zip.Store}
					if e := writeZipBytes(zw, hdr.Name, fp.data); e != nil {
						f.Close()
						os.Remove(tmpPath)
						return e
					}
				}
			}
		}
		zipErr := zw.Close()
		fileErr := f.Close()
		if zipErr != nil || fileErr != nil {
			os.Remove(tmpPath)
			if zipErr != nil {
				return zipErr
			}
			return fileErr
		}

		if okPages != len(pages) {
			_ = os.Remove(tmpPath)
			continue
		}

		chNum := ch.Index
		if chNum <= 0 {
			chNum = i + 1
		}
		filename := fmt.Sprintf("%03d_%s.cbz", chNum, safeFileName(ch.Name))
		if err := m.deliverFile(ctx, j, tmpPath, subPath, filename, "application/vnd.comicbook+zip"); err != nil {
			_ = os.Remove(tmpPath)
			return err
		}
		_ = os.Remove(tmpPath)
		archived = append(archived, ch.URL)
		archivedAny = true
	}

	if !archivedAny {
		return fmt.Errorf("沒有任何漫畫話數成功抓取（來源可能受限或逾時）")
	}
	return nil
}

// --- Delivery: Upload to Google Drive via Apps Script Bridge OR store in local data/archived/ ---

func (m *Manager) deliverFile(ctx context.Context, j *Job, localTmp, subPath, filename, mimeType string) error {
	if m.UploadConfigured() {
		m.updateJob(j, func(x *Job) {
			x.Status = "uploading"
			x.Message = "上傳至 Google Drive：" + filename
		})
		if err := m.uploadViaAppsScript(ctx, localTmp, subPath, filename, mimeType); err != nil {
			log.Printf("[Archiver] Google Drive 上傳失敗 (%v)，改存本機歸檔資料夾備援", err)
			m.updateJob(j, func(x *Job) {
				x.Destination = "local"
			})
		} else {
			return nil
		}
	}

	// Local archived folder fallback (auto-scanned into CloudReader library!)
	dstDir := filepath.Join(m.archive, filepath.FromSlash(subPath))
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return err
	}
	dstPath := filepath.Join(dstDir, filename)
	return copyFile(localTmp, dstPath)
}

func (m *Manager) uploadViaAppsScript(ctx context.Context, filePath, subPath, filename, mimeType string) error {
	info, err := os.Stat(filePath)
	if err != nil {
		return err
	}
	if info.Size() > 35<<20 {
		return fmt.Errorf("file too large for Apps Script upload (%d MB > 35 MB)", info.Size()/(1<<20))
	}

	// Build JSON envelope prefix with standard Marshal (properly escapes all metadata fields),
	// then stream file bytes through base64.NewEncoder over io.Pipe -> <128 KB RAM even for 35 MB uploads!
	headerBytes, err := json.Marshal(map[string]string{
		"secret":   m.cfg.GDriveUploadSecret,
		"folderId": m.cfg.GDriveFolderID,
		"subPath":  subPath,
		"filename": filename,
		"mimeType": mimeType,
	})
	if err != nil {
		return err
	}
	if len(headerBytes) < 2 || headerBytes[len(headerBytes)-1] != '}' {
		return fmt.Errorf("unexpected json header")
	}
	prefix := append(headerBytes[:len(headerBytes)-1], []byte(`,"dataBase64":"`)...)
	suffix := []byte(`"}`)
	b64Len := int64(base64.StdEncoding.EncodedLen(int(info.Size())))
	totalLen := int64(len(prefix)) + b64Len + int64(len(suffix))

	pr, pw := io.Pipe()
	go func() {
		f, openErr := os.Open(filePath)
		if openErr != nil {
			_ = pw.CloseWithError(openErr)
			return
		}
		defer f.Close()

		if _, wErr := pw.Write(prefix); wErr != nil {
			_ = pw.CloseWithError(wErr)
			return
		}
		enc := base64.NewEncoder(base64.StdEncoding, pw)
		bufPtr := reader.StreamBufPool.Get().(*[]byte)
		_, copyErr := io.CopyBuffer(enc, f, *bufPtr)
		reader.StreamBufPool.Put(bufPtr)
		if copyErr != nil {
			_ = enc.Close()
			_ = pw.CloseWithError(copyErr)
			return
		}
		if closeErr := enc.Close(); closeErr != nil {
			_ = pw.CloseWithError(closeErr)
			return
		}
		if _, wErr := pw.Write(suffix); wErr != nil {
			_ = pw.CloseWithError(wErr)
			return
		}
		_ = pw.Close()
	}()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.cfg.GDriveUploadURL, pr)
	if err != nil {
		_ = pr.Close()
		return err
	}
	req.ContentLength = totalLen
	req.Header.Set("Content-Type", "application/json")

	resp, err := m.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("apps script HTTP %d: %s", resp.StatusCode, string(body))
	}
	var out struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(body, &out); err != nil || !out.OK {
		return fmt.Errorf("apps script error: %s", string(body))
	}
	return nil
}

func (m *Manager) fetchRemoteBytes(ctx context.Context, targetURL string, sourceID int64, referer string) ([]byte, string, error) {
	u, err := sources.IsSafeExternalURL(targetURL)
	if err != nil {
		return nil, "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, "", err
	}
	prefs := m.srcMgr.GetPrefs(sourceID)
	ua, _ := prefs["_userAgent"].(string)
	if ua == "" {
		ua = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	}
	req.Header.Set("User-Agent", ua)
	if referer != "" {
		req.Header.Set("Referer", referer)
	}
	if ck, ok := prefs["_cookie"].(string); ok && ck != "" {
		if src, ok := m.srcMgr.GetSource(sourceID); ok && sources.SameDomain(src.BaseURL, targetURL) {
			req.Header.Set("Cookie", ck)
		}
	}

	resp, err := sources.FetchMedia(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 15<<20))
	if err != nil {
		return nil, "", err
	}
	ct := resp.Header.Get("Content-Type")
	if idx := strings.IndexByte(ct, ';'); idx >= 0 {
		ct = strings.TrimSpace(ct[:idx])
	}
	if ct == "" || ct == "application/octet-stream" {
		ct = mimeFromExt(path.Ext(u.Path))
	}
	return b, ct, nil
}

func writeZipString(zw *zip.Writer, name, content string) error {
	w, e := zw.Create(name)
	if e != nil {
		return e
	}
	_, e = io.WriteString(w, content)
	return e
}

func writeZipBytes(zw *zip.Writer, name string, data []byte) error {
	w, e := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
	if e != nil {
		return e
	}
	_, e = w.Write(data)
	return e
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	return guard.Write(dst, in)
}

func resolveAbsURL(orig, chURL, baseURL string) string {
	s := strings.TrimSpace(orig)
	if s == "" || strings.HasPrefix(strings.ToLower(s), "data:") {
		return ""
	}
	if strings.HasPrefix(s, "//") {
		return "https:" + s
	}
	if strings.HasPrefix(strings.ToLower(s), "http://") || strings.HasPrefix(strings.ToLower(s), "https://") {
		return s
	}
	base, err := url.Parse(chURL)
	if err != nil || base.Host == "" {
		base, _ = url.Parse(baseURL)
	}
	if base != nil {
		if r, err := base.Parse(s); err == nil {
			return r.String()
		}
	}
	return ""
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

var unsafeNameRe = regexp.MustCompile(`[<>:"/\\|?*\x00-\x1f]+`)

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

func truncateRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}

func rangeSuffix(req StartRequest) string {
	if strings.TrimSpace(req.VolumeLabel) != "" {
		return "_" + safeFileName(strings.TrimSpace(req.VolumeLabel))
	}
	if len(req.Chapters) == 0 {
		return ""
	}
	first := req.Chapters[0].Index
	last := req.Chapters[len(req.Chapters)-1].Index
	if req.StartFrom > 1 || req.EndAt > 0 || (req.IncrementalOnly && first > 1) {
		return fmt.Sprintf("_ch%03d-%03d", first, last)
	}
	return ""
}

func imgConcurrency() int {
	v := strings.TrimSpace(os.Getenv("ARCHIVER_IMG_CONCURRENCY"))
	if n, err := strconv.Atoi(v); err == nil && n >= 1 && n <= 6 {
		return n
	}
	return 1
}

// Unused helper guard for strconv import if needed later
var _ = strconv.Itoa

func (m *Manager) Close() {
	m.cancel()
	<-m.done
}

func (m *Manager) recordChapterArchived(key, name, u string) {
	m.recordChaptersArchived(key, name, []string{u})
}
