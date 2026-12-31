package library

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"strings"
	"unicode"
	"unicode/utf8"

	"os"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"cloud-reader/internal/guard"
)

type memCoverEntry struct {
	data []byte
	ct   string
}

type Store struct {
	descriptions map[string]string
	dataDir      string
	cacheDir     string
	maxCacheMB   int64

	mu         sync.RWMutex
	index      LibraryIndex
	slimBooks  []Book
	snapshot   SlimBooksSnapshot
	bookMap    map[string]Book
	state      UserState
	userStates map[string]UserState

	// Thumbnail LRU holds at most 64 x 256 KiB of image data.
	coverMemMu    sync.Mutex
	coverMem      map[string]memCoverEntry
	coverMemOrder []string

	cacheBytes       atomic.Int64
	cacheBytesInited atomic.Bool
	evictRunning     atomic.Bool
	evictDirty       atomic.Bool
}

func NewStore(dataDir, cacheDir string, maxCacheMB int64) (*Store, error) {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(cacheDir, "covers"), 0o755); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(cacheDir, "meta"), 0o755); err != nil {
		return nil, err
	}

	s := &Store{
		dataDir:    dataDir,
		cacheDir:   cacheDir,
		maxCacheMB: maxCacheMB,
		bookMap:    make(map[string]Book),
		state: UserState{
			Progress: make(map[string]Progress),
		},
		userStates: make(map[string]UserState),
		coverMem:   make(map[string]memCoverEntry, maxMemCovers),
	}
	s.loadFromDisk()
	s.loadDescriptionsLocked()
	return s, nil
}

// ReloadUserData reloads user progress (state.json & cached per-user states) from disk after a backup restore.
func (s *Store) ReloadUserData() {
	s.mu.Lock()
	s.loadDescriptionsLocked()
	defer s.mu.Unlock()
	if b, err := os.ReadFile(filepath.Join(s.dataDir, "state.json")); err == nil {
		var st UserState
		if guard.DecodeState(filepath.Join(s.dataDir, "state.json"), b, &st) == nil {
			if st.Progress == nil {
				st.Progress = make(map[string]Progress)
			}
			normalizeProgress(st)
			s.state = st
		}
	}
	// Clear per-user memory cache so next read reloads fresh files from disk
	s.userStates = make(map[string]UserState)
}

// SlimBooksSnapshot shares immutable JSON across requests and survives rescans.
type SlimBooksSnapshot struct {
	ScannedAt     time.Time
	Version       uint64
	slimBooksJSON json.RawMessage
}

func (v SlimBooksSnapshot) JSON() json.RawMessage { return bytes.Clone(v.slimBooksJSON) }

func (v SlimBooksSnapshot) WriteTo(w io.Writer) (int64, error) {
	n, err := w.Write(v.slimBooksJSON)
	return int64(n), err
}

func (s *Store) GetSlimBooksSnapshot() SlimBooksSnapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.snapshot
}

func (s *Store) prepareSlim(books []Book, at time.Time) error {
	slim := make([]Book, len(books))
	for i, b := range books {
		b.ImageFiles, b.ChapterFiles, b.AssetFiles, b.AudioFiles = nil, nil, nil, nil
		slim[i] = b
	}
	raw, err := json.Marshal(slim)
	if err != nil {
		return err
	}
	s.slimBooks = slim
	s.snapshot = SlimBooksSnapshot{at, s.snapshot.Version + 1, raw}
	return nil
}

func (s *Store) loadFromDisk() {
	s.snapshot.slimBooksJSON = json.RawMessage("[]")
	if b, err := os.ReadFile(filepath.Join(s.dataDir, "library.json")); err == nil {
		var idx LibraryIndex
		if guard.DecodeState(filepath.Join(s.dataDir, "library.json"), b, &idx) == nil && s.prepareSlim(idx.Books, idx.ScannedAt) == nil {
			s.index = idx
			for _, bk := range idx.Books {
				s.bookMap[bk.ID] = bk
			}
		}
	}
	if b, err := os.ReadFile(filepath.Join(s.dataDir, "state.json")); err == nil {
		var st UserState
		if guard.DecodeState(filepath.Join(s.dataDir, "state.json"), b, &st) == nil {
			if st.Progress == nil {
				st.Progress = make(map[string]Progress)
			}
			normalizeProgress(st)
			s.state = st
		}
	}
}

