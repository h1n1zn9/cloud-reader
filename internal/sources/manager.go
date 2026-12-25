package sources

import (
	"bufio"
	"bytes"
	"cloud-reader/internal/guard"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var DefaultRepoURLs = []string{
	"https://raw.githubusercontent.com/thomaslou0202/Mangayomi-Plugins/main/index.json",
	"https://raw.githubusercontent.com/thomaslou0202/Mangayomi-Plugins/main/novel_index.json",
}

type SourceMeta struct {
	ID                 int64  `json:"id"`
	Name               string `json:"name"`
	Lang               string `json:"lang"`
	BaseURL            string `json:"baseUrl"`
	APIURL             string `json:"apiUrl,omitempty"`
	IconURL            string `json:"iconUrl,omitempty"`
	ItemType           int    `json:"itemType"`           // 0=manga, 1=anime, 2=novel
	SourceCodeLanguage int    `json:"sourceCodeLanguage"` // 0=dart, 1=js
	SourceCodeURL      string `json:"sourceCodeUrl"`
	Version            string `json:"version"`
	HasCloudflare      bool   `json:"hasCloudflare"`
	IsNsfw             bool   `json:"isNsfw"`
	Notes              string `json:"notes,omitempty"`
	RepoURL            string `json:"repoUrl,omitempty"`
}

type Favorite struct {
	Key              string    `json:"key"`                  // "online:<sourceId>:<link>" or "<sourceId>:<link>" or "drive:<bookId>"
	Kind             string    `json:"kind,omitempty"`       // "online" (default) | "drive"
	BookID           string    `json:"bookId,omitempty"`     // populated when kind=="drive"
	SourceID         int64     `json:"sourceId,omitempty"`   // populated when kind=="online"
	SourceName       string    `json:"sourceName,omitempty"` // e.g. "嗶哩輕小說" or "Google Drive"
	ItemType         int       `json:"itemType"`             // 0=manga, 2=novel
	Name             string    `json:"name"`
	Link             string    `json:"link,omitempty"`
	ImageURL         string    `json:"imageUrl,omitempty"`
	Categories       []string  `json:"categories,omitempty"`
	Pinned           bool      `json:"pinned,omitempty"`
	Rating           int       `json:"rating,omitempty"`
	Note             string    `json:"note,omitempty"`
	TotalChapters    int       `json:"totalChapters,omitempty"`    // latest known chapter count
	LastSeenChapters int       `json:"lastSeenChapters,omitempty"` // chapter count last opened/acknowledged by user
	UnreadCount      int       `json:"unreadCount,omitempty"`      // max(0, TotalChapters - LastSeenChapters)
	LatestChapter    string    `json:"latestChapter,omitempty"`    // latest chapter title
	LastCheckedAt    time.Time `json:"lastCheckedAt,omitempty"`
	AddedAt          time.Time `json:"addedAt"`
}

var DefaultCategories = []string{"追更中", "待看清單", "已看完"}

var validUserIDRe = regexp.MustCompile(`^[a-zA-Z0-9_-]{6,36}$`)

var writeJSONTmpSeq atomic.Int64

type userShelf struct {
	favorites  map[string]Favorite
	categories []string
}

type Manager struct {
	dataDir    string
	runnerPath string
	httpClient *http.Client

	mu            sync.RWMutex
	repoURLs      []string
	sources       []SourceMeta
	sourceMap     map[int64]SourceMeta
	prefs         map[string]map[string]any // key = strconv.FormatInt(sourceID, 10)
	favorites     map[string]Favorite       // legacy global favorites (data/favorites.json)
	categories    []string                  // legacy global categories (data/categories.json)
	hasLegacyCats bool
	userShelves   map[string]*userShelf // bounded per-user cache (data/users/<uid>/)

	// On-demand Node.js runner subprocess (auto-exits after 90s idle -> 0 MB RAM!)
	procMu        sync.Mutex
	cmd           *exec.Cmd
	stdin         io.WriteCloser
	pending       map[int64]chan runnerResp
	loadedPlugins map[string]bool // tracks source.id:version already compiled in current runner process
	nextReqID     atomic.Int64
	idleTimer     *time.Timer
	exited        chan struct{}
	active        atomic.Bool

	// Short-term bounded LRU cache (5 min, max 30 entries) + singleflight for browse/detail
	cacheMu    sync.Mutex
	respCache  map[string]cachedResponse
	cacheOrder []string
	callFlight map[string]*rpcFlightCall
}

type rpcFlightCall struct {
	done chan struct{}
	data json.RawMessage
	err  error
}

type cachedResponse struct {
	data      json.RawMessage
	expiresAt time.Time
}

type runnerResp struct {
	ID    int64           `json:"id"`
	OK    bool            `json:"ok"`
	Error string          `json:"error,omitempty"`
	Data  json.RawMessage `json:"data,omitempty"`
	Prefs map[string]any  `json:"prefs,omitempty"`
}

func NewManager(dataDir, runnerPath string) (*Manager, error) {
	if err := os.MkdirAll(filepath.Join(dataDir, "plugins"), 0o755); err != nil {
		return nil, err
	}
	m := &Manager{
		dataDir:    dataDir,
		runnerPath: runnerPath,
		httpClient: &http.Client{
			Timeout: 25 * time.Second,
			Transport: &http.Transport{
				MaxIdleConns:        32,
				MaxIdleConnsPerHost: 16,
				IdleConnTimeout:     60 * time.Second,
				ForceAttemptHTTP2:   true,
			},
		},
		repoURLs:      append([]string(nil), DefaultRepoURLs...),
		sourceMap:     make(map[int64]SourceMeta),
		prefs:         make(map[string]map[string]any),
		favorites:     make(map[string]Favorite),
		categories:    append([]string(nil), DefaultCategories...),
		userShelves:   make(map[string]*userShelf),
		pending:       make(map[int64]chan runnerResp),
		loadedPlugins: make(map[string]bool),
		respCache:     make(map[string]cachedResponse),
		callFlight:    make(map[string]*rpcFlightCall),
	}
	m.loadFromDisk()
	return m, nil
}

// ReloadUserData reloads favorites, categories, and repos from disk after a backup restore.
func (m *Manager) ReloadUserData() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if b, err := os.ReadFile(filepath.Join(m.dataDir, "sources_repos.json")); err == nil {
		var repos []string
		if json.Unmarshal(b, &repos) == nil && len(repos) > 0 {
			m.repoURLs = repos
		}
	}
	if b, err := os.ReadFile(filepath.Join(m.dataDir, "favorites.json")); err == nil {
		var favs map[string]Favorite
		if json.Unmarshal(b, &favs) == nil && favs != nil {
			for k, f := range favs {
				if f.Kind == "" {
					f.Kind = "online"
				}
				favs[k] = f
			}
			m.favorites = favs
		}
	}
	if b, err := os.ReadFile(filepath.Join(m.dataDir, "categories.json")); err == nil {
		var cats []string
		if json.Unmarshal(b, &cats) == nil && len(cats) > 0 {
			m.categories = cats
			m.hasLegacyCats = true
		}
	}
	// Clear per-user shelf cache so next read reloads restored per-user files from disk
	m.userShelves = make(map[string]*userShelf)
}

