package server

import (
	"cloud-reader/internal/ops"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"cloud-reader/internal/archiver"
	"cloud-reader/internal/sources"
)

func (s *Server) handleImgProxy(w http.ResponseWriter, r *http.Request) {
	if s.sources == nil {
		writeJSON(w, 503, map[string]string{"error": "sources unavailable"})
		return
	}
	s.sources.ProxyImage(w, r)
}

func (s *Server) handleSourcesList(w http.ResponseWriter, r *http.Request) {
	if s.sources == nil {
		writeJSON(w, 503, map[string]string{"error": "sources unavailable"})
		return
	}
	uid := s.ensureUserID(w, r)
	writeJSON(w, http.StatusOK, map[string]any{
		"userId":       uid,
		"sources":      s.sources.ListSources(),
		"repos":        s.sources.GetRepoURLs(),
		"favorites":    s.sources.ListUserFavorites(uid),
		"categories":   s.sources.GetUserCategories(uid),
		"runnerActive": s.sources.RunnerActive(),
	})
}

func (s *Server) handleSourcesRefresh(w http.ResponseWriter, r *http.Request) {
	if s.sources == nil {
		writeJSON(w, 503, map[string]string{"error": "sources unavailable"})
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	n, err := s.sources.RefreshCatalog(ctx)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "count": n, "sources": s.sources.ListSources()})
}