func (s *Store) SetBooks(books []Book) error {
	dst := filepath.Join(s.dataDir, "library.json")
	defer guard.Lock(dst)()
	s.mu.Lock()
	at := time.Now().UTC()
	if err := s.prepareSlim(books, at); err != nil {
		s.mu.Unlock()
		return err
	}
	s.index = LibraryIndex{
		ScannedAt: at,
		Books:     books,
	}
	s.bookMap = make(map[string]Book, len(books))
	for _, b := range books {
		s.bookMap[b.ID] = b
	}
	idxCopy := s.index
	s.mu.Unlock()
	return guard.WriteJSON(dst, idxCopy)
}

func (s *Store) GetIndex() LibraryIndex {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := LibraryIndex{
		ScannedAt: s.index.ScannedAt,
		Books:     make([]Book, len(s.index.Books)),
	}
	copy(out.Books, s.index.Books)
	return out
}

func (s *Store) GetBook(id string) (Book, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	b, ok := s.bookMap[id]
	return b, ok
}

func (s *Store) userStatePath(uid string) string {
	return filepath.Join(s.dataDir, "users", uid, "state.json")
}

func (s *Store) loadUserStateLocked(uid string) UserState {
	if st, ok := s.userStates[uid]; ok {
		if st.Progress == nil {
			st.Progress = make(map[string]Progress)
		}
		return st
	}
	st := UserState{Progress: make(map[string]Progress)}
	p := s.userStatePath(uid)
	s.mu.Unlock()
	if b, err := os.ReadFile(p); err == nil {
		var parsed UserState
		if guard.DecodeState(p, b, &parsed) == nil && parsed.Progress != nil {
			normalizeProgress(parsed)
			st = parsed
		}
	}
	s.mu.Lock()
	if cur, ok := s.userStates[uid]; ok {
		return cur
	}
	// Keep in-memory user cache bounded on 256MB containers

	s.cacheUserLocked(uid, st)
	return st
}

func normalizeProgress(st UserState) {
	for id, p := range st.Progress {
		st.Progress[id] = mergeProgress(Progress{}, p)
	}
}

func mergeProgress(_ Progress, next Progress) Progress {
	key := strconv.Itoa(next.Chapter)
	if value, ok := next.ChapterPositions[key]; ok {
		next.ChapterPositions = map[string]float64{key: value}
	} else {
		next.ChapterPositions = nil
	}
	return next
}

func (s *Store) SaveUserProgress(uid string, p Progress) error {
	if uid == "" {
		return s.SaveProgress(p)
	}
	dst := s.userStatePath(uid)
	defer guard.Lock(dst)()
	p.UpdatedAt = time.Now().UTC()
	s.mu.Lock()
	st := s.loadUserStateLocked(uid)
	p = mergeProgress(st.Progress[p.BookID], p)
	st.Progress[p.BookID] = p
	s.cacheUserLocked(uid, st)
	stCopy := cloneUserState(st)
	s.mu.Unlock()
	return guard.WriteJSON(dst, stCopy)
}

func cloneUserState(st UserState) UserState {
	cp := UserState{Progress: make(map[string]Progress, len(st.Progress))}
	for k, v := range st.Progress {
		cp.Progress[k] = v
	}
	return cp
}

func (s *Store) GetUserProgress(uid string) map[string]Progress {
	if uid == "" {
		return s.GetAllProgress()
	}
	// Fast path: RLock when user state is already resident in RAM
	s.mu.RLock()
	if st, ok := s.userStates[uid]; ok {
		out := make(map[string]Progress, len(st.Progress))
		for k, v := range st.Progress {
			out[k] = v
		}
		s.mu.RUnlock()
		return out
	}
	s.mu.RUnlock()

	s.mu.Lock()
	st := s.loadUserStateLocked(uid)
	out := make(map[string]Progress, len(st.Progress))
	for k, v := range st.Progress {
		out[k] = v
	}
	s.mu.Unlock()
	return out
}

