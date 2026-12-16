package ops

import (
	"bytes"
	"cloud-reader/internal/guard"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"

	"cloud-reader/internal/config"
)

// Allowlisted user-data JSON files included in cloud backups.
// Strictly EXCLUDES .env, service-account.json, source_prefs.json (cookies), and data/tsnet/.
var backupAllowlist = []string{
	"favorites.json",
	"categories.json",
	"state.json",
	"sources_repos.json",
	"archive_history.json",
}

var backupAllowSet = map[string]bool{
	"favorites.json":       true,
	"categories.json":      true,
	"state.json":           true,
	"sources_repos.json":   true,
	"archive_history.json": true,
}

var validUserDataFiles = []string{"state.json", "favorites.json", "categories.json"}

var validUserFileRelRe = regexp.MustCompile(`^users/[a-zA-Z0-9_-]{6,36}/(state|favorites|categories)\.json$`)
var validUserDirNameRe = regexp.MustCompile(`^[a-zA-Z0-9_-]{6,36}$`)

type Snapshot struct {
	Version    string                     `json:"version"`
	AppVersion string                     `json:"appVersion"`
	ExportedAt time.Time                  `json:"exportedAt"`
	Files      map[string]json.RawMessage `json:"files"`
}

type BackupStatus struct {
	Configured    bool      `json:"configured"`
	IntervalHours int       `json:"intervalHours"`
	LastBackupAt  time.Time `json:"lastBackupAt,omitempty"`
	LastFileCount int       `json:"lastFileCount"`
	LastSizeKB    float64   `json:"lastSizeKB"`
	LastError     string    `json:"lastError,omitempty"`
}

type Manager struct {
	backupMu   sync.Mutex
	isBusyFn   func() bool
	cfg        *config.Config
	onRestore  func()
	httpClient *http.Client

	mu     sync.RWMutex
	bstat  BackupStatus
	stopCh chan struct{}
}

func NewManager(cfg *config.Config, onRestore func(), busy ...func() bool) *Manager {
	m := &Manager{
		cfg:        cfg,
		onRestore:  onRestore,
		httpClient: &http.Client{Timeout: 60 * time.Second},
		stopCh:     make(chan struct{}),
		bstat: BackupStatus{
			Configured:    cfg.GDriveUploadURL != "" && cfg.GDriveFolderID != "",
			IntervalHours: cfg.AutoBackupHours,
		},
	}
	if len(busy) > 0 {
		m.isBusyFn = busy[0]
	}
	if m.bstat.Configured && cfg.AutoBackupHours > 0 {
		go m.backupSchedulerLoop()
	}
	return m
}

func (m *Manager) Close() {
	select {
	case <-m.stopCh:
	default:
		close(m.stopCh)
	}
}

func (m *Manager) BackupStatus() BackupStatus {
	m.mu.RLock()
	defer m.mu.RUnlock()
	st := m.bstat
	st.Configured = m.cfg.GDriveUploadURL != "" && m.cfg.GDriveFolderID != ""
	return st
}

func (m *Manager) backupSchedulerLoop() {
	// Wait 10 minutes after boot before first periodic cloud backup
	select {
	case <-time.After(10 * time.Minute):
	case <-m.stopCh:
		return
	}

	hours := m.cfg.AutoBackupHours
	if hours <= 0 {
		hours = 24
	}
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		if err := m.BackupToDrive(ctx); err != nil {
			log.Printf("[Backup] 定時備份至 Google Drive 失敗: %v", err)
		} else {
			log.Printf("[Backup] ✅ 已自動備份收藏與閱讀進度至 Google Drive (_Backup/cloudreader-backup.json)")
		}
		cancel()

		select {
		case <-time.After(time.Duration(hours) * time.Hour):
		case <-m.stopCh:
			return
		}
	}
}

func (m *Manager) ExportSnapshot() ([]byte, int, error) {
	snap := Snapshot{
		Version:    "2.0",
		AppVersion: m.cfg.AppVersion,
		ExportedAt: time.Now().UTC(),
		Files:      make(map[string]json.RawMessage),
	}
	for _, name := range backupAllowlist {
		p := filepath.Join(m.cfg.DataDir, name)
		b, err := os.ReadFile(p)
		if err != nil || len(bytes.TrimSpace(b)) == 0 {
			continue
		}
		if !json.Valid(b) {
			continue
		}
		snap.Files[name] = json.RawMessage(b)
	}
	// Also include all per-user Cookie data files (data/users/<uid>/{state,favorites,categories}.json)
	usersDir := filepath.Join(m.cfg.DataDir, "users")
	if entries, err := os.ReadDir(usersDir); err == nil {
		for _, e := range entries {
			if !e.IsDir() || !validUserDirNameRe.MatchString(e.Name()) {
				continue
			}
			for _, fname := range validUserDataFiles {
				p := filepath.Join(usersDir, e.Name(), fname)
				b, err := os.ReadFile(p)
				if err != nil || len(bytes.TrimSpace(b)) == 0 || !json.Valid(b) {
					continue
				}
				snap.Files["users/"+e.Name()+"/"+fname] = json.RawMessage(b)
			}
		}
	}
	out, err := json.Marshal(snap)
	if err != nil {
		return nil, 0, err
	}
	return out, len(snap.Files), nil
}