func (m *Manager) RunnerActive() bool {
	return m.active.Load()
}

func (m *Manager) loadFromDisk() {
	if b, err := os.ReadFile(filepath.Join(m.dataDir, "sources_repos.json")); err == nil {
		var repos []string
		if json.Unmarshal(b, &repos) == nil && len(repos) > 0 {
			m.repoURLs = repos
		}
	}
	if b, err := os.ReadFile(filepath.Join(m.dataDir, "sources_catalog.json")); err == nil {
		var list []SourceMeta
		if json.Unmarshal(b, &list) == nil {
			m.sources = list
			for _, s := range list {
				m.sourceMap[s.ID] = s
			}
		}
	}
	m.ensureBuiltinsLocked()
	if b, err := os.ReadFile(filepath.Join(m.dataDir, "source_prefs.json")); err == nil {
		var p map[string]map[string]any
		if json.Unmarshal(b, &p) == nil && p != nil {
			m.prefs = p
		}
	}
	if b, err := os.ReadFile(filepath.Join(m.dataDir, "favorites.json")); err == nil {
		var favs map[string]Favorite
		if json.Unmarshal(b, &favs) == nil && favs != nil {
			for k, f := range favs {
				if f.Kind == "" {
					f.Kind = "online"
				}
				favs[k] = f
			}
			m.favorites = favs
		}
	}
	if b, err := os.ReadFile(filepath.Join(m.dataDir, "categories.json")); err == nil {
		var cats []string
		if json.Unmarshal(b, &cats) == nil && len(cats) > 0 {
			m.categories = cats
			m.hasLegacyCats = true
		}
	}
}

func writeJSONFile(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp." + strconv.FormatInt(writeJSONTmpSeq.Add(1), 10)
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func (m *Manager) GetRepoURLs() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]string, len(m.repoURLs))
	copy(out, m.repoURLs)
	return out
}

func (m *Manager) SetRepoURLs(urls []string) error {
	var clean []string
	seen := make(map[string]bool)
	for _, u := range urls {
		u = strings.TrimSpace(u)
		if u == "" || seen[u] {
			continue
		}
		if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
			continue
		}
		seen[u] = true
		clean = append(clean, u)
	}
	if len(clean) == 0 {
		clean = append([]string(nil), DefaultRepoURLs...)
	}
	m.mu.Lock()
	m.repoURLs = clean
	defer guard.Lock(filepath.Join(m.dataDir, "sources_repos.json"))()
	m.mu.Unlock()
	return writeJSONFile(filepath.Join(m.dataDir, "sources_repos.json"), clean)
}

func (m *Manager) ListSources() []SourceMeta {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]SourceMeta, len(m.sources))
	copy(out, m.sources)
	return out
}

func (m *Manager) GetSource(id int64) (SourceMeta, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.sourceMap[id]
	return s, ok
}

func (m *Manager) RefreshCatalog(ctx context.Context) (int, error) {
	repos := m.GetRepoURLs()
	success := false
	var merged []SourceMeta
	seen := make(map[int64]bool)

	for _, repoURL := range repos {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, repoURL, nil)
		if err != nil {
			continue
		}
		resp, err := m.httpClient.Do(req)
		if err != nil {
			continue
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, 10<<20))
		resp.Body.Close()
		if err != nil {
			continue
		}
		if resp.StatusCode != http.StatusOK {
			continue
		}

		var items []SourceMeta
		if err := json.Unmarshal(body, &items); err != nil {
			continue
		}
		success = true
		for _, it := range items {
			// Support JS plugins (sourceCodeLanguage == 1) for manga (0) and novel (2)
			if it.SourceCodeLanguage != 1 || (it.ItemType != 0 && it.ItemType != 2) || it.SourceCodeURL == "" {
				continue
			}
			if seen[it.ID] {
				continue
			}
			seen[it.ID] = true
			it.RepoURL = repoURL
			merged = append(merged, it)
		}
	}

	if !success && len(repos) > 0 {
		return 0, errors.New("all repositories failed")
	}
	for _, b := range builtinSources {
		if !seen[b.ID] {
			seen[b.ID] = true
			merged = append(merged, b)
		}
	}

	m.mu.Lock()
	m.sources = merged
	m.sourceMap = make(map[int64]SourceMeta, len(merged))
	for _, s := range merged {
		m.sourceMap[s.ID] = s
	}
	defer guard.Lock(filepath.Join(m.dataDir, "sources_catalog.json"))()
	m.mu.Unlock()

	if err := writeJSONFile(filepath.Join(m.dataDir, "sources_catalog.json"), merged); err != nil {
		return 0, err
	}
	return len(merged), nil
}

func (m *Manager) ensureBuiltinsLocked() {
	for _, b := range builtinSources {
		if _, ok := m.sourceMap[b.ID]; !ok {
			m.sources = append(m.sources, b)
			m.sourceMap[b.ID] = b
		}
	}
}

