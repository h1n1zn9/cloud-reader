package sources

import (
	"context"
	"encoding/json"
	"log"
	"sync"
	"time"
)

// UpdateCheckStatus reports live progress of the gentle sequential favorite update checker.
type UpdateCheckStatus struct {
	Running       bool      `json:"running"`
	Category      string    `json:"category"`
	Done          int       `json:"done"`
	Total         int       `json:"total"`
	NewUpdates    int       `json:"newUpdates"`
	CurrentTitle  string    `json:"currentTitle,omitempty"`
	LastRunAt     time.Time `json:"lastRunAt,omitempty"`
	AutoEnabled   bool      `json:"autoEnabled"`
	IntervalHours int       `json:"intervalHours"`
	LastError     string    `json:"lastError,omitempty"`
}

type UpdateChecker struct {
	srcMgr *Manager
	// Optional mutual-exclusion callback so update-checking never competes with heavy archive jobs on 256MB RAM
	isBusyFn func() bool

	mu     sync.RWMutex
	status UpdateCheckStatus
	stopCh chan struct{}
}

func NewUpdateChecker(srcMgr *Manager, intervalHours int, isBusyFn func() bool) *UpdateChecker {
	if intervalHours < 0 {
		intervalHours = 0
	}
	uc := &UpdateChecker{
		srcMgr:   srcMgr,
		isBusyFn: isBusyFn,
		stopCh:   make(chan struct{}),
		status: UpdateCheckStatus{
			Category:      "追更中",
			AutoEnabled:   intervalHours > 0,
			IntervalHours: intervalHours,
		},
	}
	if intervalHours > 0 {
		go uc.schedulerLoop()
	}
	return uc
}

func (uc *UpdateChecker) Close() {
	select {
	case <-uc.stopCh:
	default:
		close(uc.stopCh)
	}
}

func (uc *UpdateChecker) Status() UpdateCheckStatus {
	uc.mu.RLock()
	defer uc.mu.RUnlock()
	return uc.status
}

func (uc *UpdateChecker) SetAutoEnabled(enabled bool) {
	uc.mu.Lock()
	uc.status.AutoEnabled = enabled
	if enabled && uc.status.IntervalHours <= 0 {
		uc.status.IntervalHours = 6
		go uc.schedulerLoop()
	}
	uc.mu.Unlock()
}

func (uc *UpdateChecker) schedulerLoop() {
	// Wait 3 minutes after boot so startup stays instant & quiet
	select {
	case <-time.After(3 * time.Minute):
	case <-uc.stopCh:
		return
	}

	for {
		st := uc.Status()
		hours := st.IntervalHours
		if hours <= 0 {
			hours = 6
		}
		if st.AutoEnabled {
			if uc.isBusyFn == nil || !uc.isBusyFn() {
				uc.Trigger("追更中")
			}
		}
		select {
		case <-time.After(time.Duration(hours) * time.Hour):
		case <-uc.stopCh:
			return
		}
	}
}

type updateTarget struct {
	fav  Favorite
	uids []string // empty string "" means legacy global favorites
}

func matchesUpdateCategory(f Favorite, category string) bool {
	if f.Kind != "" && f.Kind != "online" {
		return false
	}
	if f.SourceID == 0 || f.Link == "" {
		return false
	}
	if category == "__all__" {
		return true
	}
	for _, c := range f.Categories {
		if c == category {
			return true
		}
	}
	return false
}

// Trigger starts a gentle sequential update check across all user shelves (deduplicated by book key).
// category == "" or "__all__" checks all online favorites; default "追更中" checks only tracking favorites.
func (uc *UpdateChecker) Trigger(category string) bool {
	return uc.TriggerForUser("", category)
}

