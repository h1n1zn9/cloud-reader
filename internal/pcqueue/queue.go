package pcqueue

import (
	"crypto/rand"
	"encoding/hex"

	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"cloud-reader/internal/archiver"
	"cloud-reader/internal/guard"
)

type EnqueueRequest struct {
	SourceID        int64                   `json:"sourceId,omitempty"`
	ItemType        int                     `json:"itemType"` // 0=manga, 2=novel
	Format          string                  `json:"format"`   // "epub" | "md-single" | "md-chapters" | "cbz"
	BookName        string                  `json:"bookName,omitempty"`
	BookLink        string                  `json:"bookLink,omitempty"`
	URL             string                  `json:"url,omitempty"` // shorthand for raw URL POST
	CoverURL        string                  `json:"coverUrl,omitempty"`
	Author          string                  `json:"author,omitempty"`
	Chapters        []archiver.ChapterInput `json:"chapters,omitempty"`
	StartFrom       int                     `json:"startFrom,omitempty"`
	EndAt           int                     `json:"endAt,omitempty"`
	Limit           int                     `json:"limit,omitempty"`
	IncrementalOnly bool                    `json:"incrementalOnly,omitempty"`
}

type Task struct {
	ID              string                  `json:"id"`
	SourceID        int64                   `json:"sourceId,omitempty"`
	ItemType        int                     `json:"itemType"`
	Format          string                  `json:"format"`
	BookName        string                  `json:"bookName"`
	BookLink        string                  `json:"bookLink"`
	CoverURL        string                  `json:"coverUrl,omitempty"`
	Author          string                  `json:"author,omitempty"`
	Chapters        []archiver.ChapterInput `json:"chapters,omitempty"`
	StartFrom       int                     `json:"startFrom,omitempty"`
	EndAt           int                     `json:"endAt,omitempty"`
	Limit           int                     `json:"limit,omitempty"`
	IncrementalOnly bool                    `json:"incrementalOnly,omitempty"`

	ClaimToken   string                 `json:"claimToken,omitempty"`
	Attempt      int                    `json:"attempt"`
	Status       string                 `json:"status"` // pending | running | done | error
	Done         int                    `json:"done"`
	Total        int                    `json:"total"`
	Cursor       int                    `json:"cursor,omitempty"` // 1-based next chapter index for crash/reboot resume
	Message      string                 `json:"message"`
	Error        string                 `json:"error,omitempty"`
	WorkerName   string                 `json:"workerName,omitempty"`
	ImageStats   *archiver.ImageStats   `json:"imageStats,omitempty"`
	ChapterStats *archiver.ChapterStats `json:"chapterStats,omitempty"`
	CreatedAt    time.Time              `json:"createdAt"`
	UpdatedAt    time.Time              `json:"updatedAt"`
}

type Manager struct {
	filePath string

	mu       sync.RWMutex
	tasks    []*Task
	lastSeen time.Time
	worker   string
}

func NewManager(dataDir string) *Manager {
	_ = os.MkdirAll(dataDir, 0o755)
	m := &Manager{
		filePath: filepath.Join(dataDir, "pc_queue.json"),
	}
	m.loadFromDisk()
	return m
}

func (m *Manager) loadFromDisk() {
	b, err := os.ReadFile(m.filePath)
	if err != nil {
		return
	}
	var list []*Task
	if guard.DecodeState(m.filePath, b, &list) == nil {
		m.tasks = list
	}
}

func (m *Manager) saveLocked() {
	if err := guard.WriteJSON(m.filePath, m.tasks); err != nil {
		log.Printf("[ERROR] save queue %s: %v", m.filePath, err)
	}
}

func newTaskID() string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("pc-%d-%s", time.Now().Unix(), hex.EncodeToString(b[:]))
}

// cloneTask deep-copies a task so callers never share ImageStats or
// Chapters with the stored task (race with concurrent Report/List).
func cloneTask(t *Task) Task {
	cp := *t
	cp.ImageStats = t.ImageStats.Clone()
	cp.ChapterStats = t.ChapterStats.Clone()
	if t.Chapters != nil {
		cp.Chapters = append([]archiver.ChapterInput(nil), t.Chapters...)
	}
	return cp
}

func (m *Manager) Enqueue(req EnqueueRequest) (*Task, error) {
	link := strings.TrimSpace(req.BookLink)
	if link == "" {
		link = strings.TrimSpace(req.URL)
	}
	if link == "" {
		return nil, fmt.Errorf("缺少書籍網址（url 或 bookLink）")
	}
	name := strings.TrimSpace(req.BookName)
	if name == "" {
		name = link
	}
	fmtStr := strings.TrimSpace(strings.ToLower(req.Format))
	if fmtStr == "" {
		if req.ItemType == 0 {
			fmtStr = "cbz"
		} else {
			fmtStr = "epub"
		}
	}
	// If user posted a raw novel URL without itemType, default to novel (2) unless cbz
	itemType := req.ItemType
	if req.SourceID == 0 && fmtStr != "cbz" {
		itemType = 2
	}

	now := time.Now().UTC()
	t := &Task{
		ID:              newTaskID(),
		SourceID:        req.SourceID,
		ItemType:        itemType,
		Format:          fmtStr,
		BookName:        name,
		BookLink:        link,
		CoverURL:        strings.TrimSpace(req.CoverURL),
		Author:          strings.TrimSpace(req.Author),
		Chapters:        req.Chapters,
		StartFrom:       req.StartFrom,
		EndAt:           req.EndAt,
		Limit:           req.Limit,
		IncrementalOnly: req.IncrementalOnly,
		Status:          "pending",
		Total:           len(req.Chapters),
		Message:         "等待家用電腦接單下載...",
		CreatedAt:       now,
		UpdatedAt:       now,
	}

	m.mu.Lock()
	m.tasks = append(m.tasks, t)
	for len(m.tasks) > 60 {
		i := 0
		for i < len(m.tasks) && !terminal(m.tasks[i].Status) {
			i++
		}
		if i == len(m.tasks) {
			break
		}
		m.tasks = append(m.tasks[:i], m.tasks[i+1:]...)
		m.tasks[:len(m.tasks)+1][len(m.tasks)] = nil
	}
	m.saveLocked()
	cp := cloneTask(t)
	cp.Chapters = nil
	m.mu.Unlock()
	return &cp, nil
}

