package archiver

import (
	"archive/zip"
	"bytes"
	"cloud-reader/internal/guard"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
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
	isTruncated     bool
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
	ID           string        `json:"id"`
	SourceID     int64         `json:"sourceId"`
	ItemType     int           `json:"itemType"`
	BookName     string        `json:"bookName"`
	Status       string        `json:"status"` // queued | running | uploading | done | error
	Done         int           `json:"done"`
	Total        int           `json:"total"`
	Message      string        `json:"message"`
	PartialNote  string        `json:"partialNote,omitempty"`
	Destination  string        `json:"destination"` // "gdrive" | "local"
	Error        string        `json:"error,omitempty"`
	ImageStats   *ImageStats   `json:"imageStats,omitempty"`
	ChapterStats *ChapterStats `json:"chapterStats,omitempty"`
	StartedAt    time.Time     `json:"startedAt"`
	UpdatedAt    time.Time     `json:"updatedAt"`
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

	mu            sync.RWMutex
	imageFailMu   sync.Mutex
	imageFailures map[string]imageFailure
	nowFunc       func() time.Time // test hook for cooldown clock
	// callChapterHTML is a test seam: when set, chapter HTML comes from
	// it instead of the plugin runner. Nil in production.
	callChapterHTML func(ctx context.Context, req StartRequest, ch ChapterInput) (string, error)
	jobs            []*Job
	jobMap          map[string]*Job
	queue           chan jobTask
	seq             atomic.Int64
	archive         string
	historyPath     string
	history         map[string]BookArchiveRecord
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
	if guard.DecodeState(m.historyPath, b, &parsed) == nil && parsed != nil {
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
		defer guard.Lock(m.historyPath)()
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
		cp := *m.jobs[i]
		cp.ImageStats = m.jobs[i].ImageStats.Clone()
		cp.ChapterStats = m.jobs[i].ChapterStats.Clone()
		out = append(out, cp)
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
	maxCh := 80
	if req.ItemType == 0 {
		maxCh = 20
	}
	if req.Limit > 0 && req.Limit < maxCh {
		maxCh = req.Limit
	}
	note := ""
	if len(chs) > maxCh {
		note = fmt.Sprintf("⚠️ 單次上限 %d 章，已截取前 %d/%d 章，剩餘章節可稍後點「只補抓未歸檔」接續", maxCh, maxCh, len(chs))
		chs = chs[:maxCh]
		req.isTruncated = true
	}
	req.Chapters = chs
	dest := "local"
	if m.UploadConfigured() {
		dest = "gdrive"
	}
	now := time.Now().UTC()
	id := fmt.Sprintf("job-%d-%d", now.Unix(), m.seq.Add(1))
	j := &Job{PartialNote: note,
		ID: id, SourceID: req.SourceID, ItemType: req.ItemType, BookName: req.BookName,
		Status: "queued", Total: len(chs), Message: "排隊等待抓取...", Destination: dest,
		StartedAt: now, UpdatedAt: now,
	}
	m.mu.Lock()
	m.jobs = append(m.jobs, j)
	if len(m.jobs) > 25 {
		for i, old := range m.jobs {
			if old.Status == "done" || old.Status == "error" {
				delete(m.jobMap, old.ID)
				m.jobs = append(m.jobs[:i], m.jobs[i+1:]...)
				break
			}
		}
	}
	m.jobMap[id] = j
	cp := *j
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
	return &cp, nil
}

func (m *Manager) updateJob(j *Job, fn func(*Job)) {
	m.mu.Lock()
	fn(j)
	j.UpdatedAt = time.Now().UTC()
	m.mu.Unlock()
}

func (m *Manager) publishImageStats(j *Job, stats ImageStats) {
	m.updateJob(j, func(x *Job) {
		if x.ImageStats == nil {
			x.ImageStats = &ImageStats{}
		}
		x.ImageStats.merge(stats)
	})
}

func (m *Manager) publishChapterStats(j *Job, stats ChapterStats) {
	m.updateJob(j, func(x *Job) {
		if x.ChapterStats == nil {
			x.ChapterStats = &ChapterStats{}
		}
		x.ChapterStats.merge(stats)
	})
}

var (
	rateLimitBackoffs = []time.Duration{12 * time.Second, 25 * time.Second, 45 * time.Second}
	chapterBackoffs   = []time.Duration{3 * time.Second, 8 * time.Second, 20 * time.Second}
)

// fetchChapterHTML fetches one chapter with retries. Rate-limit, empty
// HTML, and other plugin errors all retry with backoff; a chapter is
// only given up after every attempt fails, and the caller records it
// in ChapterStats so the whole volume fails loudly.
func (m *Manager) fetchChapterHTML(ctx context.Context, j *Job, req StartRequest, ch ChapterInput, volPrefix string, doneOffset, totalAll, i int, stats *ChapterStats) (string, bool, error) {
	var lastErr error
	lastWasRateLimit := false
	maxAttempts := len(rateLimitBackoffs)
	for attempt := 0; attempt <= maxAttempts; attempt++ {
		m.updateJob(j, func(x *Job) {
			x.Done = doneOffset + i
			if attempt == 0 {
				x.Message = fmt.Sprintf("%s抓取章節 (%d/%d)：%s", volPrefix, doneOffset+i+1, totalAll, truncateRunes(ch.Name, 20))
			} else {
				x.Message = fmt.Sprintf("%s重試章節 (%d/%d 第%d次)：%s", volPrefix, doneOffset+i+1, totalAll, attempt, truncateRunes(ch.Name, 18))
			}
		})
		chCtx, chCancel := context.WithTimeout(ctx, 40*time.Second)
		var chapterHTML string
		var err error
		if m.callChapterHTML != nil {
			chapterHTML, err = m.callChapterHTML(chCtx, req, ch)
		} else {
			var raw json.RawMessage
			raw, err = m.srcMgr.Call(chCtx, req.SourceID, "chapterHtml", map[string]any{"url": ch.URL, "name": ch.Name})
			if err == nil {
				var res struct {
					HTML string `json:"html"`
				}
				if json.Unmarshal(raw, &res) != nil {
					err = fmt.Errorf("插件回傳格式錯誤")
				} else {
					chapterHTML = res.HTML
				}
			}
		}
		chCancel()
		if err == nil {
			if verr := validateChapterHTML(chapterHTML); verr != nil {
				err = verr
			} else {
				return chapterHTML, false, nil
			}
		}
		lastErr = err
		lastWasRateLimit = isRateLimitErr(err)
		if attempt >= maxAttempts {
			break
		}
		stats.Retries++
		wait := chapterBackoffs[attempt]
		if lastWasRateLimit {
			wait = rateLimitBackoffs[attempt]
		}
		log.Printf("[Archiver] 章節 %s 失敗 (%v)，%v 後重試 (%d/%d)...", ch.Name, err, wait, attempt+1, maxAttempts)
		select {
		case <-ctx.Done():
			return "", lastWasRateLimit, ctx.Err()
		case <-time.After(wait):
		}
	}
	return "", lastWasRateLimit, lastErr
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
		if m.onComplete != nil {
			m.updateJob(task.job, func(x *Job) { x.Message = "更新書庫索引中..." })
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

func (m *Manager) runVolumeSplit(ctx context.Context, j *Job, req StartRequest, allowSplit bool, partialMsg string, runOne func(context.Context, *Job, StartRequest, int, int, int, int) (bool, int, error)) error {
	shouldSplit := allowSplit && (req.SplitByVolume == nil || *req.SplitByVolume)
	if req.VolumeLabel == "" && shouldSplit {
		if groups, hasVols := GroupChaptersByVolume(req.Chapters); hasVols {
			if len(groups) > 1 {
				totalAll, doneOffset, archivedVols := len(req.Chapters), 0, 0
				used := map[string]int{}
				for gi, grp := range groups {
					subReq := req
					subReq.Chapters = grp.Chapters
					subReq.VolumeLabel = UniqueVolumeLabel(grp.Label, used)
					stoppedEarly, volDone, err := runOne(ctx, j, subReq, doneOffset, totalAll, gi+1, len(groups))
					doneOffset += volDone
					if err != nil {
						if archivedVols > 0 {
							m.updateJob(j, func(x *Job) {
								x.Done = doneOffset
								x.PartialNote = fmt.Sprintf(partialMsg, archivedVols, grp.Label, err)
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
	_, _, err := runOne(ctx, j, req, 0, len(req.Chapters), 1, 1)
	return err
}

func (m *Manager) archiveNovelEPUB(ctx context.Context, j *Job, req StartRequest) error {
	return m.runVolumeSplit(ctx, j, req, true,
		"⚠️ 已完成前 %d 卷，第 %s 抓取失敗（%v）；該卷未上傳未覆蓋，稍後重派即可。",
		m.archiveSingleNovelEPUB)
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
	f, err := os.CreateTemp("", "cr_epub_*.epub")
	if err != nil {
		return false, 0, err
	}
	tmpPath := f.Name()
	defer os.Remove(tmpPath)
	zw := zip.NewWriter(&archiveWriter{f, maxArchiveOutputBytes})
	closed := false
	defer func() {
		if !closed {
			_ = zw.Close()
			_ = f.Close()
		}
	}()
	stage, stageErr := newStagingArea(j.ID)
	if stageErr != nil {
		return false, 0, stageErr
	}
	defer stage.cleanup()
	mimeHdr := &zip.FileHeader{Name: "mimetype", Method: zip.Store}
	mw, err := zw.CreateHeader(mimeHdr)
	if err != nil {
		return false, 0, err
	}
	if _, e := mw.Write([]byte("application/epub+zip")); e != nil {
		return false, 0, e
	}
	if e := WriteZipString(zw, "META-INF/container.xml", "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<container version=\"1.0\" xmlns=\"urn:oasis:names:tc:opendocument:xmlns:container\">\n  <rootfiles>\n    <rootfile full-path=\"OEBPS/content.opf\" media-type=\"application/oebps-package+xml\"/>\n  </rootfiles>\n</container>"); e != nil {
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
	imgMap := make(map[string]string)
	imgSeq := 0
	var illustrations imageBudget
	stats := newImageStats()
	defer func() { m.publishImageStats(j, stats) }()
	if req.CoverURL != "" {
		stats.CoverExpected = 1
		if data, ct, err := m.fetchRemoteBytes(ctx, req.CoverURL, req.SourceID, src.BaseURL+"/"); err == nil && len(data) > 0 {
			ext := ExtFromMime(ct)
			href := "Images/cover" + ext
			if e := WriteZipBytes(zw, "OEBPS/"+href, data); e != nil {
				return false, 0, e
			}
			manifest = append(manifest, manifestItem{ID: "cover-img", Href: href, Mime: ct, Prop: "cover-image"})
			stats.CoverSucceeded = 1
		} else {
			stats.CoverFailed = 1
			stats.Warnings = append(stats.Warnings, fmt.Sprintf("封面下載失敗: %v", err))
			log.Printf("[Archiver] 封面下載失敗 %s: %v", req.BookName, err)
		}
	}
	successCount := 0
	stoppedEarly := false
	actualFirstIdx, actualLastIdx := 0, 0
	chStats := newChapterStats(len(req.Chapters))
	defer func() { m.publishChapterStats(j, chStats) }()
	baseDelay := 1200 * time.Millisecond
	if req.SourceID == 1827634460 {
		baseDelay = 2600 * time.Millisecond
	}
	for i, ch := range req.Chapters {
		chHTML, _, ferr := m.fetchChapterHTML(ctx, j, req, ch, volPrefix, doneOffset, totalAll, i, &chStats)
		if ferr != nil {
			if ctx.Err() != nil {
				return false, successCount, ctx.Err()
			}
			log.Printf("[Archiver] 章節失敗 %s: %v", ch.Name, ferr)
			chStats.addFailure(ch.Name, ferr.Error())
			select {
			case <-ctx.Done():
				return false, successCount, ctx.Err()
			case <-time.After(baseDelay):
			}
			continue
		}
		var imgErr error
		chBody, chExpected := rewriteChapterImages(chHTML, func(c imageCandidate) string {
			if c.Ignored {
				stats.Ignored++
				return ""
			}
			if imgErr != nil {
				return ""
			}
			if imgErr = illustrations.reserve(); imgErr != nil {
				return ""
			}
			stats.Expected++
			var abs []string
			for _, u := range c.URLs {
				if a := resolveAbsURL(u, ch.URL, src.BaseURL); a != "" {
					abs = append(abs, a)
				}
			}
			if len(abs) == 0 {
				stats.addFailure(ch.Name, "圖片 URL 無法解析")
				return ""
			}
			for _, a := range abs {
				if href, ok := imgMap[a]; ok {
					stats.Succeeded++
					return fmt.Sprintf(`<img src="../%s" alt="illustration"/>`, href)
				}
			}
			data, ct, err := m.fetchImageCandidates(ctx, abs, req.SourceID, ch.URL)
			if errors.Is(err, errIgnoredImage) {
				stats.Expected--
				stats.Ignored++
				return ""
			}
			if err != nil || len(data) == 0 {
				stats.addFailure(ch.Name, fmt.Sprintf("%v", err))
				log.Printf("[Archiver] 插圖下載失敗 %s / %s: %v", req.BookName, ch.Name, err)
				return ""
			}
			imgSeq++
			href := fmt.Sprintf("Images/img_%03d%s", imgSeq, ExtFromMime(ct))
			if e := WriteZipBytes(zw, "OEBPS/"+href, data); e != nil {
				imgErr = e
				stats.addFailure(ch.Name, e.Error())
				return ""
			}
			manifest = append(manifest, manifestItem{ID: fmt.Sprintf("img_%03d", imgSeq), Href: href, Mime: ct})
			for _, a := range abs {
				imgMap[a] = href
			}
			stats.Succeeded++
			return fmt.Sprintf(`<img src="../%s" alt="illustration"/>`, href)
		})
		if imgErr != nil {
			return false, 0, imgErr
		}
		if isIllustrationChapter(ch.Name) && chExpected == 0 {
			stats.Expected++
			stats.addFailure(ch.Name, "插圖章回傳 0 張圖")
		}

		chBody = guard.CleanXHTML(StripLeadingDuplicateTitleHTML(chBody, ch.Name))
		if err := validateChapterBody(chBody); err != nil {
			chStats.addFailure(ch.Name, err.Error())
			return false, successCount, err
		}

		successCount++
		chStats.Succeeded = successCount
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

		if e := WriteZipString(zw, "OEBPS/"+chHref, xhtml); e != nil {
			return false, 0, e
		}
		manifest = append(manifest, manifestItem{ID: chID, Href: chHref, Mime: "application/xhtml+xml"})
		spine = append(spine, spineCh{ID: chID, Href: chHref, Title: ch.Name})
		archived = append(archived, ch.URL)

		select {
		case <-ctx.Done():
			return false, successCount, ctx.Err()
		case <-time.After(baseDelay):
		}
	}

	if err := chStats.err(); err != nil {
		return stoppedEarly, successCount, err
	}
	if successCount == 0 {
		return stoppedEarly, 0, fmt.Errorf("沒有任何章節成功抓到內容（該來源可能被網站擋住或需要登入）")
	}
	if err := stats.err(); err != nil {
		return stoppedEarly, successCount, err
	}

	// 5. Write OEBPS/toc.ncx & OEBPS/content.opf
	epubTitle := req.BookName
	if req.VolumeLabel != "" {
		epubTitle = req.BookName + " " + req.VolumeLabel
	}
	var ncxNav strings.Builder
	for i, s := range spine {
		ncxNav.WriteString(fmt.Sprintf(`    <navPoint id="np-%d" playOrder="%d"><navLabel><text>%s</text></navLabel><content src="%s"/></navPoint>`+"\n",
			i+1, i+1, html.EscapeString(s.Title), html.EscapeString(s.Href)))
	}
	ncx := fmt.Sprintf(`<?xml version="1.0" encoding="utf-8"?>
<ncx xmlns="http://www.daisy.org/z3986/2005/ncx/" version="2005-1">
  <head><meta name="dtb:uid" content="cr-%s"/></head>
  <docTitle><text>%s</text></docTitle>
  <navMap>
%s  </navMap>
</ncx>`, html.EscapeString(j.ID), html.EscapeString(epubTitle), ncxNav.String())

	if e := WriteZipString(zw, "OEBPS/toc.ncx", ncx); e != nil {
		return false, 0, e
	}

	var manBuf, spBuf strings.Builder
	manBuf.WriteString(`    <item id="ncx" href="toc.ncx" media-type="application/x-dtbncx+xml"/>` + "\n")
	for _, it := range manifest {
		propAttr := ""
		if it.Prop != "" {
			propAttr = ` properties="` + html.EscapeString(it.Prop) + `"`
		}
		manBuf.WriteString(fmt.Sprintf(`    <item id="%s" href="%s" media-type="%s"%s/>`+"\n",
			html.EscapeString(it.ID), html.EscapeString(it.Href), html.EscapeString(it.Mime), propAttr))
	}
	for _, s := range spine {
		spBuf.WriteString(fmt.Sprintf(`    <itemref idref="%s"/>`+"\n", html.EscapeString(s.ID)))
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
</package>`, html.EscapeString(j.ID), html.EscapeString(epubTitle), html.EscapeString(req.Author), coverMeta, manBuf.String(), spBuf.String())

	if e := WriteZipString(zw, "OEBPS/content.opf", opf); e != nil {
		return false, 0, e
	}

	if err := zw.Close(); err != nil {
		return stoppedEarly, successCount, err
	}
	if err := f.Close(); err != nil {
		return stoppedEarly, successCount, err
	}
	closed = true
	suffix := rangeSuffix(req)
	if stoppedEarly && actualFirstIdx > 0 && actualLastIdx > 0 {
		suffix = partialSuffix(req, actualFirstIdx, actualLastIdx)
		m.updateJob(j, func(x *Job) {
			x.Done = doneOffset + successCount
			x.PartialNote = fmt.Sprintf("⚠️ 站方限流自動止損：已安全打包並上傳第 %d~%d 章（共 %d 章）！等 5 分鐘後點「⚡ 只補抓未歸檔」即可無縫接續。", actualFirstIdx, actualLastIdx, successCount)
		})
	}
	if err := ValidateEPUBChapters(tmpPath, imgSeq, len(req.Chapters)); err != nil {
		return stoppedEarly, successCount, fmt.Errorf("EPUB 完整性驗證失敗，未上傳: %w", err)
	}
	filename := safeBook + suffix + ".epub"
	srcFolder := safeFileName(src.Name)
	subPath := "輕小說-EPUB/" + srcFolder + "/" + safeBook
	if err := m.checkEPUBOverwrite(tmpPath, subPath, filename); err != nil {
		return stoppedEarly, successCount, err
	}
	// Staging atomic: the validated EPUB is only delivered now; any
	// earlier failure left nothing at the destination.
	if err := stage.adopt(tmpPath, subPath, filename, "application/epub+zip"); err != nil {
		return stoppedEarly, successCount, err
	}
	if err := stage.commitToManager(ctx, m, j); err != nil {
		return stoppedEarly, successCount, err
	}
	m.recordChaptersArchived(MakeBookKey(req.SourceID, req.BookLink, req.BookName), req.BookName, archived)
	return stoppedEarly, successCount, nil
}

// --- Markdown Archiver (Separated under 輕小說-MD/<來源>/; supports single .md OR chapter folder + images/) ---

func (m *Manager) archiveNovelMarkdown(ctx context.Context, j *Job, req StartRequest) error {
	return m.runVolumeSplit(ctx, j, req, req.Format != "md-chapters",
		"⚠️ 已完成前 %d 卷，第 %s 抓取中斷（%v）；稍後點「⚡ 只補抓未歸檔」即可接續。",
		m.archiveSingleNovelMarkdown)
}

func (m *Manager) archiveSingleNovelMarkdown(ctx context.Context, j *Job, req StartRequest, doneOffset, totalAll, volNo, volTotal int) (bool, int, error) {
	var archived []string
	src, _ := m.srcMgr.GetSource(req.SourceID)
	safeBook := safeFileName(req.BookName)
	srcFolder := safeFileName(src.Name)
	isChapters := req.Format == "md-chapters"
	// Staging atomic: chapters/images/cover are built in a staging dir
	// and only committed after the whole volume passes image checks.
	// Failure cleans staging and records no history.
	stage, stageErr := newStagingArea(j.ID)
	if stageErr != nil {
		return false, 0, stageErr
	}
	defer stage.cleanup()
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
	var illustrations imageBudget
	imgSubPath := bookSubPath + "/images"
	imgSeq := 0
	imgMap := make(map[string]string)
	stats := newImageStats()
	defer func() { m.publishImageStats(j, stats) }()

	// For chapter-folder mode, also save cover.jpg into images/ if available
	if isChapters && req.CoverURL != "" {
		stats.CoverExpected = 1
		if data, ct, err := m.fetchRemoteBytes(ctx, req.CoverURL, req.SourceID, src.BaseURL+"/"); err == nil && len(data) > 0 {
			if err := stage.write(data, imgSubPath, "cover"+ExtFromMime(ct), ct); err != nil {
				stats.CoverFailed = 1
				stats.Warnings = append(stats.Warnings, fmt.Sprintf("封面暫存失敗: %v", err))
			} else {
				stats.CoverSucceeded = 1
			}
		} else {
			stats.CoverFailed = 1
			stats.Warnings = append(stats.Warnings, fmt.Sprintf("封面下載失敗: %v", err))
		}
	}

	successCount := 0
	stoppedEarly := false
	actualFirstIdx, actualLastIdx := 0, 0
	chStats := newChapterStats(len(req.Chapters))
	defer func() { m.publishChapterStats(j, chStats) }()

	for i, ch := range req.Chapters {
		chHTML, _, ferr := m.fetchChapterHTML(ctx, j, req, ch, volPrefix, doneOffset, totalAll, i, &chStats)
		if ferr != nil {
			if ctx.Err() != nil {
				return false, successCount, ctx.Err()
			}
			log.Printf("[Archiver] 章節失敗 %s: %v", ch.Name, ferr)
			chStats.addFailure(ch.Name, ferr.Error())
			select {
			case <-ctx.Done():
				return false, successCount, ctx.Err()
			case <-time.After(baseDelay):
			}
			continue
		}
		var imgErr error
		preMD, chExpected := rewriteChapterImages(chHTML, func(c imageCandidate) string {
			if c.Ignored {
				stats.Ignored++
				return ""
			}
			if imgErr != nil {
				return ""
			}
			stats.Expected++
			var abs []string
			for _, u := range c.URLs {
				if a := resolveAbsURL(u, ch.URL, src.BaseURL); a != "" {
					abs = append(abs, a)
				}
			}
			if len(abs) == 0 {
				stats.addFailure(ch.Name, "圖片 URL 無法解析")
				return ""
			}
			if !isChapters {
				stats.Succeeded++
				return "\n\n![插圖](" + abs[0] + ")\n\n"
			}
			for _, a := range abs {
				if href, ok := imgMap[a]; ok {
					stats.Succeeded++
					return "\n\n![插圖](" + href + ")\n\n"
				}
			}
			if imgErr = illustrations.reserve(); imgErr != nil {
				return ""
			}
			data, ct, err := m.fetchImageCandidates(ctx, abs, req.SourceID, ch.URL)
			if errors.Is(err, errIgnoredImage) {
				stats.Expected--
				stats.Ignored++
				return ""
			}
			if err != nil || len(data) == 0 {
				stats.addFailure(ch.Name, fmt.Sprintf("%v", err))
				return ""
			}
			imgSeq++
			imgName := fmt.Sprintf("img_%03d%s", imgSeq, ExtFromMime(ct))
			if !fullChapterExport(req, stoppedEarly) {
				// A partial export must not overwrite another chapter's numbered image.
				imgName = fmt.Sprintf("img_%x%s", sha256.Sum256(data), ExtFromMime(ct))
			}
			if err := stage.write(data, imgSubPath, imgName, ct); err != nil {
				stats.addFailure(ch.Name, "圖片暫存寫入失敗: "+err.Error())
				return ""
			}
			relHref := "images/" + imgName
			for _, a := range abs {
				imgMap[a] = relHref
			}
			stats.Succeeded++
			return "\n\n![插圖](" + relHref + ")\n\n"
		})
		if isIllustrationChapter(ch.Name) && chExpected == 0 {
			stats.Expected++
			stats.addFailure(ch.Name, "插圖章回傳 0 張圖")
		}

		if imgErr != nil {
			return false, successCount, imgErr
		}
		mdBody := StripLeadingDuplicateTitleMD(reader.HTMLToMarkdown(guard.Clean(preMD)), ch.Name)
		if err := validateChapterBody(mdBody); err != nil && !strings.Contains(mdBody, "![插圖](") {
			chStats.addFailure(ch.Name, err.Error())
			return false, successCount, err
		}
		successCount++
		chStats.Succeeded = successCount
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
			if err := stage.write([]byte(chMD), bookSubPath, chFile, "text/markdown"); err != nil {
				return false, successCount, err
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

	if err := chStats.err(); err != nil {
		return stoppedEarly, successCount, err
	}
	if successCount == 0 {
		return stoppedEarly, 0, fmt.Errorf("沒有任何章節成功抓到內容（來源可能受限或需登入）")
	}
	if err := stats.err(); err != nil {
		// Staging is cleaned by defer; nothing was delivered and no
		// history is recorded for incomplete volumes.
		return stoppedEarly, successCount, err
	}

	if stoppedEarly && actualFirstIdx > 0 && actualLastIdx > 0 {
		m.updateJob(j, func(x *Job) {
			x.Done = doneOffset + successCount
			x.PartialNote = fmt.Sprintf("⚠️ 站方限流自動止損：已安全保存並上傳第 %d~%d 章（共 %d 章）！等 5 分鐘後點「⚡ 只補抓未歸檔」即可無縫接續。", actualFirstIdx, actualLastIdx, successCount)
		})
	}

	if !isChapters {
		suffix := rangeSuffix(req)
		if stoppedEarly && actualFirstIdx > 0 && actualLastIdx > 0 {
			suffix = partialSuffix(req, actualFirstIdx, actualLastIdx)
		}
		if err := m.checkTextOverwrite(singleBuf.String(), "輕小說-MD/"+srcFolder+"/"+safeBook, safeBook+suffix+".md"); err != nil {
			return stoppedEarly, successCount, err
		}
		if err := stage.write([]byte(singleBuf.String()), "輕小說-MD/"+srcFolder+"/"+safeBook, safeBook+suffix+".md", "text/markdown"); err != nil {
			return stoppedEarly, successCount, err
		}
	}
	if isChapters && !m.UploadConfigured() {
		if err := stage.prepareMarkdown(m.archive, bookSubPath, req, stoppedEarly); err != nil {
			return stoppedEarly, successCount, err
		}
	}
	// Atomic commit: only now do staged files reach the destination.
	if err := stage.commitToManager(ctx, m, j); err != nil {
		return stoppedEarly, successCount, err
	}
	m.recordChaptersArchived(MakeBookKey(req.SourceID, req.BookLink, req.BookName), req.BookName, archived)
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
	stats := newImageStats()
	defer func() { m.publishImageStats(j, stats) }()
	chStats := newChapterStats(len(req.Chapters))
	defer func() { m.publishChapterStats(j, chStats) }()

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
			stats.Expected++
			stats.addFailure(ch.Name, err.Error())
			chStats.addFailure(ch.Name, err.Error())
			continue
		}
		var pages []mangaPageSpec
		if json.Unmarshal(raw, &pages) != nil || len(pages) == 0 {
			stats.Expected++
			stats.addFailure(ch.Name, "漫畫頁面清單為空")
			chStats.addFailure(ch.Name, "漫畫頁面清單為空")
			continue
		}
		stats.Expected += len(pages)

		tmpPath, err := m.buildMangaCBZ(ctx, j, req, src.BaseURL, i, pages)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		okPages := tmpPath.okPages
		stats.Succeeded += okPages
		if okPages != len(pages) {
			for k := 0; k < len(pages)-okPages; k++ {
				stats.addFailure(ch.Name, "漫畫頁下載失敗")
			}
			chStats.addFailure(ch.Name, "漫畫頁下載不完整")
			_ = os.Remove(tmpPath.path)
			continue
		}

		chNum := ch.Index
		if chNum <= 0 {
			chNum = i + 1
		}
		filename := fmt.Sprintf("%03d_%s.cbz", chNum, safeFileName(ch.Name))
		if err := m.deliverFile(ctx, j, tmpPath.path, subPath, filename, "application/vnd.comicbook+zip"); err != nil {
			_ = os.Remove(tmpPath.path)
			return err
		}
		_ = os.Remove(tmpPath.path)
		archived = append(archived, ch.URL)
		archivedAny = true
		chStats.Succeeded++
	}

	if err := chStats.err(); err != nil {
		return err
	}
	if !archivedAny {
		return fmt.Errorf("沒有任何漫畫話數成功抓取（來源可能受限或逾時）")
	}
	if err := stats.err(); err != nil {
		return err
	}
	return nil
}

// --- Delivery: Upload to Google Drive via Apps Script Bridge OR store in local data/archived/ ---

func (m *Manager) deliverFile(ctx context.Context, j *Job, localTmp, subPath, filename, mimeType string) error {
	_, err := m.deliverFileResult(ctx, j, localTmp, subPath, filename, mimeType)
	return err
}

// deliverFileResult delivers one file and returns the local destination
// path when it landed on local disk ("" after a remote upload), so
// staging commit can roll back local files on later failure. The local
// write itself is atomic (guard.Write: temp file + rename in the same
// directory), so a failed copy never leaves a truncated destination.
func (m *Manager) deliverFileResult(ctx context.Context, j *Job, localTmp, subPath, filename, mimeType string) (string, error) {
	if m.UploadConfigured() {
		m.updateJob(j, func(x *Job) {
			x.Status = "uploading"
			x.Message = "上傳至 Google Drive：" + filename
		})
		if err := m.uploadViaAppsScript(ctx, localTmp, subPath, filename, mimeType); err != nil {
			return "", fmt.Errorf("Google Drive 上傳失敗: %w", err)
		}
		m.updateJob(j, func(x *Job) { x.Destination = "gdrive" })
		return "", nil
	}
	dstDir := filepath.Join(m.archive, filepath.FromSlash(subPath))
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return "", err
	}
	dstPath := filepath.Join(dstDir, filename)
	if err := copyFile(localTmp, dstPath); err != nil {
		return "", err
	}
	return dstPath, nil
}

func (m *Manager) uploadViaAppsScript(ctx context.Context, filePath, subPath, filename, mimeType string) error {
	return UploadFileToAppsScript(ctx, m.httpClient, m.cfg.GDriveUploadURL, m.cfg.GDriveUploadSecret, m.cfg.GDriveFolderID, subPath, filename, mimeType, filePath)
}

// UploadFileToAppsScript streams a local file as base64 JSON to the Apps Script upload bridge.
func UploadFileToAppsScript(ctx context.Context, httpClient *http.Client, uploadURL, secret, folderID, subPath, filename, mimeType, filePath string) error {
	info, err := os.Stat(filePath)
	if err != nil {
		return err
	}
	if info.Size() > 35<<20 {
		return fmt.Errorf("file too large for Apps Script upload (%d MB > 35 MB)", info.Size()/(1<<20))
	}

	headerBytes, err := json.Marshal(map[string]string{
		"secret":   secret,
		"folderId": folderID,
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
	totalLen := int64(len(prefix)) + int64(base64.StdEncoding.EncodedLen(int(info.Size()))) + int64(len(suffix))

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

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, uploadURL, pr)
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

type cbzResult struct {
	path    string
	okPages int
}

type mangaPageSpec struct {
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers"`
}

func (m *Manager) fetchMangaPage(ctx context.Context, sourceID int64, baseURL string, pg mangaPageSpec) ([]byte, string) {
	rawURL := pg.URL
	if hi := strings.Index(rawURL, "#"); hi >= 0 {
		rawURL = rawURL[:hi]
	}
	ref := baseURL + "/"
	for k, v := range pg.Headers {
		if strings.EqualFold(k, "referer") && v != "" {
			ref = v
		}
	}
	for attempt := 0; attempt < 2; attempt++ {
		if ctx.Err() != nil {
			return nil, ""
		}
		data, ct, err := m.fetchRemoteBytes(ctx, rawURL, sourceID, ref)
		if err == nil && len(data) > 0 {
			return data, ct
		}
		if attempt == 0 {
			select {
			case <-ctx.Done():
				return nil, ""
			case <-time.After(1 * time.Second):
			}
		}
	}
	return nil, ""
}

func (m *Manager) buildMangaCBZ(ctx context.Context, j *Job, req StartRequest, baseURL string, chIdx int, pages []mangaPageSpec) (cbzResult, error) {
	if len(pages) > maxMangaPagesPerChapter {
		return cbzResult{}, fmt.Errorf("manga chapter exceeds %d pages", maxMangaPagesPerChapter)
	}
	f, err := os.CreateTemp("", "cr_cbz_*.cbz")
	if err != nil {
		return cbzResult{}, err
	}
	tmpPath := f.Name()
	zw := zip.NewWriter(&archiveWriter{f, maxArchiveOutputBytes})
	closed := false
	defer func() {
		if !closed {
			_ = zw.Close()
			_ = f.Close()
			_ = os.Remove(tmpPath)
		}
	}()

	okPages := 0
	conc := imgConcurrency()
	if conc <= 1 {
		for pi, pg := range pages {
			data, ct := m.fetchMangaPage(ctx, req.SourceID, baseURL, pg)
			if len(data) == 0 {
				if ctx.Err() != nil {
					return cbzResult{}, ctx.Err()
				}
				continue
			}
			okPages++
			if e := WriteZipBytes(zw, fmt.Sprintf("%04d%s", pi+1, ExtFromMime(ct)), data); e != nil {
				return cbzResult{}, e
			}
		}
	} else {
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
				select {
				case sem <- struct{}{}:
				case <-ctx.Done():
					wg.Wait()
					return cbzResult{}, ctx.Err()
				}
				wg.Add(1)
				go func(slot int, pg mangaPageSpec) {
					defer wg.Done()
					defer func() { <-sem }()
					if data, ct := m.fetchMangaPage(ctx, req.SourceID, baseURL, pg); len(data) > 0 {
						results[slot] = fetchedPage{data: data, ct: ct}
					}
				}(offset, pages[start+offset])
			}
			wg.Wait()
			if ctx.Err() != nil {
				return cbzResult{}, ctx.Err()
			}
			for offset, fp := range results {
				if len(fp.data) == 0 {
					continue
				}
				okPages++
				if e := WriteZipBytes(zw, fmt.Sprintf("%04d%s", start+offset+1, ExtFromMime(fp.ct)), fp.data); e != nil {
					return cbzResult{}, e
				}
			}
		}
	}

	if err := zw.Close(); err != nil {
		return cbzResult{}, err
	}
	if err := f.Close(); err != nil {
		return cbzResult{}, err
	}
	closed = true
	return cbzResult{path: tmpPath, okPages: okPages}, nil
}

func (m *Manager) fetchRemoteBytes(ctx context.Context, targetURL string, sourceID int64, referer string) ([]byte, string, error) {
	return m.fetchImageCandidates(ctx, []string{targetURL}, sourceID, referer)
}

func WriteZipString(zw *zip.Writer, name, content string) error {
	w, e := zw.Create(name)
	if e != nil {
		return e
	}
	_, e = io.WriteString(w, content)
	return e
}

func WriteZipBytes(zw *zip.Writer, name string, data []byte) error {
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

func ExtFromMime(ct string) string {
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

func MimeFromExt(ext string) string {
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

func safeFileName(s string) string { return SafeFileName(s) }

var reservedDevice = regexp.MustCompile(`(?i)^(CON|PRN|AUX|NUL|COM[1-9]|LPT[1-9]) *(\.|$)`)

func SafeFileName(s string) string {
	original := s
	s = unsafeNameRe.ReplaceAllString(strings.TrimSpace(s), "_")
	s = strings.Trim(s, ". ")
	if s == "" {
		return "book"
	}
	if reservedDevice.MatchString(s) {
		s = "_" + s
	}
	r := []rune(s)
	if len(r) > 70 || len(s) > 180 {
		sum := sha256.Sum256([]byte(original))
		r = r[:min(len(r), 63)]
		for len(string(r)) > 173 {
			r = r[:len(r)-1]
		}
		return fmt.Sprintf("%s_%x", string(r), sum[:3])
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

func volumeSuffix(req StartRequest) string {
	if vol := strings.TrimSpace(req.VolumeLabel); vol != "" {
		return "_" + safeFileName(vol)
	}
	return ""
}

func partialSuffix(req StartRequest, first, last int) string {
	prefix := volumeSuffix(req)
	if req.IncrementalOnly {
		prefix += "_inc"
	}
	return prefix + fmt.Sprintf("_ch%03d-%03d", first, last)
}

func rangeSuffix(req StartRequest) string {
	if len(req.Chapters) == 0 {
		return ""
	}
	if req.IncrementalOnly || req.StartFrom > 1 || req.EndAt > 0 || req.isTruncated {
		return partialSuffix(req, req.Chapters[0].Index, req.Chapters[len(req.Chapters)-1].Index)
	}
	return volumeSuffix(req)
}

func imgConcurrency() int {
	v := strings.TrimSpace(os.Getenv("ARCHIVER_IMG_CONCURRENCY"))
	if n, err := strconv.Atoi(v); err == nil && n >= 1 && n <= 6 {
		return n
	}
	return 1
}

func (m *Manager) Close() {
	m.cancel()
	<-m.done
}

const (
	maxMangaPagesPerChapter = 300
	maxEPUBImages           = 500
	maxArchiveOutputBytes   = 256 << 20
)

// Limit the finished ZIP stream, including headers and central directory.
type archiveWriter struct {
	w         io.Writer
	remaining int64
}

func (w *archiveWriter) Write(p []byte) (int, error) {
	if int64(len(p)) > w.remaining {
		return 0, fmt.Errorf("archive exceeds %d bytes", maxArchiveOutputBytes)
	}
	n, err := w.w.Write(p)
	w.remaining -= int64(n)
	return n, err
}

// Count illustration references across chapters, including repeated URLs.
type imageBudget int

func (n *imageBudget) reserve() error {
	if *n >= maxEPUBImages {
		return fmt.Errorf("archive exceeds %d illustrations", maxEPUBImages)
	}
	*n++
	return nil
}