func (m *Manager) getPluginCode(ctx context.Context, src SourceMeta, forceRefresh bool) (string, error) {
	if code, ok := builtinPluginCode(src.SourceCodeURL); ok {
		return code, nil
	}
	safeVer := strings.Map(func(r rune) rune {
		if (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r == '.' || r == '-' {
			return r
		}
		return '_'
	}, src.Version)
	cacheFile := filepath.Join(m.dataDir, "plugins", fmt.Sprintf("%d_%s.js", src.ID, safeVer))
	if !forceRefresh {
		if b, err := os.ReadFile(cacheFile); err == nil && len(b) > 0 {
			return string(b), nil
		}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, src.SourceCodeURL, nil)
	if err != nil {
		return "", err
	}
	resp, err := m.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("download plugin %s: %w", src.Name, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download plugin %s: HTTP %d", src.Name, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return "", err
	}
	_ = guard.Write(cacheFile, bytes.NewReader(body))
	return string(body), nil
}

// --- Preferences & Favorites ---

func (m *Manager) GetPrefs(sourceID int64) map[string]any {
	key := strconv.FormatInt(sourceID, 10)
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make(map[string]any)
	for k, v := range m.prefs[key] {
		out[k] = v
	}
	return out
}

// AllPrefs returns a deep copy of every stored pref per source, for
// syncing cloud-saved settings to the PC worker's local engine. This
// includes _cookie/_userAgent and plugin prefs such as the reading-mode
// selection; syncing only the credential pair left plugin prefs (e.g.
// mobile-page vs desktop entry) stuck at the local engine's old value.
// Sources are returned even when all values are empty so a cleared
// setting propagates instead of leaving a stale local copy.
func (m *Manager) AllPrefs() map[string]map[string]any {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make(map[string]map[string]any, len(m.prefs))
	for sid, pm := range m.prefs {
		cp := make(map[string]any, len(pm))
		for k, v := range pm {
			cp[k] = clonePrefValue(v)
		}
		out[sid] = cp
	}
	return out
}

func clonePrefValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		cp := make(map[string]any, len(t))
		for k, inner := range t {
			cp[k] = clonePrefValue(inner)
		}
		return cp
	case []any:
		cp := make([]any, len(t))
		for i, inner := range t {
			cp[i] = clonePrefValue(inner)
		}
		return cp
	default:
		return v
	}
}

func (m *Manager) SavePrefs(sourceID int64, updates map[string]any) error {
	key := strconv.FormatInt(sourceID, 10)
	m.mu.Lock()
	if m.prefs[key] == nil {
		m.prefs[key] = make(map[string]any)
	}
	for k, v := range updates {
		m.prefs[key][k] = v
	}
	copyAll := make(map[string]map[string]any, len(m.prefs))
	for sid, pm := range m.prefs {
		inner := make(map[string]any, len(pm))
		for k, v := range pm {
			inner[k] = v
		}
		copyAll[sid] = inner
	}
	defer guard.Lock(filepath.Join(m.dataDir, "source_prefs.json"))()
	m.mu.Unlock()
	return writeJSONFile(filepath.Join(m.dataDir, "source_prefs.json"), copyAll)
}

func cloneFavorite(f Favorite) Favorite {
	if len(f.Categories) > 0 {
		cats := make([]string, len(f.Categories))
		copy(cats, f.Categories)
		f.Categories = cats
	}
	return f
}

func cloneFavoriteMap(src map[string]Favorite) map[string]Favorite {
	out := make(map[string]Favorite, len(src))
	for k, v := range src {
		out[k] = cloneFavorite(v)
	}
	return out
}

func cleanCategories(cats []string) []string {
	var clean []string
	seen := make(map[string]bool)
	for _, c := range cats {
		c = strings.TrimSpace(c)
		if c == "" || seen[c] {
			continue
		}
		seen[c] = true
		clean = append(clean, c)
	}
	if len(clean) == 0 {
		clean = append([]string(nil), DefaultCategories...)
	}
	return clean
}

func (m *Manager) userFavoritesPath(uid string) string {
	return filepath.Join(m.dataDir, "users", uid, "favorites.json")
}

func (m *Manager) userCategoriesPath(uid string) string {
	return filepath.Join(m.dataDir, "users", uid, "categories.json")
}

func (m *Manager) userStateFileExists(uid string) bool {
	_, err := os.Stat(filepath.Join(m.dataDir, "users", uid, "state.json"))
	return err == nil
}

// loadUserShelfLocked ensures a per-user shelf is loaded into m.userShelves[uid].
// Returns optional initial snapshots to persist to disk once m.mu is released.
func (m *Manager) loadUserShelfLocked(uid string) (sh *userShelf, initFavs map[string]Favorite, initCats []string) {
	if existing, ok := m.userShelves[uid]; ok {
		if existing.favorites == nil {
			existing.favorites = make(map[string]Favorite)
		}
		if len(existing.categories) == 0 {
			existing.categories = append([]string(nil), DefaultCategories...)
		}
		return existing, nil, nil
	}

	sh = &userShelf{
		favorites:  make(map[string]Favorite),
		categories: append([]string(nil), DefaultCategories...),
	}
	hasExistingProgress := m.userStateFileExists(uid)

	favMissing := false
	favPath := m.userFavoritesPath(uid)
	if b, err := os.ReadFile(favPath); err == nil {
		var favs map[string]Favorite
		if json.Unmarshal(b, &favs) == nil && favs != nil {
			for k, f := range favs {
				if f.Kind == "" {
					f.Kind = "online"
				}
				favs[k] = f
			}
			sh.favorites = favs
		}
	} else if os.IsNotExist(err) {
		favMissing = true
		// One-time seamless migration for existing users who already had a per-user state.json
		// before bookshelves were split per user; brand-new users start with an empty shelf.
		if hasExistingProgress && len(m.favorites) > 0 {
			sh.favorites = cloneFavoriteMap(m.favorites)
		}
		// Always persist the initial per-user favorites.json so new users never inherit legacy
		// favorites later after they start reading and create state.json.
		initFavs = cloneFavoriteMap(sh.favorites)
	}

	catPath := m.userCategoriesPath(uid)
	if b, err := os.ReadFile(catPath); err == nil {
		var cats []string
		if json.Unmarshal(b, &cats) == nil && len(cats) > 0 {
			sh.categories = cats
		}
	} else if os.IsNotExist(err) && favMissing && hasExistingProgress && m.hasLegacyCats && len(m.categories) > 0 {
		sh.categories = append([]string(nil), m.categories...)
		initCats = append([]string(nil), sh.categories...)
	}

	// Keep in-memory user cache bounded on 256MB containers
	if len(m.userShelves) > 32 {
		m.userShelves = make(map[string]*userShelf)
	}
	m.userShelves[uid] = sh
	return sh, initFavs, initCats
}