func (s *Store) HasLegacyProgress() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.state.Progress) > 0
}

func (s *Store) ImportLegacyProgress(uid string) (int, error) {
	if uid == "" {
		return 0, nil
	}
	dst := s.userStatePath(uid)
	defer guard.Lock(dst)()
	s.mu.Lock()
	st := s.loadUserStateLocked(uid)
	imported := 0
	for k, v := range s.state.Progress {
		if existing, ok := st.Progress[k]; ok {
			if existing.UpdatedAt.Before(v.UpdatedAt) {
				existing = v
			}
			st.Progress[k] = mergeProgress(v, existing)
		} else {
			st.Progress[k] = mergeProgress(Progress{}, v)
			imported++
		}
	}
	s.cacheUserLocked(uid, st)
	stCopy := cloneUserState(st)
	s.mu.Unlock()
	return imported, guard.WriteJSON(dst, stCopy)
}

func (s *Store) SaveProgress(p Progress) error {
	dst := filepath.Join(s.dataDir, "state.json")
	defer guard.Lock(dst)()
	p.UpdatedAt = time.Now().UTC()
	s.mu.Lock()
	p = mergeProgress(s.state.Progress[p.BookID], p)
	s.state.Progress[p.BookID] = p
	stCopy := cloneUserState(s.state)
	s.mu.Unlock()
	return guard.WriteJSON(dst, stCopy)
}

func (s *Store) GetAllProgress() map[string]Progress {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[string]Progress, len(s.state.Progress))
	for k, v := range s.state.Progress {
		out[k] = v
	}
	return out
}

func (s *Store) GetProgress(bookID string) (Progress, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	p, ok := s.state.Progress[bookID]
	return p, ok
}

// Cover disk cache (small LRU capped by maxCacheMB).
func (s *Store) CoverCachePath(bookID string) string {
	return filepath.Join(s.cacheDir, "covers", bookID+".bin")
}

func (s *Store) CoverMetaPath(bookID string) string {
	return filepath.Join(s.cacheDir, "covers", bookID+".ct")
}

const maxMemCovers = 64
const maxMemCoverBytes = 256 << 10

func (s *Store) putCoverMem(bookID string, data []byte, contentType string) {
	if len(data) == 0 || len(data) > maxMemCoverBytes {
		return // Only keep compact thumbnails (<=256KB) in RAM LRU
	}
	s.coverMemMu.Lock()
	if _, exists := s.coverMem[bookID]; !exists {
		if len(s.coverMemOrder) >= maxMemCovers {
			evict := s.coverMemOrder[0]
			copy(s.coverMemOrder, s.coverMemOrder[1:])
			s.coverMemOrder = s.coverMemOrder[:len(s.coverMemOrder)-1]
			delete(s.coverMem, evict)
		}
		s.coverMemOrder = append(s.coverMemOrder, bookID)
	}
	s.coverMem[bookID] = memCoverEntry{data: data, ct: contentType}
	s.coverMemMu.Unlock()
}

func (s *Store) HasCoverCache(bookID string) bool {
	s.coverMemMu.Lock()
	_, inMem := s.coverMem[bookID]
	s.coverMemMu.Unlock()
	if inMem {
		return true
	}
	info, err := os.Stat(s.CoverCachePath(bookID))
	return err == nil && info.Size() > 0
}