func (s *Server) handleSourcesRepos(w http.ResponseWriter, r *http.Request) {
	if s.sources == nil {
		writeJSON(w, 503, map[string]string{"error": "sources unavailable"})
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Repos []string `json:"repos"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 32768)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}
	if err := s.sources.SetRepoURLs(req.Repos); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	n, err := s.sources.RefreshCatalog(ctx)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "count": n, "repos": s.sources.GetRepoURLs(), "sources": s.sources.ListSources()})
}

func (s *Server) handleFavorites(w http.ResponseWriter, r *http.Request) {
	if s.sources == nil {
		writeJSON(w, 503, map[string]string{"error": "sources unavailable"})
		return
	}
	uid := s.ensureUserID(w, r)
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]any{
			"userId":     uid,
			"favorites":  s.sources.ListUserFavorites(uid),
			"categories": s.sources.GetUserCategories(uid),
		})
	case http.MethodPost, http.MethodPatch:
		var fav sources.Favorite
		if err := json.NewDecoder(io.LimitReader(r.Body, 16384)).Decode(&fav); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
			return
		}
		if err := s.sources.SaveUserFavorite(uid, fav); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "userId": uid, "favorites": s.sources.ListUserFavorites(uid)})
	case http.MethodDelete:
		key := r.URL.Query().Get("key")
		if key == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "missing key"})
			return
		}
		if err := s.sources.DeleteUserFavorite(uid, key); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "userId": uid, "favorites": s.sources.ListUserFavorites(uid)})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleCategories(w http.ResponseWriter, r *http.Request) {
	if s.sources == nil {
		writeJSON(w, 503, map[string]string{"error": "sources unavailable"})
		return
	}
	uid := s.ensureUserID(w, r)
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]any{"userId": uid, "categories": s.sources.GetUserCategories(uid)})
	case http.MethodPost:
		var req struct {
			Categories []string `json:"categories"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 16384)).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
			return
		}
		if err := s.sources.SaveUserCategories(uid, req.Categories); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "userId": uid, "categories": s.sources.GetUserCategories(uid)})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleSourceSubroutes(w http.ResponseWriter, r *http.Request) {
	if s.sources == nil {
		writeJSON(w, 503, map[string]string{"error": "sources unavailable"})
		return
	}
	// Path: /api/sources/{id}/{action}
	rest := strings.TrimPrefix(r.URL.Path, "/api/sources/")
	slash := strings.IndexByte(rest, '/')
	if slash <= 0 {
		http.NotFound(w, r)
		return
	}
	sid, err := strconv.ParseInt(rest[:slash], 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid source id"})
		return
	}
	action := rest[slash+1:]

	mode := r.URL.Query().Get("mode")
	if mode == "" {
		mode = "popular"
	}
	if action == "browse" && mode != "popular" && mode != "latest" && mode != "search" {
		writeJSON(w, 400, map[string]string{"error": "invalid browse mode"})
		return
	}
	src, ok := s.sources.GetSource(sid)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "source not found"})
		return
	}
	timeout := 35 * time.Second
	if action == "pages" {
		timeout = 65 * time.Second
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()

	switch action {
	case "browse":
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		if page < 1 {
			page = 1
		}
		q := strings.TrimSpace(r.URL.Query().Get("q"))
		rpcAction := mode
		params := map[string]any{"page": page}
		if mode == "search" {
			params["query"] = q
		}
		raw, err := s.sources.Call(ctx, sid, rpcAction, params)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write(raw)

	case "detail":
		link := r.URL.Query().Get("url")
		if link == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "missing url"})
			return
		}
		raw, err := s.sources.Call(ctx, sid, "detail", map[string]any{"url": link})
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write(raw)

	case "pages":
		chURL := r.URL.Query().Get("url")
		if chURL == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "missing url"})
			return
		}
		raw, err := s.sources.Call(ctx, sid, "pages", map[string]any{"url": chURL})
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
			return
		}
		var pages []struct {
			Index   int               `json:"index"`
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
		}
		if err := json.Unmarshal(raw, &pages); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		type proxiedPage struct {
			Index    int    `json:"index"`
			ProxyURL string `json:"proxyUrl"`
			Strips   int    `json:"strips,omitempty"`
		}
		out := make([]proxiedPage, 0, len(pages))
		for i, p := range pages {
			if p.URL == "" {
				continue
			}
			rawURL := p.URL
			strips := 0
			if hashIdx := strings.Index(rawURL, "#mgy-strips="); hashIdx >= 0 {
				if n, err := strconv.Atoi(strings.TrimSpace(rawURL[hashIdx+len("#mgy-strips="):])); err == nil && n > 1 {
					strips = n
				}
				rawURL = rawURL[:hashIdx]
			}
			ref := headerCI(p.Headers, "referer")
			if ref == "" {
				ref = src.BaseURL + "/"
			}
			ua := headerCI(p.Headers, "user-agent")
			q := url.Values{}
			q.Set("url", rawURL)
			q.Set("sourceId", strconv.FormatInt(sid, 10))
			if ref != "" {
				q.Set("referer", ref)
			}
			if ua != "" {
				q.Set("ua", ua)
			}
			out = append(out, proxiedPage{
				Index:    i,
				ProxyURL: "/api/img-proxy?" + q.Encode(),
				Strips:   strips,
			})
		}
		writeJSON(w, http.StatusOK, map[string]any{"pages": out})

	case "chapter-html":
		chURL := r.URL.Query().Get("url")
		chName := r.URL.Query().Get("name")
		if chURL == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "missing url"})
			return
		}
		raw, err := s.sources.Call(ctx, sid, "chapterHtml", map[string]any{"url": chURL, "name": chName})
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
			return
		}
		var res struct {
			HTML    string            `json:"html"`
			Headers map[string]string `json:"headers"`
		}
		if err := json.Unmarshal(raw, &res); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		rewritten := sources.RewriteNovelHTML(res.HTML, sid, chURL, src.BaseURL)
		writeJSON(w, http.StatusOK, map[string]any{"html": rewritten})

	case "prefs":
		if r.Method == http.MethodPost {
			var updates map[string]any
			if err := json.NewDecoder(io.LimitReader(r.Body, 32768)).Decode(&updates); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
				return
			}
			if err := s.sources.SavePrefs(sid, updates); err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "saved": s.sources.GetPrefs(sid)})
			return
		}
		defsRaw, err := s.sources.Call(ctx, sid, "prefs", map[string]any{})
		if err != nil {
			// Return saved prefs even if plugin has no prefs
			writeJSON(w, http.StatusOK, map[string]any{
				"source":      src,
				"definitions": []any{},
				"saved":       s.sources.GetPrefs(sid),
			})
			return
		}
		var defs any
		_ = json.Unmarshal(defsRaw, &defs)
		writeJSON(w, http.StatusOK, map[string]any{
			"source":      src,
			"definitions": defs,
			"saved":       s.sources.GetPrefs(sid),
		})

	default:
		http.NotFound(w, r)
	}
}

func headerCI(m map[string]string, name string) string {
	for k, v := range m {
		if strings.EqualFold(k, name) {
			return v
		}
	}
	return ""
}

func (s *Server) handleArchiveStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.archiver == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "archiver not initialized"})
		return
	}
	var req archiver.StartRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}
	job, err := s.archiver.Start(req)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "job": job})
}