func (m *Manager) persistInitShelf(uid string, initFavs map[string]Favorite, initCats []string) {
	if initFavs != nil {
		_ = writeJSONFile(m.userFavoritesPath(uid), initFavs)
	}
	if initCats != nil {
		_ = writeJSONFile(m.userCategoriesPath(uid), initCats)
	}
}

func (m *Manager) HasLegacyFavorites() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.favorites) > 0
}

// ListAllUserIDs returns all valid per-user profile IDs stored under data/users/.
func (m *Manager) ListAllUserIDs() []string {
	entries, err := os.ReadDir(filepath.Join(m.dataDir, "users"))
	if err != nil {
		return nil
	}
	var uids []string
	for _, e := range entries {
		if e.IsDir() && validUserIDRe.MatchString(e.Name()) {
			uids = append(uids, e.Name())
		}
	}
	return uids
}

// ImportLegacyShelf merges legacy global favorites.json and categories.json into a user's personal shelf.
func (m *Manager) ImportLegacyShelf(uid string) (int, int, error) {
	if !validUserIDRe.MatchString(uid) {
		return 0, 0, nil
	}
	m.mu.Lock()
	sh, _, _ := m.loadUserShelfLocked(uid)
	favImported := 0
	for k, f := range m.favorites {
		if _, exists := sh.favorites[k]; !exists {
			sh.favorites[k] = cloneFavorite(f)
			favImported++
		}
	}
	catImported := 0
	catSeen := make(map[string]bool, len(sh.categories))
	for _, c := range sh.categories {
		catSeen[c] = true
	}
	for _, c := range m.categories {
		c = strings.TrimSpace(c)
		if c != "" && !catSeen[c] {
			sh.categories = append(sh.categories, c)
			catSeen[c] = true
			catImported++
		}
	}
	favCopy := cloneFavoriteMap(sh.favorites)
	catCopy := append([]string(nil), sh.categories...)
	writeCats := catImported > 0 || m.hasLegacyCats
	defer guard.Lock(m.userFavoritesPath(uid))()
	m.mu.Unlock()

	if err := writeJSONFile(m.userFavoritesPath(uid), favCopy); err != nil {
		return favImported, catImported, err
	}
	if writeCats {
		if err := writeJSONFile(m.userCategoriesPath(uid), catCopy); err != nil {
			return favImported, catImported, err
		}
	}
	return favImported, catImported, nil
}

func (m *Manager) ListUserFavorites(uid string) []Favorite {
	if uid == "" {
		return m.ListFavorites()
	}
	if !validUserIDRe.MatchString(uid) {
		return []Favorite{}
	}
	// Fast path: RLock when user shelf is already resident in RAM
	m.mu.RLock()
	if sh, ok := m.userShelves[uid]; ok {
		out := make([]Favorite, 0, len(sh.favorites))
		for _, f := range sh.favorites {
			out = append(out, cloneFavorite(f))
		}
		m.mu.RUnlock()
		return out
	}
	m.mu.RUnlock()

	m.mu.Lock()
	sh, initFavs, initCats := m.loadUserShelfLocked(uid)
	out := make([]Favorite, 0, len(sh.favorites))
	for _, f := range sh.favorites {
		out = append(out, cloneFavorite(f))
	}
	if initFavs != nil || initCats != nil {
		defer guard.Lock(m.userFavoritesPath(uid))()
	}
	m.mu.Unlock()
	m.persistInitShelf(uid, initFavs, initCats)
	return out
}

func normalizeFavoriteForSave(fav Favorite, existing Favorite, hasExisting bool) Favorite {
	if fav.Kind == "" {
		fav.Kind = "online"
	}
	if fav.Key == "" {
		if fav.Kind == "drive" {
			fav.Key = "drive:" + fav.BookID
		} else {
			fav.Key = fmt.Sprintf("%d:%s", fav.SourceID, fav.Link)
		}
	}
	if hasExisting {
		if !existing.AddedAt.IsZero() && fav.AddedAt.IsZero() {
			fav.AddedAt = existing.AddedAt
		}
		// Preserve update-tracking fields if caller didn't send them
		if fav.TotalChapters == 0 && existing.TotalChapters > 0 {
			fav.TotalChapters = existing.TotalChapters
			fav.LastSeenChapters = existing.LastSeenChapters
			fav.UnreadCount = existing.UnreadCount
			fav.LatestChapter = existing.LatestChapter
			fav.LastCheckedAt = existing.LastCheckedAt
		}
	} else {
		fav.AddedAt = time.Now().UTC()
	}
	if fav.Rating < 0 {
		fav.Rating = 0
	}
	if fav.Rating > 5 {
		fav.Rating = 5
	}
	return cloneFavorite(fav)
}

func (m *Manager) SaveUserFavorite(uid string, fav Favorite) error {
	if uid == "" {
		return m.SaveFavorite(fav)
	}
	if !validUserIDRe.MatchString(uid) {
		return fmt.Errorf("invalid user id")
	}
	if fav.Kind == "" {
		fav.Kind = "online"
	}
	if fav.Key == "" {
		if fav.Kind == "drive" {
			fav.Key = "drive:" + fav.BookID
		} else {
			fav.Key = fmt.Sprintf("%d:%s", fav.SourceID, fav.Link)
		}
	}
	m.mu.Lock()
	sh, _, initCats := m.loadUserShelfLocked(uid)
	existing, hasExisting := sh.favorites[fav.Key]
	fav = normalizeFavoriteForSave(fav, existing, hasExisting)
	sh.favorites[fav.Key] = fav
	copyMap := cloneFavoriteMap(sh.favorites)
	defer guard.Lock(m.userFavoritesPath(uid))()
	m.mu.Unlock()
	if initCats != nil {
		_ = writeJSONFile(m.userCategoriesPath(uid), initCats)
	}
	return writeJSONFile(m.userFavoritesPath(uid), copyMap)
}

func (m *Manager) DeleteUserFavorite(uid, key string) error {
	if uid == "" {
		return m.DeleteFavorite(key)
	}
	if !validUserIDRe.MatchString(uid) {
		return fmt.Errorf("invalid user id")
	}
	m.mu.Lock()
	sh, _, initCats := m.loadUserShelfLocked(uid)
	delete(sh.favorites, key)
	copyMap := cloneFavoriteMap(sh.favorites)
	defer guard.Lock(m.userFavoritesPath(uid))()
	m.mu.Unlock()
	if initCats != nil {
		_ = writeJSONFile(m.userCategoriesPath(uid), initCats)
	}
	return writeJSONFile(m.userFavoritesPath(uid), copyMap)
}