func (s *Store) ReadCoverCache(bookID string) ([]byte, string, bool) {
	s.coverMemMu.Lock()
	if ent, ok := s.coverMem[bookID]; ok {
		// Promote to MRU
		n := len(s.coverMemOrder)
		if n > 0 && s.coverMemOrder[n-1] != bookID {
			for i, k := range s.coverMemOrder {
				if k == bookID {
					copy(s.coverMemOrder[i:], s.coverMemOrder[i+1:])
					s.coverMemOrder[n-1] = bookID
					break
				}
			}
		}
		s.coverMemMu.Unlock()
		return ent.data, ent.ct, true
	}
	s.coverMemMu.Unlock()

	defer guard.Lock(s.CoverCachePath(bookID))()
	data, err := os.ReadFile(s.CoverCachePath(bookID))
	if err != nil || len(data) == 0 {
		return nil, "", false
	}
	now := time.Now()
	_ = os.Chtimes(s.CoverCachePath(bookID), now, now)
	_ = os.Chtimes(s.CoverMetaPath(bookID), now, now)
	ct, _ := os.ReadFile(s.CoverMetaPath(bookID))
	ctype := string(ct)
	if ctype == "" {
		ctype = "image/jpeg"
	}
	s.putCoverMem(bookID, data, ctype)
	return data, ctype, true
}

func (s *Store) evictCoverMem(bookID string) {
	s.coverMemMu.Lock()
	defer s.coverMemMu.Unlock()
	if _, exists := s.coverMem[bookID]; !exists {
		return
	}
	delete(s.coverMem, bookID)
	for i, k := range s.coverMemOrder {
		if k == bookID {
			copy(s.coverMemOrder[i:], s.coverMemOrder[i+1:])
			s.coverMemOrder = s.coverMemOrder[:len(s.coverMemOrder)-1]
			break
		}
	}
}

func (s *Store) writeCachedFile(path string, data []byte) {
	var oldSize int64
	if info, err := os.Stat(path); err == nil {
		oldSize = info.Size()
	}
	if err := guard.Write(path, bytes.NewReader(data)); err == nil && s.cacheBytesInited.Load() {
		s.cacheBytes.Add(int64(len(data)) - oldSize)
	}
}

func (s *Store) WriteCoverCache(bookID string, data []byte, contentType string) {
	if len(data) == 0 || len(data) > 8<<20 {
		return
	}
	binPath := s.CoverCachePath(bookID)
	defer guard.Lock(binPath)()
	s.putCoverMem(bookID, data, contentType)
	s.writeCachedFile(binPath, data)
	s.writeCachedFile(s.CoverMetaPath(bookID), []byte(contentType))
	s.scheduleCacheBudgetCheck()
}

// Persistent disk cache for parsed EPUB metadata (TOC, title, coverPath) so cold server
// restarts open EPUBs in <1ms without re-fetching container.xml/content.opf/toc.ncx from Drive.
func (s *Store) metaCachePath(key string) string {
	safe := make([]byte, 0, len(key))
	for i := 0; i < len(key); i++ {
		c := key[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' {
			safe = append(safe, c)
		} else {
			safe = append(safe, '_')
		}
	}
	return filepath.Join(s.cacheDir, "meta", string(safe)+".json")
}

func (s *Store) ReadMetaCache(key string) ([]byte, bool) {
	b, err := os.ReadFile(s.metaCachePath(key))
	if err != nil || len(b) == 0 {
		return nil, false
	}
	return b, true
}

func (s *Store) WriteMetaCache(key string, data []byte) {
	if len(data) == 0 || len(data) > 4<<20 {
		return
	}
	p := s.metaCachePath(key)
	defer guard.Lock(p)()
	s.writeCachedFile(p, data)
	s.scheduleCacheBudgetCheck()
}

func (s *Store) scheduleCacheBudgetCheck() {
	s.evictDirty.Store(true)
	if !s.evictRunning.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer func() {
			s.evictRunning.Store(false)
			if s.evictDirty.Load() {
				s.scheduleCacheBudgetCheck()
			}
		}()
		for s.evictDirty.Load() {
			// Coalesce bursts of writes into a single directory walk.
			time.Sleep(time.Second)
			s.evictDirty.Store(false)
			s.enforceCacheBudget()
		}
	}()
}

func (s *Store) scanCacheBytes() int64 {
	var total int64
	_ = filepath.Walk(s.cacheDir, func(_ string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			total += info.Size()
		}
		return nil
	})
	s.cacheBytes.Store(total)
	s.cacheBytesInited.Store(true)
	return total
}