func (s *Server) handleArchiveJobs(w http.ResponseWriter, r *http.Request) {
	if s.archiver == nil {
		writeJSON(w, http.StatusOK, map[string]any{"jobs": []any{}, "uploadReady": false})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"jobs":        s.archiver.ListJobs(),
		"uploadReady": s.archiver.UploadConfigured(),
	})
}

func (s *Server) handleArchiveHistory(w http.ResponseWriter, r *http.Request) {
	if s.archiver == nil {
		writeJSON(w, http.StatusOK, map[string]any{"count": 0, "archivedUrls": map[string]bool{}})
		return
	}
	key := strings.TrimSpace(r.URL.Query().Get("key"))
	if key == "" {
		sid, _ := strconv.ParseInt(r.URL.Query().Get("sourceId"), 10, 64)
		key = archiver.MakeBookKey(sid, r.URL.Query().Get("bookLink"), r.URL.Query().Get("bookName"))
	}
	writeJSON(w, http.StatusOK, s.archiver.GetHistory(key))
}

func (s *Server) handleFavoriteSeen(w http.ResponseWriter, r *http.Request) {
	if s.sources == nil {
		writeJSON(w, 503, map[string]string{"error": "sources unavailable"})
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	uid := s.ensureUserID(w, r)
	var req struct {
		Key           string `json:"key"`
		TotalChapters int    `json:"totalChapters"`
		LatestChapter string `json:"latestChapter"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}
	if req.Key == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "missing key"})
		return
	}
	if err := s.sources.MarkUserFavoriteSeen(uid, req.Key, req.TotalChapters, req.LatestChapter); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "userId": uid, "favorites": s.sources.ListUserFavorites(uid)})
}

func (s *Server) handleUpdatesStatus(w http.ResponseWriter, r *http.Request) {
	if s.updater == nil {
		writeJSON(w, http.StatusOK, map[string]any{"running": false})
		return
	}
	writeJSON(w, http.StatusOK, s.updater.Status())
}

func (s *Server) handleUpdatesCheck(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.updater == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "update checker not initialized"})
		return
	}
	uid := s.ensureUserID(w, r)
	var req struct {
		Category string `json:"category"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req)
	started := s.updater.TriggerForUser(uid, req.Category)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"started": started,
		"status":  s.updater.Status(),
	})
}

func (s *Server) handleUpdatesConfig(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.updater == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "update checker not initialized"})
		return
	}
	var req struct {
		AutoEnabled bool `json:"autoEnabled"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}
	s.updater.SetAutoEnabled(req.AutoEnabled)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": s.updater.Status()})
}

func (s *Server) handleBackupStatus(w http.ResponseWriter, r *http.Request) {
	if s.ops == nil {
		writeJSON(w, http.StatusOK, map[string]any{"configured": false})
		return
	}
	writeJSON(w, http.StatusOK, s.ops.BackupStatus())
}

func (s *Server) handleBackupNow(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.ops == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "ops manager not initialized"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	if err := s.ops.BackupToDrive(ctx); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error(), "status": s.ops.BackupStatus()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": s.ops.BackupStatus()})
}

func (s *Server) handleBackupDownload(w http.ResponseWriter, r *http.Request) {
	if s.ops == nil {
		http.Error(w, "ops not initialized", http.StatusServiceUnavailable)
		return
	}
	data, _, err := s.ops.ExportSnapshot()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	fname := fmt.Sprintf("cloudreader-backup-%s.json", time.Now().Format("20060102-1504"))
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, fname))
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(data)
}

func (s *Server) handleBackupRestore(w http.ResponseWriter, r *http.Request) {
	if s.sources == nil {
		writeJSON(w, 503, map[string]string{"error": "sources unavailable"})
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.ops == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "ops not initialized"})
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, ops.MaxBackupBytes))
	if err != nil {
		var limit *http.MaxBytesError
		if errors.As(err, &limit) {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": ops.ErrBackupTooLarge.Error()})
			return
		}
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	count, err := s.ops.RestoreSnapshot(body)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	uid := s.ensureUserID(w, r)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":            true,
		"restoredFiles": count,
		"favorites":     s.sources.ListUserFavorites(uid),
		"categories":    s.sources.GetUserCategories(uid),
	})
}