func (m *Manager) MarkUserFavoriteSeen(uid, key string, totalChapters int, latestChapter string) error {
	if uid == "" {
		return m.MarkFavoriteSeen(key, totalChapters, latestChapter)
	}
	if !validUserIDRe.MatchString(uid) {
		return fmt.Errorf("invalid user id")
	}
	m.mu.Lock()
	sh, initFavs, initCats := m.loadUserShelfLocked(uid)
	fav, ok := sh.favorites[key]
	if !ok {
		if initFavs != nil || initCats != nil {
			defer guard.Lock(m.userFavoritesPath(uid))()
		}
		m.mu.Unlock()
		m.persistInitShelf(uid, initFavs, initCats)
		return nil
	}
	if totalChapters > 0 {
		fav.TotalChapters = totalChapters
		fav.LastSeenChapters = totalChapters
	} else {
		fav.LastSeenChapters = fav.TotalChapters
	}
	if latestChapter != "" {
		fav.LatestChapter = latestChapter
	}
	fav.UnreadCount = 0
	sh.favorites[key] = fav
	copyMap := cloneFavoriteMap(sh.favorites)
	defer guard.Lock(m.userFavoritesPath(uid))()
	m.mu.Unlock()
	if initCats != nil {
		_ = writeJSONFile(m.userCategoriesPath(uid), initCats)
	}
	return writeJSONFile(m.userFavoritesPath(uid), copyMap)
}

func (m *Manager) UpdateUserFavoriteCheckResult(uid, key string, totalChapters int, latestChapter string) (int, error) {
	if uid == "" {
		return m.UpdateFavoriteCheckResult(key, totalChapters, latestChapter)
	}
	if !validUserIDRe.MatchString(uid) {
		return 0, fmt.Errorf("invalid user id")
	}
	m.mu.Lock()
	sh, initFavs, initCats := m.loadUserShelfLocked(uid)
	fav, ok := sh.favorites[key]
	if !ok {
		if initFavs != nil || initCats != nil {
			defer guard.Lock(m.userFavoritesPath(uid))()
		}
		m.mu.Unlock()
		m.persistInitShelf(uid, initFavs, initCats)
		return 0, nil
	}
	if fav.LastSeenChapters == 0 && fav.TotalChapters == 0 {
		fav.LastSeenChapters = totalChapters
	} else if fav.LastSeenChapters == 0 && fav.TotalChapters > 0 {
		fav.LastSeenChapters = fav.TotalChapters
	}
	fav.TotalChapters = totalChapters
	if latestChapter != "" {
		fav.LatestChapter = latestChapter
	}
	unread := totalChapters - fav.LastSeenChapters
	if unread < 0 {
		unread = 0
	}
	fav.UnreadCount = unread
	fav.LastCheckedAt = time.Now().UTC()
	sh.favorites[key] = fav
	copyMap := cloneFavoriteMap(sh.favorites)
	defer guard.Lock(m.userFavoritesPath(uid))()
	m.mu.Unlock()
	if initCats != nil {
		_ = writeJSONFile(m.userCategoriesPath(uid), initCats)
	}
	return unread, writeJSONFile(m.userFavoritesPath(uid), copyMap)
}

func (m *Manager) GetUserCategories(uid string) []string {
	if uid == "" {
		return m.GetCategories()
	}
	if !validUserIDRe.MatchString(uid) {
		return append([]string(nil), DefaultCategories...)
	}
	m.mu.RLock()
	if sh, ok := m.userShelves[uid]; ok {
		out := make([]string, len(sh.categories))
		copy(out, sh.categories)
		m.mu.RUnlock()
		return out
	}
	m.mu.RUnlock()

	m.mu.Lock()
	sh, initFavs, initCats := m.loadUserShelfLocked(uid)
	out := make([]string, len(sh.categories))
	copy(out, sh.categories)
	if initFavs != nil || initCats != nil {
		defer guard.Lock(m.userFavoritesPath(uid))()
	}
	m.mu.Unlock()
	m.persistInitShelf(uid, initFavs, initCats)
	return out
}

func (m *Manager) SaveUserCategories(uid string, cats []string) error {
	if uid == "" {
		return m.SaveCategories(cats)
	}
	if !validUserIDRe.MatchString(uid) {
		return fmt.Errorf("invalid user id")
	}
	clean := cleanCategories(cats)
	m.mu.Lock()
	sh, initFavs, _ := m.loadUserShelfLocked(uid)
	sh.categories = clean
	defer guard.Lock(m.userFavoritesPath(uid))()
	m.mu.Unlock()
	if initFavs != nil {
		_ = writeJSONFile(m.userFavoritesPath(uid), initFavs)
	}
	return writeJSONFile(m.userCategoriesPath(uid), clean)
}

func (m *Manager) ListFavorites() []Favorite {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]Favorite, 0, len(m.favorites))
	for _, f := range m.favorites {
		out = append(out, cloneFavorite(f))
	}
	return out
}

func (m *Manager) SaveFavorite(fav Favorite) error {
	if fav.Kind == "" {
		fav.Kind = "online"
	}
	if fav.Key == "" {
		if fav.Kind == "drive" {
			fav.Key = "drive:" + fav.BookID
		} else {
			fav.Key = fmt.Sprintf("%d:%s", fav.SourceID, fav.Link)
		}
	}
	m.mu.Lock()
	existing, hasExisting := m.favorites[fav.Key]
	fav = normalizeFavoriteForSave(fav, existing, hasExisting)
	m.favorites[fav.Key] = fav
	copyMap := cloneFavoriteMap(m.favorites)
	defer guard.Lock(filepath.Join(m.dataDir, "favorites.json"))()
	m.mu.Unlock()
	return writeJSONFile(filepath.Join(m.dataDir, "favorites.json"), copyMap)
}