func (s *Store) CacheSizeBytes() int64 {
	if !s.cacheBytesInited.Load() {
		return s.scanCacheBytes()
	}
	if v := s.cacheBytes.Load(); v >= 0 {
		return v
	}
	return s.scanCacheBytes()
}

func (s *Store) enforceCacheBudget() {
	limit := s.maxCacheMB * 1024 * 1024
	if limit <= 0 {
		return
	}
	type item struct {
		path string
		size int64
		mod  time.Time
	}
	var files []item
	var total int64
	for _, dir := range []string{"covers", "meta"} {
		coverDir := filepath.Join(s.cacheDir, dir)
		entries, _ := os.ReadDir(coverDir)
		for _, e := range entries {
			if filepath.Ext(e.Name()) == ".tmp" || e.IsDir() {
				continue
			}
			info, err := e.Info()
			if err != nil {
				continue
			}
			total += info.Size()
			files = append(files, item{
				path: filepath.Join(coverDir, e.Name()),
				size: info.Size(),
				mod:  info.ModTime(),
			})
		}
	}
	if total <= limit {
		s.cacheBytes.Store(total)
		s.cacheBytesInited.Store(true)
		return
	}
	sort.Slice(files, func(i, j int) bool {
		return files[i].mod.Before(files[j].mod)
	})
	for _, f := range files {
		if total <= limit*8/10 {
			break
		}
		ext := filepath.Ext(f.path)
		base := f.path[:len(f.path)-len(ext)]
		if ext == ".ct" || ext == ".bin" {
			unlock := guard.Lock(base + ".bin")
			_ = os.Remove(base + ".bin")
			_ = os.Remove(base + ".ct")
			s.evictCoverMem(filepath.Base(base))
			unlock()
		} else {
			unlock := guard.Lock(f.path)
			_ = os.Remove(f.path)
			unlock()
		}
		total -= f.size
	}
	if total < 0 {
		total = 0
	}
	s.cacheBytes.Store(total)
	s.cacheBytesInited.Store(true)
}

func (s *Store) cacheUserLocked(uid string, st UserState) {
	if _, ok := s.userStates[uid]; !ok && len(s.userStates) >= 32 {
		for key := range s.userStates {
			delete(s.userStates, key)
			break
		}
	}
	s.userStates[uid] = st
}

var ErrInvalidDescription = errors.New("invalid description key, length or entry count")

func cleanDescriptionValue(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, text)
}

func ValidateDescriptions(values map[string]string) error {
	if len(values) > 5000 {
		return ErrInvalidDescription
	}
	for k, v := range values {
		if strings.TrimSpace(k) == "" || len(k) > 200 || utf8.RuneCountInString(v) > 4000 || cleanDescriptionValue(v) != v {
			return ErrInvalidDescription
		}
	}
	return nil
}

func (s *Store) loadDescriptionsLocked() {
	dst := filepath.Join(s.dataDir, "descriptions.json")
	s.descriptions = map[string]string{}
	if raw, err := os.ReadFile(dst); err == nil {
		var values map[string]string
		if guard.DecodeState(dst, raw, &values) == nil && values != nil && ValidateDescriptions(values) == nil {
			s.descriptions = values
		}
	}
}

func (s *Store) GetDescriptions() map[string]string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return maps.Clone(s.descriptions)
}

func (s *Store) SetDescription(key, text string) error {
	text = cleanDescriptionValue(text)
	if err := ValidateDescriptions(map[string]string{key: text}); err != nil {
		return err
	}
	dst := filepath.Join(s.dataDir, "descriptions.json")
	defer guard.Lock(dst)()
	values := s.GetDescriptions()
	if text == "" {
		delete(values, key)
	} else {
		values[key] = text
	}
	if len(values) > 5000 {
		return ErrInvalidDescription
	}
	if err := guard.WriteJSON(dst, values); err != nil {
		return err
	}
	s.mu.Lock()
	s.descriptions = values
	s.mu.Unlock()
	return nil
}