func (m *Manager) RestoreSnapshot(data []byte) (int, error) {
	if len(data) == 0 || len(data) > 20<<20 {
		return 0, fmt.Errorf("備份檔大小無效")
	}
	var snap Snapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return 0, fmt.Errorf("無法解析備份 JSON: %w", err)
	}
	if len(snap.Files) > 500 {
		return 0, fmt.Errorf("too many files")
	}
	if len(snap.Files) == 0 {
		return 0, fmt.Errorf("備份檔內沒有可還原的資料")
	}

	if err := os.MkdirAll(m.cfg.DataDir, 0o755); err != nil {
		return 0, err
	}

	restored := 0
	for name, raw := range snap.Files {
		norm := filepath.ToSlash(name)
		isAllowed := backupAllowSet[norm] || validUserFileRelRe.MatchString(norm)
		if !isAllowed {
			continue
		}
		if !json.Valid(raw) {
			continue
		}
		dst := filepath.Join(m.cfg.DataDir, filepath.FromSlash(norm))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return restored, err
		}
		if err := guard.Write(dst, bytes.NewReader(raw)); err != nil {
			return restored, err
		}
		restored++
	}
	if restored == 0 {
		return 0, fmt.Errorf("備份檔內找不到有效的 CloudReader 資料檔案")
	}
	if m.onRestore != nil {
		m.onRestore()
	}
	return restored, nil
}

func (m *Manager) BackupToDrive(ctx context.Context) error {
	if !m.backupMu.TryLock() {
		return fmt.Errorf("backup running")
	}
	defer m.backupMu.Unlock()
	if m.isBusyFn != nil && m.isBusyFn() {
		return fmt.Errorf("archiver busy")
	}
	data, count, err := m.ExportSnapshot()
	if err != nil {
		return err
	}

	// Always save local snapshot copy too
	_ = os.WriteFile(filepath.Join(m.cfg.DataDir, "last-backup.json"), data, 0o644)

	if m.cfg.GDriveUploadURL == "" || m.cfg.GDriveFolderID == "" {
		return fmt.Errorf("尚未設定 GDRIVE_UPLOAD_URL 或 GDRIVE_FOLDER_ID")
	}

	payload, err := json.Marshal(map[string]any{
		"secret":   m.cfg.GDriveUploadSecret,
		"folderId": m.cfg.GDriveFolderID,
		"subPath":  "_Backup",
		"filename": "cloudreader-backup.json",
		"mimeType": "application/json",
	})
	if err != nil {
		return err
	}

	pr, pw := io.Pipe()
	defer pr.Close()
	prefix := append(payload[:len(payload)-1], `,"dataBase64":"`...)
	go func() {
		_, e := pw.Write(prefix)
		if e == nil {
			enc := base64.NewEncoder(base64.StdEncoding, pw)
			_, e = enc.Write(data)
			if e == nil {
				e = enc.Close()
			}
		}
		if e == nil {
			_, e = io.WriteString(pw, `"}`)
		}
		pw.CloseWithError(e)
	}()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.cfg.GDriveUploadURL, pr)
	if err != nil {
		return err
	}
	req.ContentLength = int64(len(prefix) + base64.StdEncoding.EncodedLen(len(data)) + 2)
	req.Header.Set("Content-Type", "application/json")
	resp, err := m.httpClient.Do(req)
	if err != nil {
		m.recordBackupErr(err.Error())
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != http.StatusOK {
		msg := fmt.Sprintf("Apps Script HTTP %d: %s", resp.StatusCode, string(body))
		m.recordBackupErr(msg)
		return fmt.Errorf("%s", msg)
	}
	var out struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(body, &out); err != nil || !out.OK {
		msg := fmt.Sprintf("Apps Script 備份回傳錯誤: %s", string(body))
		m.recordBackupErr(msg)
		return fmt.Errorf("%s", msg)
	}

	m.mu.Lock()
	m.bstat.LastBackupAt = time.Now().UTC()
	m.bstat.LastFileCount = count
	m.bstat.LastSizeKB = float64(len(data)) / 1024.0
	m.bstat.LastError = ""
	m.mu.Unlock()
	return nil
}

func (m *Manager) recordBackupErr(msg string) {
	m.mu.Lock()
	m.bstat.LastError = msg
	m.mu.Unlock()
}