// MarkFavoriteSeen clears the unread badge on a favorite once the user opens its chapters.
func (m *Manager) MarkFavoriteSeen(key string, totalChapters int, latestChapter string) error {
	m.mu.Lock()
	fav, ok := m.favorites[key]
	if !ok {
		m.mu.Unlock()
		return nil
	}
	if totalChapters > 0 {
		fav.TotalChapters = totalChapters
		fav.LastSeenChapters = totalChapters
	} else {
		fav.LastSeenChapters = fav.TotalChapters
	}
	if latestChapter != "" {
		fav.LatestChapter = latestChapter
	}
	fav.UnreadCount = 0
	m.favorites[key] = fav
	copyMap := cloneFavoriteMap(m.favorites)
	defer guard.Lock(filepath.Join(m.dataDir, "favorites.json"))()
	m.mu.Unlock()
	return writeJSONFile(filepath.Join(m.dataDir, "favorites.json"), copyMap)
}

// UpdateFavoriteCheckResult updates a favorite's chapter count & unread badge after checking its source.
func (m *Manager) UpdateFavoriteCheckResult(key string, totalChapters int, latestChapter string) (int, error) {
	m.mu.Lock()
	fav, ok := m.favorites[key]
	if !ok {
		m.mu.Unlock()
		return 0, nil
	}
	if fav.LastSeenChapters == 0 && fav.TotalChapters == 0 {
		// First baseline check: record current total without false-positive unread flood
		fav.LastSeenChapters = totalChapters
	} else if fav.LastSeenChapters == 0 && fav.TotalChapters > 0 {
		fav.LastSeenChapters = fav.TotalChapters
	}
	fav.TotalChapters = totalChapters
	if latestChapter != "" {
		fav.LatestChapter = latestChapter
	}
	unread := totalChapters - fav.LastSeenChapters
	if unread < 0 {
		unread = 0
	}
	fav.UnreadCount = unread
	fav.LastCheckedAt = time.Now().UTC()
	m.favorites[key] = fav
	copyMap := cloneFavoriteMap(m.favorites)
	defer guard.Lock(filepath.Join(m.dataDir, "favorites.json"))()
	m.mu.Unlock()
	return unread, writeJSONFile(filepath.Join(m.dataDir, "favorites.json"), copyMap)
}

func (m *Manager) GetCategories() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]string, len(m.categories))
	copy(out, m.categories)
	return out
}

func (m *Manager) SaveCategories(cats []string) error {
	clean := cleanCategories(cats)
	m.mu.Lock()
	m.categories = clean
	m.hasLegacyCats = true
	defer guard.Lock(filepath.Join(m.dataDir, "categories.json"))()
	m.mu.Unlock()
	return writeJSONFile(filepath.Join(m.dataDir, "categories.json"), clean)
}

func (m *Manager) DeleteFavorite(key string) error {
	m.mu.Lock()
	delete(m.favorites, key)
	copyMap := cloneFavoriteMap(m.favorites)
	defer guard.Lock(filepath.Join(m.dataDir, "favorites.json"))()
	m.mu.Unlock()
	return writeJSONFile(filepath.Join(m.dataDir, "favorites.json"), copyMap)
}

// --- On-demand Node.js Subprocess Management ---

func (m *Manager) ensureRunnerLocked() error {
	if m.cmd != nil && m.stdin != nil {
		m.resetIdleTimerLocked()
		return nil
	}
	if _, err := os.Stat(m.runnerPath); err != nil {
		return fmt.Errorf("plugin runner not found at %s: %w", m.runnerPath, err)
	}

	maxOldSpace := strings.TrimSpace(os.Getenv("NODE_MAX_OLD_SPACE_MB"))
	if n, err := strconv.Atoi(maxOldSpace); err != nil || n < 64 || n > 1024 {
		maxOldSpace = "96"
	}
	cmd := exec.Command("node", "--max-old-space-size="+maxOldSpace, m.runnerPath)
	cmd.Env = []string{"DATA_DIR=" + m.dataDir}
	for _, k := range []string{"PATH", "HOME", "USERPROFILE", "SYSTEMROOT", "COMSPEC", "TEMP", "TMP", "NODE_ENV", "TZ", "NODE_MAX_OLD_SPACE_MB"} {
		if v, ok := os.LookupEnv(k); ok {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cmd.Stderr = os.Stderr

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start node plugin runner: %w", err)
	}

	m.cmd = cmd
	m.stdin = stdin
	m.active.Store(true)
	log.Printf("[Sources] 按需啟動輕量 JS 插件引擎 (PID %d, max-old-space=%sMB)", cmd.Process.Pid, maxOldSpace)

	m.exited = make(chan struct{})
	go m.readLoop(cmd, stdout, m.exited)
	m.resetIdleTimerLocked()
	return nil
}

func (m *Manager) resetIdleTimerLocked() {
	if m.idleTimer != nil {
		m.idleTimer.Stop()
	}
	var timer *time.Timer
	timer = time.AfterFunc(90*time.Second, func() {
		m.procMu.Lock()
		if timer != m.idleTimer {
			m.procMu.Unlock()
			return
		}
		if len(m.pending) > 0 {
			m.resetIdleTimerLocked()
			m.procMu.Unlock()
			return
		}
		m.shutdownLocked()
	})
	m.idleTimer = timer
}

func (m *Manager) ShutdownRunner() {
	m.procMu.Lock()
	m.shutdownLocked()
}

func (m *Manager) shutdownLocked() {
	exited := m.exited
	cmd := m.cmd
	stdin := m.stdin
	m.cmd = nil
	m.stdin = nil
	m.loadedPlugins = make(map[string]bool)
	if m.idleTimer != nil {
		m.idleTimer.Stop()
		m.idleTimer = nil
	}
	m.active.Store(false)
	for id, ch := range m.pending {
		select {
		case ch <- runnerResp{ID: id, OK: false, Error: "runner shutdown"}:
		default:
		}
		delete(m.pending, id)
	}
	m.procMu.Unlock()

	if stdin != nil {
		_ = stdin.Close()
	}
	if cmd != nil && cmd.Process != nil {
		log.Printf("[Sources] 插件引擎閒置休眠，釋放記憶體 (PID %d)", cmd.Process.Pid)
		_ = cmd.Process.Kill()
		<-exited
	}
}

func (m *Manager) readLoop(cmd *exec.Cmd, stdout io.Reader, exited chan struct{}) {
	defer close(exited)
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024) // up to 16MB response line
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		var resp runnerResp
		if err := json.Unmarshal(line, &resp); err != nil {
			continue
		}
		m.procMu.Lock()
		if cmd != m.cmd {
			m.procMu.Unlock()
			continue
		}
		ch, ok := m.pending[resp.ID]
		if ok {
			delete(m.pending, resp.ID)
			if len(m.pending) == 0 {
				m.resetIdleTimerLocked()
			}
		}
		m.procMu.Unlock()
		if ok {
			ch <- resp
		}
	}

	m.procMu.Lock()
	if err := scanner.Err(); err != nil {
		log.Printf("runner scanner: %v", err)
		cmd.Process.Kill()
	}
	if m.cmd == cmd {
		m.cmd = nil
		m.stdin = nil
		m.loadedPlugins = make(map[string]bool)
		m.active.Store(false)
		for id, ch := range m.pending {
			select {
			case ch <- runnerResp{ID: id, OK: false, Error: "plugin runner exited unexpectedly"}:
			default:
			}
			delete(m.pending, id)
		}
	}
	m.procMu.Unlock()
	_ = cmd.Wait()
}