// ListSlim returns newest-first tasks WITHOUT bulky chapter arrays for lightweight UI polling.
func (m *Manager) ListSlim() []Task {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]Task, 0, len(m.tasks))
	for i := len(m.tasks) - 1; i >= 0; i-- {
		cp := cloneTask(m.tasks[i])
		cp.ClaimToken = ""
		cp.Chapters = nil
		out = append(out, cp)
	}
	return out
}

func (m *Manager) WorkerStatus() (online bool, workerName string, lastSeen time.Time) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	online = !m.lastSeen.IsZero() && time.Since(m.lastSeen) < 30*time.Second
	return online, m.worker, m.lastSeen
}

// ClaimNext marks heartbeat and atomically claims the oldest pending task (or auto-reclaims a stale
// running task whose worker went silent for >25 min, resuming right from task.Cursor!).
func (m *Manager) ClaimNext(workerName string) *Task {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UTC()
	m.lastSeen = now
	if strings.TrimSpace(workerName) != "" {
		m.worker = strings.TrimSpace(workerName)
	}
	for _, t := range m.tasks {
		isStaleRunning := t.Status == "running" && now.Sub(t.UpdatedAt) > 25*time.Minute
		if t.Status == "pending" || isStaleRunning {
			var token [16]byte
			rand.Read(token[:])
			t.ClaimToken = hex.EncodeToString(token[:])
			t.Attempt++
			t.Status = "running"
			t.WorkerName = m.worker
			if isStaleRunning && t.Cursor > 1 {
				t.Message = fmt.Sprintf("家用電腦重新接手，從第 %d 章自動斷點續傳...", t.Cursor)
			} else {
				t.Message = "家用電腦已接單，開始下載..."
			}
			t.UpdatedAt = now
			m.saveLocked()
			cp := cloneTask(t)
			return &cp
		}
	}
	return nil
}

var ErrConflict = errors.New("stale claim or task already finished")
var ErrStatus = errors.New("invalid report status")

func terminal(status string) bool {
	switch status {
	case "done", "error", "failed", "cancelled":
		return true
	}
	return false
}

type ReportStats struct {
	ClaimToken string
	Image      *archiver.ImageStats
	Chapter    *archiver.ChapterStats
}

func (m *Manager) Report(id, status string, done, total, cursor int, msg, errMsg, bookName string, imageStats ...*archiver.ImageStats) (*Task, error) {
	var rs ReportStats
	if len(imageStats) > 0 {
		rs.Image = imageStats[0]
	}
	return m.ReportWithStats(id, status, done, total, cursor, msg, errMsg, bookName, rs)
}

func (m *Manager) ReportWithStats(id, status string, done, total, cursor int, msg, errMsg, bookName string, rs ReportStats) (*Task, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UTC()
	if status != "running" && !terminal(status) {
		return nil, ErrStatus
	}
	for _, t := range m.tasks {
		if t.ID == id {
			if terminal(t.Status) || t.ClaimToken != rs.ClaimToken {
				return nil, ErrConflict
			}
			m.lastSeen = now
			t.Status = status
			if done >= 0 {
				t.Done = done
			}
			if total > 0 {
				t.Total = total
			}
			if cursor > 0 {
				t.Cursor = cursor
			}
			if msg != "" {
				t.Message = msg
			}
			t.Error = errMsg
			if bookName != "" {
				t.BookName = bookName
			}
			if rs.Image != nil && (rs.Image.Executed || t.ImageStats == nil || !t.ImageStats.Executed) {
				t.ImageStats = rs.Image.Clone()
			}
			if rs.Chapter != nil && (rs.Chapter.Executed || t.ChapterStats == nil || !t.ChapterStats.Executed) {
				t.ChapterStats = rs.Chapter.Clone()
			}
			t.UpdatedAt = now
			if terminal(t.Status) {
				// Release chapter slice once finished to keep disk file tiny
				t.Chapters = nil
			}
			m.saveLocked()
			cp := cloneTask(t)
			cp.Chapters = nil
			return &cp, nil
		}
	}
	return nil, fmt.Errorf("task not found: %s", id)
}

func (m *Manager) Delete(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, t := range m.tasks {
		if t.ID == id {
			m.tasks = append(m.tasks[:i], m.tasks[i+1:]...)
			m.saveLocked()
			return true
		}
	}
	return false
}
