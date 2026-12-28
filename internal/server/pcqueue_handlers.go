package server

import (
	"cloud-reader/internal/archiver"
	"context"
	"crypto/subtle"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"cloud-reader/internal/pcqueue"
)

type verifiedWorkerKey struct{}

func workerSecretFromHeader(r *http.Request) string {
	if got := strings.TrimSpace(r.Header.Get("X-Worker-Secret")); got != "" {
		return got
	}
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if strings.HasPrefix(strings.ToLower(auth), "bearer ") {
		return strings.TrimSpace(auth[7:])
	}
	return ""
}

func (s *Server) hasValidWorkerSecret(r *http.Request) bool {
	want := strings.TrimSpace(s.cfg.PCWorkerSecret)
	return want != "" && subtle.ConstantTimeCompare([]byte(workerSecretFromHeader(r)), []byte(want)) == 1
}

func (s *Server) workerAuthStatus(r *http.Request) int {
	if s.isAuthed(r) || r.Context().Value(verifiedWorkerKey{}) == true {
		return http.StatusOK
	}
	if strings.TrimSpace(s.cfg.PCWorkerSecret) == "" || workerSecretFromHeader(r) == "" {
		return http.StatusUnauthorized
	}
	return checkCredential(r, &s.workerMu, &s.workerFailures, func() bool { return s.hasValidWorkerSecret(r) })
}

func (s *Server) requireAuthOrWorker(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if status := s.workerAuthStatus(r); status != http.StatusOK {
			writeJSON(w, status, map[string]string{"error": http.StatusText(status)})
			return
		}
		next(w, r)
	}
}

func (s *Server) handlePCQueueEnqueue(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.pcQueue == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "pc queue not initialized"})
		return
	}
	var req pcqueue.EnqueueRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}
	task, err := s.pcQueue.Enqueue(req)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	online, workerName, _ := s.pcQueue.WorkerStatus()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"task":         task,
		"workerOnline": online,
		"workerName":   workerName,
	})
}

func (s *Server) handlePCQueueList(w http.ResponseWriter, r *http.Request) {
	if s.pcQueue == nil {
		writeJSON(w, http.StatusOK, map[string]any{"workerOnline": false, "tasks": []any{}})
		return
	}
	online, workerName, lastSeen := s.pcQueue.WorkerStatus()
	writeJSON(w, http.StatusOK, map[string]any{
		"workerOnline": online,
		"workerName":   workerName,
		"lastSeen":     lastSeen,
		"tasks":        s.pcQueue.ListSlim(),
	})
}

func (s *Server) handlePCQueueClaim(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.pcQueue == nil {
		writeJSON(w, http.StatusOK, map[string]any{"task": nil})
		return
	}
	var req struct {
		WorkerName string `json:"workerName"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req)
	task := s.pcQueue.ClaimNext(req.WorkerName)
	writeJSON(w, http.StatusOK, map[string]any{"task": task})
}

func (s *Server) handlePCQueueReport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.pcQueue == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "pc queue not initialized"})
		return
	}
	var req struct {
		ID           string                 `json:"id"`
		ClaimToken   string                 `json:"claimToken"`
		Status       string                 `json:"status"`
		Done         int                    `json:"done"`
		Total        int                    `json:"total"`
		Cursor       int                    `json:"cursor"`
		Message      string                 `json:"message"`
		Error        string                 `json:"error"`
		BookName     string                 `json:"bookName"`
		ImageStats   *archiver.ImageStats   `json:"imageStats,omitempty"`
		ChapterStats *archiver.ChapterStats `json:"chapterStats,omitempty"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 32768)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}
	task, err := s.pcQueue.ReportWithStats(req.ID, req.Status, req.Done, req.Total, req.Cursor, req.Message, req.Error, req.BookName, pcqueue.ReportStats{ClaimToken: req.ClaimToken, Image: req.ImageStats, Chapter: req.ChapterStats})
	if err != nil {
		code := http.StatusNotFound
		switch err {
		case pcqueue.ErrConflict:
			code = http.StatusConflict
		case pcqueue.ErrStatus:
			code = http.StatusBadRequest
		}
		writeJSON(w, code, map[string]any{"error": err.Error()})
		return
	}
	// When PC finishes uploading to Google Drive, automatically rescan Drive so iPhone sees the book immediately!
	if req.Status == "done" && s.bgCtx.Err() == nil {
		go func() {
			ctx, cancel := context.WithTimeout(s.bgCtx, 2*time.Minute)
			defer cancel()
			_, _ = s.ScanLibrary(ctx)
		}()
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "task": task})
}

func (s *Server) handlePCQueueDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete && r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.pcQueue == nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false})
		return
	}
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	ok := s.pcQueue.Delete(id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": ok})
}

// handlePCQueueShortcut accepts ultra-simple iOS Shortcuts Share-Sheet requests (JSON, form, or query params).
// GET is permitted ONLY when explicitly authenticated with the worker secret to block cookie-only GET CSRF.
func (s *Server) handlePCQueueShortcut(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost && !(r.Method == http.MethodGet && s.hasValidWorkerSecret(r)) {
		w.Header().Set("Allow", "POST")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "POST required unless authenticated with worker secret"})
		return
	}
	if s.pcQueue == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "pc queue not initialized"})
		return
	}
	var req pcqueue.EnqueueRequest
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if r.Method == http.MethodPost && strings.Contains(ct, "application/json") {
		_ = json.NewDecoder(io.LimitReader(r.Body, 65536)).Decode(&req)
	} else {
		_ = r.ParseForm()
		req.URL = strings.TrimSpace(r.FormValue("url"))
		req.Format = strings.TrimSpace(r.FormValue("format"))
		req.BookName = strings.TrimSpace(r.FormValue("bookName"))
	}
	if req.URL == "" && req.BookLink == "" {
		req.URL = strings.TrimSpace(r.URL.Query().Get("url"))
	}
	if req.Format == "" {
		req.Format = strings.TrimSpace(r.URL.Query().Get("format"))
	}
	task, err := s.pcQueue.Enqueue(req)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	online, _, _ := s.pcQueue.WorkerStatus()
	statusText := "已排進家用電腦佇列（開機即自動下載）"
	if online {
		statusText = "家裡電腦已在線上，5 秒內開始下載！"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"message":      "✅ " + statusText,
		"taskId":       task.ID,
		"url":          task.BookLink,
		"format":       task.Format,
		"workerOnline": online,
	})
}

// handlePCQueueSourcePrefs lets the PC worker pull all cloud-saved
// source prefs (cookie/UA and plugin settings) so its local engine
// behaves like the cloud one.
// Worker-secret (or logged-in) auth only; values are never logged.
func (s *Server) handlePCQueueSourcePrefs(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	prefs := map[string]map[string]any{}
	if s.sources != nil {
		prefs = s.sources.AllPrefs()
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "prefs": prefs})
}