// TriggerForUser starts a gentle sequential update check for a specific user (or all users if uid == "").
func (uc *UpdateChecker) TriggerForUser(uid, category string) bool {
	uc.mu.Lock()
	if uc.status.Running {
		uc.mu.Unlock()
		return false
	}
	if category == "" {
		category = "追更中"
	}

	var targets []updateTarget
	byKey := make(map[string]int)
	addFav := func(ownerUID string, f Favorite) {
		if !matchesUpdateCategory(f, category) {
			return
		}
		if idx, exists := byKey[f.Key]; exists {
			targets[idx].uids = append(targets[idx].uids, ownerUID)
			return
		}
		byKey[f.Key] = len(targets)
		targets = append(targets, updateTarget{fav: f, uids: []string{ownerUID}})
	}

	if uid != "" {
		for _, f := range uc.srcMgr.ListUserFavorites(uid) {
			addFav(uid, f)
		}
	} else {
		uids := uc.srcMgr.ListAllUserIDs()
		if len(uids) > 0 {
			for _, u := range uids {
				for _, f := range uc.srcMgr.ListUserFavorites(u) {
					addFav(u, f)
				}
			}
		} else {
			for _, f := range uc.srcMgr.ListFavorites() {
				addFav("", f)
			}
		}
	}

	uc.status.Running = true
	uc.status.Category = category
	uc.status.Done = 0
	uc.status.Total = len(targets)
	uc.status.NewUpdates = 0
	uc.status.LastError = ""
	uc.status.CurrentTitle = ""
	uc.mu.Unlock()

	go uc.runCheck(targets)
	return true
}

func (uc *UpdateChecker) runCheck(targets []updateTarget) {
	defer func() {
		uc.mu.Lock()
		uc.status.Running = false
		uc.status.CurrentTitle = ""
		uc.status.LastRunAt = time.Now().UTC()
		uc.mu.Unlock()
	}()

	if len(targets) == 0 {
		return
	}

	log.Printf("[Updates] 開始檢查 %d 部收藏的更新（2秒溫和間隔防限流）...", len(targets))
	// Clear detail cache so we read fresh chapter lists from upstream
	uc.srcMgr.ClearCache()

	newCount := 0
	for i, tgt := range targets {
		fav := tgt.fav
		select {
		case <-uc.stopCh:
			return
		default:
		}

		// Pause gracefully if an archive job started meanwhile (256MB RAM protection)
		for uc.isBusyFn != nil && uc.isBusyFn() {
			select {
			case <-time.After(5 * time.Second):
			case <-uc.stopCh:
				return
			}
		}

		uc.mu.Lock()
		uc.status.Done = i
		uc.status.CurrentTitle = fav.Name
		uc.mu.Unlock()

		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		raw, err := uc.srcMgr.Call(ctx, fav.SourceID, "detail", map[string]any{"url": fav.Link})
		cancel()

		if err == nil {
			var det struct {
				Chapters []struct {
					Name string `json:"name"`
					URL  string `json:"url"`
				} `json:"chapters"`
			}
			if json.Unmarshal(raw, &det) == nil && len(det.Chapters) > 0 {
				latestName := det.Chapters[0].Name
				bookHasUnread := false
				for _, ownerUID := range tgt.uids {
					unread, _ := uc.srcMgr.UpdateUserFavoriteCheckResult(ownerUID, fav.Key, len(det.Chapters), latestName)
					if unread > 0 {
						bookHasUnread = true
					}
				}
				if bookHasUnread {
					newCount++
				}
			}
		} else {
			log.Printf("[Updates] 檢查 %s 略過: %v", fav.Name, err)
		}

		uc.mu.Lock()
		uc.status.Done = i + 1
		uc.status.NewUpdates = newCount
		uc.mu.Unlock()

		if i < len(targets)-1 {
			select {
			case <-time.After(2200 * time.Millisecond):
			case <-uc.stopCh:
				return
			}
		}
	}
	log.Printf("[Updates] 檢查完成：%d/%d，發現 %d 部有未讀新章", len(targets), len(targets), newCount)
}