func (m *Manager) ClearCache() {
	m.cacheMu.Lock()
	m.respCache = make(map[string]cachedResponse)
	m.cacheOrder = nil
	m.cacheMu.Unlock()
}

func (m *Manager) touchCacheLocked(key string) {
	n := len(m.cacheOrder)
	if n > 0 && m.cacheOrder[n-1] == key {
		return
	}
	for i, k := range m.cacheOrder {
		if k == key {
			copy(m.cacheOrder[i:], m.cacheOrder[i+1:])
			m.cacheOrder[n-1] = key
			return
		}
	}
}

func (m *Manager) Call(ctx context.Context, sourceID int64, action string, params map[string]any) (json.RawMessage, error) {
	src, ok := m.GetSource(sourceID)
	if !ok {
		return nil, fmt.Errorf("source %d not found", sourceID)
	}

	// Serve popular/latest/search/detail from 5-min LRU cache with singleflight coalescing!
	cacheable := action == "popular" || action == "latest" || action == "search" || action == "detail"
	cacheKey := ""
	if cacheable {
		pBytes, _ := json.Marshal(params)
		cacheKey = fmt.Sprintf("%d:%s:%s", sourceID, action, string(pBytes))
		m.cacheMu.Lock()
		if ent, ok := m.respCache[cacheKey]; ok && time.Now().Before(ent.expiresAt) {
			m.touchCacheLocked(cacheKey)
			m.cacheMu.Unlock()
			return ent.data, nil
		}
		if call, ok := m.callFlight[cacheKey]; ok {
			m.cacheMu.Unlock()
			select {
			case <-call.done:
				return call.data, call.err
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		call := &rpcFlightCall{done: make(chan struct{})}
		m.callFlight[cacheKey] = call
		m.cacheMu.Unlock()

		data, err := m.callRunnerWithCodeCache(ctx, src, action, params)

		m.cacheMu.Lock()
		if err == nil && len(data) > 0 {
			if _, exists := m.respCache[cacheKey]; !exists {
				if len(m.cacheOrder) >= 30 {
					evict := m.cacheOrder[0]
					copy(m.cacheOrder, m.cacheOrder[1:])
					m.cacheOrder = m.cacheOrder[:len(m.cacheOrder)-1]
					delete(m.respCache, evict)
				}
				m.cacheOrder = append(m.cacheOrder, cacheKey)
			} else {
				m.touchCacheLocked(cacheKey)
			}
			m.respCache[cacheKey] = cachedResponse{
				data:      data,
				expiresAt: time.Now().Add(5 * time.Minute),
			}
		}
		call.data = data
		call.err = err
		delete(m.callFlight, cacheKey)
		close(call.done)
		m.cacheMu.Unlock()
		return data, err
	}

	return m.callRunnerWithCodeCache(ctx, src, action, params)
}

func (m *Manager) callRunnerWithCodeCache(ctx context.Context, src SourceMeta, action string, params map[string]any) (json.RawMessage, error) {
	pluginKey := fmt.Sprintf("%d:%s", src.ID, src.Version)

	m.procMu.Lock()
	alreadyLoaded := m.cmd != nil && m.loadedPlugins[pluginKey]
	m.procMu.Unlock()

	data, err := m.callRunnerOnce(ctx, src, pluginKey, action, params, !alreadyLoaded)
	if err != nil && err.Error() == "CODE_REQUIRED" {
		m.procMu.Lock()
		delete(m.loadedPlugins, pluginKey)
		m.procMu.Unlock()
		return m.callRunnerOnce(ctx, src, pluginKey, action, params, true)
	}
	return data, err
}

func (m *Manager) callRunnerOnce(ctx context.Context, src SourceMeta, pluginKey, action string, params map[string]any, sendCode bool) (json.RawMessage, error) {
	var code string
	if sendCode {
		var err error
		code, err = m.getPluginCode(ctx, src, false)
		if err != nil {
			return nil, err
		}
	}
	prefs := m.GetPrefs(src.ID)

	reqID := m.nextReqID.Add(1)
	reqBody := map[string]any{
		"id":     reqID,
		"action": action,
		"source": src,
		"prefs":  prefs,
		"params": params,
	}
	if sendCode {
		reqBody["code"] = code
	}
	payload, err := json.Marshal(reqBody)
	if err != nil {
		return nil, err
	}
	payload = append(payload, '\n')

	ch := make(chan runnerResp, 1)

	m.procMu.Lock()
	if err := m.ensureRunnerLocked(); err != nil {
		m.procMu.Unlock()
		return nil, err
	}
	// If runner just started freshly and we didn't include code, load code now before sending
	if !sendCode && !m.loadedPlugins[pluginKey] {
		m.procMu.Unlock()
		return m.callRunnerOnce(ctx, src, pluginKey, action, params, true)
	}
	m.pending[reqID] = ch
	_, writeErr := m.stdin.Write(payload)
	if writeErr != nil {
		delete(m.pending, reqID)
		m.procMu.Unlock()
		return nil, writeErr
	}
	if sendCode {
		m.loadedPlugins[pluginKey] = true
	}
	m.resetIdleTimerLocked()
	m.procMu.Unlock()

	select {
	case resp := <-ch:
		if len(resp.Prefs) > 0 {
			_ = m.SavePrefs(src.ID, resp.Prefs)
		}
		if !resp.OK {
			return nil, errors.New(resp.Error)
		}
		return resp.Data, nil
	case <-ctx.Done():
		m.procMu.Lock()
		delete(m.pending, reqID)
		m.procMu.Unlock()
		return nil, ctx.Err()
	}
}

// --- Safe Image Proxy & Online Novel Illustration URL Rewriter ---

func IsSafeExternalURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, err
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, errors.New("only http/https allowed")
	}
	host := u.Hostname()
	if u.User != nil || host == "" || strings.EqualFold(host, "localhost") {
		return nil, errors.New("disallowed host")
	}
	if ip := net.ParseIP(host); ip != nil {
		if !SafeIP(ip) {
			return nil, errors.New("private IP disallowed")
		}
	}
	return u, nil
}

var proxyBufPool = sync.Pool{
	New: func() any {
		b := make([]byte, 32*1024)
		return &b
	},
}

func (m *Manager) ProxyImage(w http.ResponseWriter, r *http.Request) {
	target := r.URL.Query().Get("url")
	u, err := IsSafeExternalURL(target)
	if err != nil {
		http.Error(w, "invalid url", http.StatusBadRequest)
		return
	}

	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, u.String(), nil)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	referer := r.URL.Query().Get("referer")
	ua := r.URL.Query().Get("ua")
	sourceIDStr := r.URL.Query().Get("sourceId")
	var cookie string

	if sourceIDStr != "" {
		if sid, err := strconv.ParseInt(sourceIDStr, 10, 64); err == nil {
			prefs := m.GetPrefs(sid)
			if c, ok := prefs["_cookie"].(string); ok && c != "" {
				if src, ok := m.GetSource(sid); ok && SameDomain(src.BaseURL, target) {
					cookie = c
				}
			}
			if ua == "" {
				if uas, ok := prefs["_userAgent"].(string); ok && uas != "" {
					ua = uas
				}
			}
			if referer == "" {
				if src, ok := m.GetSource(sid); ok && src.BaseURL != "" {
					referer = src.BaseURL + "/"
				}
			}
		}
	}
	if ua == "" {
		ua = "Mozilla/5.0 (iPhone; CPU iPhone OS 18_2 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.2 Mobile/15E148 Safari/604.1"
	}
	req.Header.Set("User-Agent", ua)
	if referer != "" {
		req.Header.Set("Referer", referer)
	}
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	req.Header.Set("Accept", "image/avif,image/webp,image/apng,image/*,*/*;q=0.8")

	resp, err := FetchMedia(req)
	if err != nil {
		http.Error(w, "upstream error: "+err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		http.Error(w, fmt.Sprintf("upstream status %d", resp.StatusCode), resp.StatusCode)
		return
	}

	body := io.Reader(resp.Body)
	ct := strings.ToLower(strings.TrimSpace(strings.SplitN(resp.Header.Get("Content-Type"), ";", 2)[0]))
	if ct == "" || ct == "application/octet-stream" || ct == "binary/octet-stream" {
		var head [512]byte
		n, _ := io.ReadFull(resp.Body, head[:])
		if n > 0 {
			ct = strings.ToLower(strings.TrimSpace(strings.SplitN(http.DetectContentType(head[:n]), ";", 2)[0]))
			body = io.MultiReader(bytes.NewReader(head[:n]), resp.Body)
		}
	}
	switch ct {
	case "image/jpeg", "image/png", "image/webp", "image/gif", "image/avif", "image/apng", "image/bmp":
	default:
		io.Copy(io.Discard, io.LimitReader(body, 4096))
		http.Error(w, "invalid image", http.StatusBadGateway)
		return
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "private, max-age=3600")
	if resp.ContentLength > 0 && resp.ContentLength <= 25<<20 {
		w.Header().Set("Content-Length", strconv.FormatInt(resp.ContentLength, 10))
	}
	bufPtr := proxyBufPool.Get().(*[]byte)
	_, _ = io.CopyBuffer(w, io.LimitReader(body, 25<<20), *bufPtr)
	proxyBufPool.Put(bufPtr)
}

var (
	htmlImgSrcRe        = regexp.MustCompile(`(?i)(<img\b[^>]*?\b(?:src|data-src|data-original)\s*=\s*)(["'])([^"']+)(["'])`)
	htmlScriptRe        = regexp.MustCompile(`(?is)<script[^>]*>.*?</script>`)
	dataAttrNormalizeRe = regexp.MustCompile(`(?i)data-(?:src|original)`)
)

// RewriteNovelHTML sanitizes scripts and routes remote illustration URLs through /api/img-proxy
// so sites with Referer protection (e.g., Wenku8, Linovelib, KadoKado) render cleanly on iPhone.
func RewriteNovelHTML(rawHTML string, sourceID int64, chapterURL, baseURL string) string {
	clean := htmlScriptRe.ReplaceAllString(rawHTML, "")
	baseParsed, _ := url.Parse(chapterURL)
	if baseParsed == nil || baseParsed.Host == "" {
		baseParsed, _ = url.Parse(baseURL)
	}

	referer := chapterURL
	if referer == "" {
		referer = baseURL
	}

	return guard.Clean(htmlImgSrcRe.ReplaceAllStringFunc(clean, func(match string) string {
		sub := htmlImgSrcRe.FindStringSubmatch(match)
		if len(sub) != 5 {
			return match
		}
		orig := strings.TrimSpace(sub[3])
		if orig == "" || strings.HasPrefix(strings.ToLower(orig), "data:") || strings.HasPrefix(orig, "/api/") {
			return match
		}
		if strings.HasPrefix(orig, "//") {
			orig = "https:" + orig
		} else if !strings.HasPrefix(strings.ToLower(orig), "http://") && !strings.HasPrefix(strings.ToLower(orig), "https://") && baseParsed != nil {
			if resolved, err := baseParsed.Parse(orig); err == nil {
				orig = resolved.String()
			}
		}
		proxied := fmt.Sprintf("/api/img-proxy?url=%s&sourceId=%d&referer=%s",
			url.QueryEscape(orig), sourceID, url.QueryEscape(referer))
		// Normalize data-src/data-original to src so browsers render immediately
		prefix := sub[1]
		lowerPrefix := strings.ToLower(prefix)
		if strings.Contains(lowerPrefix, "data-src") || strings.Contains(lowerPrefix, "data-original") {
			prefix = dataAttrNormalizeRe.ReplaceAllString(prefix, "src")
		}
		return prefix + sub[2] + proxied + sub[4]
	}))
}
